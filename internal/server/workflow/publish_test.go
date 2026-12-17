package workflow

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"acmux/internal/server/config"
)

func TestPublishRetriesOnlyFailedStorageWithCurrentCredentials(t *testing.T) {
	const (
		steady = "/steady/alpha/site.tar.enc"
		flaky  = "/flaky/alpha/site.tar.enc"
	)
	oldKey, newKey := rand.Text(), rand.Text()
	var mu sync.Mutex
	uploads := map[string][]string{}
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || (r.URL.Path != steady && r.URL.Path != flaky) {
			t.Errorf("unexpected storage request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if size, err := io.Copy(io.Discard, r.Body); err != nil || size == 0 {
			t.Errorf("upload %s: body length = %d, error = %v", r.URL.Path, size, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, credential, _ := strings.Cut(r.Header.Get("Authorization"), "Credential=")
		key, _, _ := strings.Cut(credential, "/")
		mu.Lock()
		uploads[r.URL.Path] = append(uploads[r.URL.Path], key)
		first := len(uploads[r.URL.Path]) == 1
		mu.Unlock()
		if r.URL.Path == flaky && first {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(s3.Close)
	db := openWorkflowDB(t)
	setupPublish(t, db)
	if _, err := db.ExecContext(t.Context(), `
INSERT INTO storages (id,name,type,endpoint,region,bucket,access_key_id,secret_access_key,force_path_style) VALUES
 (12,'steady','s3',?1,'us-east-1','steady',?2,?3,1),
 (18,'flaky','minio',?1,'us-east-1','flaky',?2,?3,1);
UPDATE certs SET storage_ids='[12,18]' WHERE id=1;
UPDATE jobs SET status='running',attempts=1,work='{"pending_s3":[12,18]}',
 results='{"18":{"status":"pending","not_before":50,"not_after":150,"encryption":"age"}}' WHERE id=1;`,
		s3.URL, oldKey, rand.Text()); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Scheduler.DailyInterval = time.Hour
	cfg.Scheduler.MaxAttempts = 3
	cfg.Archive.Encryption = "openssl"
	cfg.Archive.Password = rand.Text()

	t.Run("interrupted round", func(t *testing.T) {
		ctx := startPublishScheduler(t, db, cfg)
		waitForPublish(t, ctx, db, "retry_wait")
		var pending string
		var before, after int64
		var encryption, code string
		err := db.QueryRowContext(ctx, `SELECT json_extract(work,'$.pending_s3'),
 json_extract(results,'$.18.not_before'),json_extract(results,'$.18.not_after'),
 json_extract(results,'$.18.encryption'),json_extract(results,'$.18.last_error.code') FROM jobs WHERE id=1`).
			Scan(&pending, &before, &after, &encryption, &code)
		if err != nil {
			t.Fatal(err)
		}
		if pending != "[18]" || before != 50 || after != 150 || encryption != "age" || code != "upload_failed" {
			t.Errorf("retry work = %s, last success = %d/%d/%s, latest error = %s", pending, before, after, encryption, code)
		}
	})
	if t.Failed() {
		return
	}
	if _, err := db.ExecContext(t.Context(), `
UPDATE storages SET name='renamed',access_key_id=?1,secret_access_key=?2 WHERE id=18;
UPDATE jobs SET next_run_at=0 WHERE id=1;`, newKey, rand.Text()); err != nil {
		t.Fatal(err)
	}

	ctx := startPublishScheduler(t, db, cfg)
	waitForPublish(t, ctx, db, "succeeded")

	var attempts int
	var steadyStatus, flakyStatus, encryption string
	var before, after int64
	var work sql.NullString
	err := db.QueryRowContext(ctx, `SELECT attempts,work,json_extract(results,'$.12.status'),json_extract(results,'$.18.status'),
 json_extract(results,'$.18.not_before'),json_extract(results,'$.18.not_after'),json_extract(results,'$.18.encryption')
 FROM jobs WHERE id=1`).Scan(&attempts, &work, &steadyStatus, &flakyStatus, &before, &after, &encryption)
	if err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || work.Valid || steadyStatus != "succeeded" || flakyStatus != "succeeded" {
		t.Errorf("attempts = %d, work = %v, results = %s/%s", attempts, work, steadyStatus, flakyStatus)
	}
	if before != 100 || after != 200 || encryption != "openssl" {
		t.Errorf("new success = %d/%d/%s, want 100/200/openssl", before, after, encryption)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(uploads[steady], []string{oldKey}) || !slices.Equal(uploads[flaky], []string{oldKey, newKey}) {
		t.Error("uploads did not use the expected credential ID for each attempt")
	}
}

func setupPublish(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `
INSERT INTO dns_accounts VALUES(1,'dns','cloudflare','{}');
INSERT INTO ca_accounts VALUES
 (1,'alpha','{"alias":"alpha","url":"https://alpha.example/directory"}','alpha@example.org','https://alpha.example/account','');
INSERT INTO certs(id,name,domains,dns_account_id) VALUES(1,'site','["example.org"]',1);
INSERT INTO issuers(id,cert_id,ca_account_id,not_before,not_after,fullchain_pem,private_key_pem)
 VALUES(1,1,1,100,200,'alpha chain','alpha key');
INSERT INTO jobs(id,issuer_id,kind) VALUES(1,1,'publish');`); err != nil {
		t.Fatal(err)
	}
}

func startPublishScheduler(t *testing.T, db *sql.DB, cfg *config.Config) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan error, 1)
	engine := New(db, cfg, nil)
	go func() { done <- engine.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("run scheduler: %v", err)
		}
	})
	return ctx
}

func waitForPublish(t *testing.T, ctx context.Context, db *sql.DB, want string) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var status string
		if err := db.QueryRowContext(ctx, "SELECT status FROM jobs WHERE id=1").Scan(&status); err != nil {
			t.Fatalf("read publication status: %v", err)
		}
		if status == want {
			return
		}
		if status == "failed" {
			t.Fatalf("publication status = %s, want %s", status, want)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("publication status = %s, want %s: %v", status, want, ctx.Err())
		case <-ticker.C:
		}
	}
}
