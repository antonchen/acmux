package workflow

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"acmux/internal/server/config"
)

func TestReconcileLocalRepairsEnabledPairsAndSkipsUnchangedFiles(t *testing.T) {
	db := openWorkflowDB(t)
	setupPublish(t, db)
	if _, err := db.ExecContext(t.Context(), `
INSERT INTO certs(id,name,domains,dns_account_id,enabled) VALUES
 (2,'blocked','["example.org"]',1,1),
 (3,'missing','["example.org"]',1,1),
 (4,'disabled','["example.org"]',1,0);
INSERT INTO issuers(id,cert_id,ca_account_id,not_before,not_after,fullchain_pem,private_key_pem) VALUES
 (2,2,1,100,200,'blocked chain','blocked key'),
 (3,3,1,100,200,'missing chain','missing key'),
 (4,4,1,100,200,'disabled chain','disabled key');`); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	site := filepath.Join(root, "alpha", "site")
	if err := os.MkdirAll(site, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site, "fullchain.pem"), []byte("alpha chain"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site, "private.key"), []byte("stale key"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "alpha", "blocked", "fullchain.pem"), 0700); err != nil {
		t.Fatal(err)
	}
	engine := New(db, &config.Config{LocalStorage: root}, nil)

	if err := engine.ReconcileLocal(t.Context()); err != nil {
		t.Fatal(err)
	}

	checkLocalPair(t, site, "alpha chain", "alpha key")
	checkLocalPair(t, filepath.Join(root, "alpha", "missing"), "missing chain", "missing key")
	if _, err := os.Stat(filepath.Join(root, "alpha", "disabled")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat disabled output: %v, want %v", err, os.ErrNotExist)
	}
	unmodified, err := os.Stat(site)
	if err != nil {
		t.Fatal(err)
	}

	if err := engine.ReconcileLocal(t.Context()); err != nil {
		t.Fatal(err)
	}

	current, err := os.Stat(site)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(unmodified, current) {
		t.Error("reconciliation replaced a directory with a matching certificate and key")
	}
}

func TestWriteLocalKeepsWaitingUploadsAndUsesIssuerLock(t *testing.T) {
	ctx := t.Context()
	db := openWorkflowDB(t)
	setupPublish(t, db)
	const work = `{"pending_s3":[12]}`
	const results = `{"12":{"status":"failed","last_error":{"code":"upload_failed"}}}`
	if _, err := db.ExecContext(ctx, `
UPDATE certs SET enabled=0 WHERE id=1;
UPDATE jobs SET status='retry_wait',attempts=1,next_run_at=100,work=?1,results=?2 WHERE id=1;
INSERT INTO certs(id,name,domains,dns_account_id) VALUES(2,'unissued','["example.org"]',1);
INSERT INTO issuers(id,cert_id,ca_account_id) VALUES(2,2,1);`, work, results); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	engine := New(db, &config.Config{LocalStorage: root}, nil)
	lock := engine.issuerLock(1)
	lock.Lock()

	err := engine.WriteLocal(ctx, 1)
	lock.Unlock()
	if !errors.Is(err, ErrLocalBusy) {
		t.Fatalf("WriteLocal while issuer is locked: %v, want ErrLocalBusy", err)
	}
	if err := engine.WriteLocal(ctx, 2); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("WriteLocal without certificate: %v, want sql.ErrNoRows", err)
	}
	if err := engine.WriteLocal(ctx, 1); err != nil {
		t.Fatal(err)
	}

	checkLocalPair(t, filepath.Join(root, "alpha", "site"), "alpha chain", "alpha key")
	var status, pending, saved string
	var attempts, next int
	if err := db.QueryRowContext(ctx, "SELECT status,attempts,next_run_at,work,results FROM jobs WHERE id=1").
		Scan(&status, &attempts, &next, &pending, &saved); err != nil {
		t.Fatal(err)
	}
	if status != "retry_wait" || attempts != 1 || next != 100 || pending != work || saved != results {
		t.Errorf("publication = %s, attempts = %d, next = %d, work = %s, results = %s", status, attempts, next, pending, saved)
	}
}

func checkLocalPair(t *testing.T, dir, chain, key string) {
	t.Helper()
	for _, file := range []struct{ name, want string }{{"fullchain.pem", chain}, {"private.key", key}} {
		content, err := os.ReadFile(filepath.Join(dir, file.name))
		if err != nil {
			t.Fatal(err)
		}
		if string(content) != file.want {
			t.Errorf("%s content differs from the stored pair", filepath.Join(dir, file.name))
		}
	}
}
