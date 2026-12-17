package store

import (
	"context"
	"database/sql"
	"time"
)

// RemovedIssuer identifies a local certificate directory to remove after commit.
type RemovedIssuer struct {
	Alias string
	Name  string
}

// ReplaceResult reports newly scheduled tasks and local output changes after commit.
type ReplaceResult struct {
	TaskIDs []TaskIDs
	Removed []RemovedIssuer
	// WriteLocalIDs contains the issuers whose local files need an immediate write.
	WriteLocalIDs []int64
}

// Replace atomically updates shared configuration, CA instances, and their fixed tasks.
func Replace(ctx context.Context, db *sql.DB, id int64, c Certificate, maxAttempts int, busy func(int64) bool) (ReplaceResult, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return ReplaceResult{}, err
	}
	defer tx.Rollback()
	now := time.Now()
	plan, err := planCertificate(ctx, tx, id, c, maxAttempts, busy, now)
	if err != nil {
		return ReplaceResult{}, err
	}
	c = plan.cert
	domains, storageIDs, err := c.encodeLists()
	if err != nil {
		return ReplaceResult{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE certs SET name=?,domains=?,dns_account_id=?,storage_ids=?,key_type=?,enabled=? WHERE id=?`,
		c.Name, domains, c.DNSAccountID, storageIDs, c.KeyType, c.Enabled, id); err != nil {
		return ReplaceResult{}, WriteError(err)
	}

	var result ReplaceResult
	for _, change := range plan.changes {
		if name := change.preview.RemoveLocalName; name != "" {
			result.Removed = append(result.Removed, RemovedIssuer{Alias: change.preview.CA, Name: name})
		}
		switch change.preview.Instance {
		case "add":
			group, err := insertIssuer(ctx, tx, id, change.accountID, change.preview.Issue == "queue")
			if err != nil {
				return ReplaceResult{}, WriteError(err)
			}
			if len(group.IDs) > 0 {
				result.TaskIDs = append(result.TaskIDs, group)
			}
		case "remove":
			if _, err := tx.ExecContext(ctx, "DELETE FROM issuers WHERE id=?", change.issuer.id); err != nil {
				return ReplaceResult{}, err
			}
		default:
			group, err := applyIssuerChange(ctx, tx, change, now)
			if err != nil {
				return ReplaceResult{}, err
			}
			if len(group.IDs) > 0 {
				result.TaskIDs = append(result.TaskIDs, group)
			}
			if p := change.preview; p.WriteLocalName != "" && p.Publish != "after_issue" && p.Publish != "manual" {
				result.WriteLocalIDs = append(result.WriteLocalIDs, change.issuer.id)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return ReplaceResult{}, err
	}
	return result, nil
}

func applyIssuerChange(ctx context.Context, tx *sql.Tx, change issuerChange, now time.Time) (TaskIDs, error) {
	issuer := change.issuer
	result := TaskIDs{IssuerID: issuer.id}
	if change.resetIssue {
		if _, err := tx.ExecContext(ctx, "UPDATE issuers SET ca_account_id=?,renew_on=NULL WHERE id=?", change.accountID, issuer.id); err != nil {
			return result, WriteError(err)
		}
	}
	switch {
	case change.preview.Issue == "queue":
		reset := change.resetIssue || issuer.issueStatus == "failed" || issuer.issueStatus == "succeeded"
		_, err := tx.ExecContext(ctx, queueIssueSQL+`,
 phase=CASE WHEN ?2 THEN 'ordering' ELSE coalesce(phase,'ordering') END,
 attempts=CASE WHEN ?2 THEN 0 ELSE attempts END,work=CASE WHEN ?2 THEN NULL ELSE work END
 WHERE id=?3`, now.Unix(), reset, issuer.issueID)
		if err != nil {
			return result, err
		}
		result.IDs = append(result.IDs, issuer.issueID)
	case change.resetIssue:
		if _, err := tx.ExecContext(ctx, `UPDATE jobs SET status='idle',phase=NULL,work=NULL,next_run_at=NULL,attempts=0,
 last_error=CASE WHEN json_extract(last_error,'$.retry_after_at')>? THEN last_error END WHERE id=?`, now.Unix(), issuer.issueID); err != nil {
			return result, err
		}
	case change.cancelIssue:
		if _, err := tx.ExecContext(ctx, "UPDATE jobs SET status='idle',next_run_at=NULL WHERE id=?", issuer.issueID); err != nil {
			return result, err
		}
	}

	if change.publish != nil {
		if err := change.publish.save(ctx, tx, issuer.publishID, now); err != nil {
			return result, err
		}
		if change.preview.Publish == "queue" {
			result.IDs = append(result.IDs, issuer.publishID)
		}
	}
	return result, nil
}
