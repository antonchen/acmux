package workflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"math/rand/v2"
	"time"

	"acmux/internal/server/acme"
	"acmux/internal/server/config"
	"acmux/internal/server/store"
	"acmux/internal/server/webhook"
)

const day = 24 * time.Hour

// RenewalWindow returns the UTC start and forced-renewal days for a certificate.
func RenewalWindow(cfg *config.Config, before, after int64) (start, forceDay time.Time) {
	expiry := time.Unix(after, 0).UTC()
	advance := time.Duration(cfg.Renewal.BeforeDays) * day
	force := time.Duration(cfg.Renewal.ForceDays) * day
	if life := expiry.Sub(time.Unix(before, 0)); life <= advance {
		advance = life / 2
		force = min(force, advance/2)
	}
	return expiry.Add(-advance).Truncate(day), expiry.Add(-force).Truncate(day)
}

func (e *Engine) renewal(ctx context.Context, tx *sql.Tx, j *issuance, result acme.Result, now time.Time) (string, error) {
	start, end := RenewalWindow(e.Config, result.NotBefore, result.NotAfter)
	today := now.UTC().Truncate(day)
	if !today.Before(end) {
		return today.Format(time.DateOnly), nil
	}
	if start.Before(today) {
		start = today
	}
	var first bool
	if err := tx.QueryRowContext(ctx, "SELECT fullchain_pem IS NULL FROM issuers WHERE id=?", j.issuerID).Scan(&first); err != nil {
		return "", err
	}
	if !first {
		return start.Format(time.DateOnly), nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT i.renew_on,count(*) FROM issuers i JOIN certs c ON c.id=i.cert_id
 JOIN ca_accounts a ON a.id=i.ca_account_id WHERE c.enabled=1 AND i.id<>?
 AND json_extract(a.directory,'$.url')=? AND i.renew_on BETWEEN ? AND ? GROUP BY i.renew_on`,
		j.issuerID, e.Config.Directories[j.alias], start.Format(time.DateOnly), end.Format(time.DateOnly))
	if err != nil {
		return "", err
	}
	defer rows.Close()
	loads := map[string]int{}
	for rows.Next() {
		var date string
		var n int
		if err := rows.Scan(&date, &n); err != nil {
			return "", err
		}
		loads[date] = n
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	best := start.Format(time.DateOnly)
	for d := start; !d.After(end); d = d.Add(day) {
		key := d.Format(time.DateOnly)
		if loads[key] < loads[best] {
			best = key
		}
		if loads[best] == 0 {
			break
		}
	}
	return best, nil
}

func (e *Engine) commit(ctx context.Context, j *issuance, result acme.Result, now time.Time) error {
	tx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	date, err := e.renewal(ctx, tx, j, result, now)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE issuers SET fullchain_pem=?,private_key_pem=?,not_before=?,not_after=?,renew_on=? WHERE id=?`,
		result.Chain, j.order.Key, result.NotBefore, result.NotAfter, date, j.issuerID)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE jobs SET status='succeeded',phase=NULL,work=NULL,last_error=NULL,next_run_at=NULL WHERE id=?`, j.id); err != nil {
		return err
	}
	var publishID int64
	var targets, results string
	if err := tx.QueryRowContext(ctx, `SELECT j.id,c.storage_ids,j.results
 FROM jobs j JOIN certs c ON c.id=? WHERE j.issuer_id=? AND j.kind='publish'`, j.certID, j.issuerID).Scan(&publishID, &targets, &results); err != nil {
		return err
	}
	var ids []int64
	if err := json.Unmarshal([]byte(targets), &ids); err != nil {
		return err
	}
	if err := store.QueuePublish(ctx, tx, publishID, ids, results); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// The scheduler still holds the issuer lock acquired before signing.
	if err := e.ExportLocal(ctx, j.issuerID); err != nil {
		slog.Error("local publication failed", "issuer_id", j.issuerID, "error", err)
	}
	return nil
}

func (e *Engine) batch(now time.Time) int64 {
	interval := int64(e.Config.Scheduler.DailyInterval / time.Second)
	return now.Unix() / interval * interval
}

func (e *Engine) scan(ctx context.Context, now time.Time) ([]webhook.Alert, error) {
	batch := e.batch(now)
	tx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT i.id,i.not_before,i.not_after,coalesce(i.renew_on,''),c.name,j.id,json_extract(a.directory,'$.alias')
	 FROM issuers i JOIN certs c ON c.id=i.cert_id JOIN ca_accounts a ON a.id=i.ca_account_id
	 JOIN jobs j ON j.issuer_id=i.id AND j.kind='issue'
 WHERE c.enabled=1 AND i.not_after IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	today := now.UTC().Format(time.DateOnly)
	var alerts []webhook.Alert
	for rows.Next() {
		var id, before, after int64
		var date string
		var a webhook.Alert
		if err := rows.Scan(&id, &before, &after, &date, &a.Name, &a.JobID, &a.CA); err != nil {
			rows.Close()
			return nil, err
		}
		a.IssuerID = id
		start, end := RenewalWindow(e.Config, before, after)
		if today >= end.Format(time.DateOnly) {
			a.After = &after
			a.Event = "renewal_due"
			if now.Unix() >= after {
				a.Event = "expired"
			}
			alerts = append(alerts, a)
		}
		if date < start.Format(time.DateOnly) || date > end.Format(time.DateOnly) {
			date = start.Format(time.DateOnly)
			if _, err := tx.ExecContext(ctx, "UPDATE issuers SET renew_on=? WHERE id=?", date, id); err != nil {
				rows.Close()
				return nil, err
			}
		}
		if date <= today {
			if err := store.QueueRenewal(ctx, tx, a.JobID, now); err != nil {
				rows.Close()
				return nil, err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := e.scheduleRetries(ctx, tx, batch, func() int64 { return rand.Int64N(int64(e.Config.Scheduler.RetryJitter/time.Second) + 1) }); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return alerts, nil
}

func (e *Engine) scheduleRetries(ctx context.Context, tx *sql.Tx, batch int64, jitter func() int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT j.id,coalesce(json_extract(j.last_error,'$.retry_after_at'),0)
 FROM jobs j JOIN issuers i ON i.id=j.issuer_id JOIN certs c ON c.id=i.cert_id
 WHERE c.enabled=1 AND j.status='retry_wait' AND j.next_run_at<=?`, batch)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, upstream int64
		if err := rows.Scan(&id, &upstream); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE jobs SET status='queued',next_run_at=? WHERE id=?", max(batch+jitter(), upstream), id); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (e *Engine) fail(ctx context.Context, id int64, cause error, now time.Time) error {
	detail, permanent, discard := classify(cause, now)
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	next := e.batch(now) + int64(e.Config.Scheduler.DailyInterval/time.Second)
	var status string
	err = e.DB.QueryRowContext(ctx, `UPDATE jobs SET
 status=CASE WHEN ? OR attempts>=? OR NOT c.enabled THEN 'failed' ELSE 'retry_wait' END,
 next_run_at=CASE WHEN ? OR attempts>=? OR NOT c.enabled THEN NULL ELSE ? END,
 last_error=?,phase=CASE WHEN ? OR attempts>=? OR NOT c.enabled THEN NULL ELSE phase END,
 work=CASE WHEN kind='publish' THEN work WHEN ? OR attempts>=? OR NOT c.enabled THEN NULL
 WHEN ? THEN json_remove(work,'$.order.deadline_at','$.order.url') ELSE json_remove(work,'$.order.deadline_at') END
		FROM issuers i JOIN certs c ON c.id=i.cert_id WHERE jobs.id=? AND i.id=jobs.issuer_id RETURNING status`,
		permanent, e.Config.Scheduler.MaxAttempts, permanent, e.Config.Scheduler.MaxAttempts, next, string(raw), permanent, e.Config.Scheduler.MaxAttempts, permanent, e.Config.Scheduler.MaxAttempts, discard, id).Scan(&status)
	if err != nil {
		return err
	}
	e.reportFailure(ctx, id, status, detail, next, cause)
	return nil
}
