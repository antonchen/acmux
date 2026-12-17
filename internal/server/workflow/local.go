package workflow

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"

	"acmux/internal/server/artifact"
)

// ErrLocalBusy indicates that the issuer is already being processed.
var ErrLocalBusy = errors.New("issuer is busy")

const localPairs = ` FROM issuers i JOIN certs c ON c.id=i.cert_id
 JOIN ca_accounts a ON a.id=i.ca_account_id
 WHERE i.fullchain_pem IS NOT NULL AND i.private_key_pem IS NOT NULL`

// WriteLocal exports the issuer's current certificate and key. It returns
// [ErrLocalBusy] when the issuer is in use, and sql.ErrNoRows if no pair exists.
func (e *Engine) WriteLocal(ctx context.Context, issuerID int64) error {
	lock := e.issuerLock(issuerID)
	if !lock.TryLock() {
		return ErrLocalBusy
	}
	defer func() {
		lock.Unlock()
		e.Wake()
	}()
	return e.ExportLocal(ctx, issuerID)
}

// ExportLocal writes the current pair after a committed change. An upload worker
// may already hold the issuer lock, so serialize only local file operations.
func (e *Engine) ExportLocal(ctx context.Context, issuerID int64) error {
	e.localMu.Lock()
	defer e.localMu.Unlock()
	var pair artifact.Pair
	err := e.DB.QueryRowContext(ctx, `SELECT c.name,json_extract(a.directory,'$.alias'),i.fullchain_pem,i.private_key_pem`+
		localPairs+` AND i.id=?`, issuerID).Scan(&pair.Name, &pair.CA, &pair.Chain, &pair.Key)
	if err != nil {
		return err
	}
	return pair.Local(e.Config.LocalStorage)
}

// RemoveLocal waits for any export that read the pair before its removal.
func (e *Engine) RemoveLocal(alias, name string) {
	e.localMu.Lock()
	defer e.localMu.Unlock()
	if err := artifact.RemoveLocal(e.Config.LocalStorage, alias, name); err != nil {
		slog.Warn("cannot remove local certificate", "ca", alias, "name", name, "error", err)
	}
}

// ReconcileLocal repairs missing or stale files for enabled issuers at startup.
// Run it before starting the scheduler or serving requests.
func (e *Engine) ReconcileLocal(ctx context.Context) error {
	rows, err := e.DB.QueryContext(ctx, `SELECT i.id,c.name,json_extract(a.directory,'$.alias'),i.fullchain_pem,i.private_key_pem`+
		localPairs+` AND c.enabled=1 ORDER BY i.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var pair artifact.Pair
		if err := rows.Scan(&id, &pair.Name, &pair.CA, &pair.Chain, &pair.Key); err != nil {
			return err
		}
		if err := e.reconcilePair(pair); err != nil {
			slog.Error("reconcile local certificate", "issuer_id", id, "error", err)
		}
	}
	return rows.Err()
}

func (e *Engine) reconcilePair(pair artifact.Pair) error {
	dir := filepath.Join(e.Config.LocalStorage, pair.CA, pair.Name)
	var mismatch bool
	for _, file := range []struct{ name, content string }{
		{"fullchain.pem", pair.Chain},
		{"private.key", pair.Key},
	} {
		data, err := os.ReadFile(filepath.Join(dir, file.name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		mismatch = mismatch || err != nil || string(data) != file.content
	}
	if mismatch {
		return pair.Local(e.Config.LocalStorage)
	}
	return nil
}
