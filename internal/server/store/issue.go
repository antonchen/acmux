package store

import (
	"context"
	"database/sql"
	"time"
)

// Bind the current Unix time once so both decisions use the same cutoff.
const queueIssueSQL = `UPDATE jobs SET status='queued',
 next_run_at=max(?1,coalesce(json_extract(last_error,'$.retry_after_at'),0)),
 last_error=CASE WHEN json_extract(last_error,'$.retry_after_at')>?1 THEN last_error END`

// QueueRenewal schedules a due issuer without replacing active or failed work.
func QueueRenewal(ctx context.Context, tx *sql.Tx, jobID int64, now time.Time) error {
	_, err := tx.ExecContext(ctx, queueIssueSQL+`,phase=coalesce(phase,'ordering'),attempts=0
 WHERE id=?2 AND status IN ('idle','succeeded')`, now.Unix(), jobID)
	return err
}

// QueueIssue verifies the selected identity and reuses any running attempt.
func QueueIssue(ctx context.Context, tx *sql.Tx, issuerID int64, name, ca string) (jobID int64, running bool, err error) {
	var resumable bool
	err = tx.QueryRowContext(ctx, `SELECT j.id,status='running',
 status IN ('queued','retry_wait') OR (status='idle' AND json_extract(work,'$.order.url') IS NOT NULL)
 FROM jobs j JOIN issuers i ON i.id=j.issuer_id JOIN certs c ON c.id=i.cert_id
 JOIN ca_accounts a ON a.id=i.ca_account_id
 WHERE j.issuer_id=? AND j.kind='issue' AND c.name=? AND json_extract(a.directory,'$.alias')=?`,
		issuerID, name, ca).Scan(&jobID, &running, &resumable)
	if err != nil || running {
		return jobID, running, err
	}
	_, err = tx.ExecContext(ctx, queueIssueSQL+`,attempts=0,
 phase=CASE WHEN ?2 THEN coalesce(phase,'ordering') ELSE 'ordering' END,
 work=CASE WHEN ?2 THEN json_remove(work,'$.order.deadline_at') END WHERE id=?3`, time.Now().Unix(), resumable, jobID)
	return jobID, false, err
}
