package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"time"
)

// PublishWork is the upload work shared by certificate edits and the scheduler.
type PublishWork struct {
	Pending []int64 `json:"pending_s3"`
}

// JobError records a sanitized failure and any upstream retry limit.
type JobError struct {
	Code       string `json:"code"`
	RetryAfter int64  `json:"retry_after_at,omitempty"`
}

// PublishResult retains the last successful upload across attempts.
type PublishResult struct {
	Status     string    `json:"status"`
	Before     *int64    `json:"not_before,omitempty"`
	After      *int64    `json:"not_after,omitempty"`
	Encryption *string   `json:"encryption,omitempty"`
	Error      *JobError `json:"last_error,omitempty"`
}

type publishChange struct {
	work    PublishWork
	results map[int64]PublishResult
	action  string
}

func (change *publishChange) addTargets(targets []int64) {
	for _, id := range targets {
		if slices.Contains(change.work.Pending, id) {
			continue
		}
		change.work.Pending = append(change.work.Pending, id)
		result := change.results[id]
		result.Status, result.Error = "pending", nil
		change.results[id] = result
	}
}

// QueuePublish replaces the pending targets using results read in the same transaction.
func QueuePublish(ctx context.Context, tx *sql.Tx, jobID int64, targets []int64, results string) error {
	if len(targets) == 0 {
		return nil
	}
	change := publishChange{action: "queue"}
	if err := json.Unmarshal([]byte(results), &change.results); err != nil {
		return err
	}
	change.addTargets(targets)
	return change.save(ctx, tx, jobID, time.Now())
}

func (change *issuerChange) planPublish(c Certificate, renamed, closing, issueWillPublish bool, addedStores, removedStores []int64) error {
	p := &change.preview
	issuer := change.issuer
	cancel := (renamed || closing) && scheduled(issuer.publishStatus)
	var targets []int64
	switch {
	case renamed && issueWillPublish:
		p.Publish = "after_issue"
	case renamed && issuer.hasCert:
		switch {
		case !c.Enabled:
			p.Publish = "manual"
		case len(c.StorageIDs) > 0:
			p.Publish = "queue"
			targets = c.StorageIDs
		}
		p.WriteLocalName, p.StorageIDs = c.Name, c.StorageIDs
	case len(addedStores) > 0 && issuer.hasCert && c.Enabled:
		p.Publish = "queue"
		if scheduled(issuer.publishStatus) {
			p.Publish = "extend"
		}
		p.StorageIDs, targets = addedStores, addedStores
	case issueWillPublish:
		p.Publish = "after_issue"
	case len(addedStores) > 0 && issuer.hasCert:
		p.Publish, p.StorageIDs = "manual", addedStores
	}
	if p.Publish == "after_issue" {
		p.WriteLocalName, p.StorageIDs = c.Name, c.StorageIDs
	}
	queue := p.Publish == "queue"
	if !renamed && !cancel && len(removedStores) == 0 && !queue && p.Publish != "extend" {
		return nil
	}

	update := publishChange{work: issuer.publishWork}
	if err := json.Unmarshal([]byte(issuer.publishResults), &update.results); err != nil {
		return err
	}
	if renamed {
		clear(update.results)
	}
	for _, id := range removedStores {
		delete(update.results, id)
	}
	hadWork := len(update.work.Pending) > 0
	if scheduled(issuer.publishStatus) {
		for _, id := range update.work.Pending {
			if cancel || slices.Contains(removedStores, id) {
				p.CancelledStorageIDs = append(p.CancelledStorageIDs, id)
			}
		}
	}
	if renamed || cancel || queue && issuer.publishStatus == "failed" {
		for _, id := range update.work.Pending {
			if result := update.results[id]; result.Status == "pending" {
				// Leave the metadata from the latest successful upload attached to the target.
				result.Status = "idle"
				update.results[id] = result
			}
		}
		update.work.Pending = nil
	} else {
		update.work.Pending = slices.DeleteFunc(update.work.Pending, func(id int64) bool {
			return slices.Contains(removedStores, id)
		})
	}
	update.addTargets(targets)
	clearWork := len(update.work.Pending) == 0
	switch {
	case queue:
		update.action = "queue"
	case cancel || clearWork && hadWork && (scheduled(issuer.publishStatus) || issuer.publishStatus == "failed"):
		update.action = "cancel"
	case renamed:
		update.action = "reset"
	}
	if cancel || (update.action == "cancel" && scheduled(issuer.publishStatus)) {
		p.CancelledTasks = append(p.CancelledTasks, "publish")
	}
	change.publish = &update
	return nil
}

func (change publishChange) save(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, id int64, now time.Time) error {
	results, err := json.Marshal(change.results)
	if err != nil {
		return err
	}
	var work any
	if len(change.work.Pending) > 0 {
		raw, marshalErr := json.Marshal(change.work)
		if marshalErr != nil {
			return marshalErr
		}
		work = string(raw)
	}
	switch change.action {
	case "queue":
		_, err = db.ExecContext(ctx, `UPDATE jobs SET status='queued',phase='publishing',attempts=0,
 next_run_at=?,last_error=NULL,work=?,results=? WHERE id=?`, now.Unix(), work, string(results), id)
	case "cancel", "reset":
		_, err = db.ExecContext(ctx, `UPDATE jobs SET status='idle',phase=NULL,attempts=0,
 next_run_at=NULL,last_error=NULL,work=NULL,results=? WHERE id=?`, string(results), id)
	case "complete":
		_, err = db.ExecContext(ctx, `UPDATE jobs SET status='succeeded',phase=NULL,work=NULL,last_error=NULL,results=? WHERE id=?`, string(results), id)
	default:
		_, err = db.ExecContext(ctx, "UPDATE jobs SET work=?,results=? WHERE id=?", work, string(results), id)
	}
	return err
}

// SavePublishProgress checkpoints each upload before the next target is attempted.
func SavePublishProgress(ctx context.Context, db *sql.DB, id int64, work PublishWork, states map[int64]PublishResult) error {
	change := publishChange{work: work, results: states}
	if len(work.Pending) == 0 {
		change.action = "complete"
	}
	return change.save(ctx, db, id, time.Time{})
}
