package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"acmux/internal/server/artifact"
	"acmux/internal/server/store"
)

var errUpload = errors.New("upload_failed")

func (e *Engine) publish(ctx context.Context, t task) error {
	var pair artifact.Pair
	var before, after int64
	var raw, results string
	err := e.DB.QueryRowContext(ctx, `SELECT c.name,json_extract(a.directory,'$.alias'),i.fullchain_pem,i.private_key_pem,
 i.not_before,i.not_after,j.work,j.results FROM jobs j JOIN issuers i ON i.id=j.issuer_id
 JOIN certs c ON c.id=i.cert_id JOIN ca_accounts a ON a.id=i.ca_account_id WHERE j.id=? AND j.status='running'`, t.id).
		Scan(&pair.Name, &pair.CA, &pair.Chain, &pair.Key, &before, &after, &raw, &results)
	if err != nil {
		return err
	}
	var work store.PublishWork
	if err := json.Unmarshal([]byte(raw), &work); err != nil {
		return err
	}
	var states map[int64]store.PublishResult
	if err := json.Unmarshal([]byte(results), &states); err != nil {
		return err
	}

	if len(work.Pending) == 0 {
		return store.SavePublishProgress(ctx, e.DB, t.id, work, states)
	}
	format := e.Config.Archive.Encryption
	encrypted, err := pair.Encrypt(e.Config)
	if err != nil {
		return err
	}
	for i := 0; i < len(work.Pending); {
		id := work.Pending[i]
		connection, secret, err := store.StorageConnection(ctx, e.DB, id)
		if err != nil {
			return fmt.Errorf("load storage %d: %w", id, err)
		}
		effective, ok := connection.Resolve()
		if !ok {
			return fmt.Errorf("invalid storage %d", id)
		}
		err = artifact.Upload(ctx, connection.Target(effective, secret), pair.CA, pair.Name, format, encrypted)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			detail, _, _ := classify(err, time.Now())
			if detail.Code == "operation_failed" {
				detail.Code = "upload_failed"
			}
			slog.Warn("remote publication failed", "job_id", t.id, "storage_id", id, "code", detail.Code, logJobCause(err))
			state := states[id]
			state.Status = "failed"
			state.Error = &detail
			states[id] = state
			i++
		} else {
			states[id] = store.PublishResult{Status: "succeeded", Before: &before, After: &after, Encryption: &format}
			work.Pending = slices.Delete(work.Pending, i, i+1)
		}

		if err := store.SavePublishProgress(ctx, e.DB, t.id, work, states); err != nil {
			return err
		}
	}
	if len(work.Pending) != 0 {
		return errUpload
	}
	return nil
}
