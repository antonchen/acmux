package workflow

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"acmux/internal/protocol"
	"acmux/internal/server/acme"
	"acmux/internal/server/config"
	"acmux/internal/server/store"
	"acmux/internal/server/webhook"
)

func TestECCOrderDoesNotWaitForRSADirectory(t *testing.T) {
	db := openWorkflowDB(t)
	setupPublish(t, db)
	const rsa = "https://acme.ssl.com/sslcom-dv-rsa"
	if _, err := db.ExecContext(t.Context(), `UPDATE ca_accounts SET directory=json_object('alias','sslcom','url',?);
UPDATE jobs SET kind='issue',status='queued',next_run_at=0`, rsa); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Scheduler.DailyInterval = time.Hour
	cfg.Scheduler.PerCAConcurrency = 1
	e := New(db, cfg, nil)
	release, ok := e.Acquire(rsa)
	if !ok {
		t.Fatal("RSA slot unavailable")
	}
	t.Cleanup(release)

	ctx := runTestEngine(t, e)

	// The missing ECC registration ends the attempt before any network call.
	waitForJob(ctx, t, db, "failed")
	var code string
	if err := db.QueryRowContext(ctx, `SELECT json_extract(last_error,'$.code') FROM jobs`).Scan(&code); err != nil || code != "ca_registration_missing" {
		t.Fatalf("failure = %q, err = %v", code, err)
	}
}

func TestSlowRenewalAlertAllowsPublication(t *testing.T) {
	db := openWorkflowDB(t)
	setupPublish(t, db)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO jobs(issuer_id,kind,status) VALUES(1,'issue','failed')`); err != nil {
		t.Fatal(err)
	}
	entered, resume := make(chan struct{}, 1), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		entered <- struct{}{}
		<-resume
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	defer close(resume)
	cfg := &config.Config{}
	cfg.Scheduler.DailyInterval = 24 * time.Hour
	e := New(db, cfg, nil)
	hook, err := webhook.New(config.Webhook{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	e.Webhook = hook
	ctx := runTestEngine(t, e)
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	if _, err := db.ExecContext(ctx, `UPDATE jobs SET status='queued',next_run_at=0,work='{"pending_s3":[]}' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	e.Wake()

	waitForJob(ctx, t, db, "succeeded")
}

func TestUntrustedCertificateHasItsOwnFailureCode(t *testing.T) {
	cause := errors.Join(errors.New("certificate validation"), x509.UnknownAuthorityError{})

	detail, permanent, discard := classify(cause, time.Now())

	if detail.Code != "untrusted_certificate_chain" || permanent || discard {
		t.Errorf("classification = %q, permanent=%t, discard=%t", detail.Code, permanent, discard)
	}
}

func openWorkflowDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Errorf("close test database: %v", closeErr)
		}
	})
	return db
}

func TestRestartResumesDisabledOrderWithoutAutomaticRetry(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	mux := http.NewServeMux()
	ca := httptest.NewServer(mux)
	defer ca.Close()
	const retryAt = "3600"
	mux.HandleFunc("GET /directory", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Replay-Nonce", rand.Text())
		if err := json.NewEncoder(w).Encode(map[string]string{"newOrder": ca.URL + "/new-order"}); err != nil {
			t.Error(err)
		}
	})
	mux.HandleFunc("POST /existing", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", retryAt)
		w.WriteHeader(http.StatusTooManyRequests)
		if _, err := w.Write([]byte(`{"type":"urn:ietf:params:acme:error:rateLimited","status":429}`)); err != nil {
			t.Error(err)
		}
	})
	mux.HandleFunc("POST /new-order", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("restarting a persisted order called newOrder")
		w.WriteHeader(http.StatusBadRequest)
	})
	key, csr, err := protocol.NewRequest("EC384", &x509.CertificateRequest{DNSNames: []string{"example.org"}})
	if err != nil {
		t.Fatal(err)
	}
	work, err := json.Marshal(map[string]orderState{"order": {URL: ca.URL + "/existing", Key: key, CSR: csr}})
	if err != nil {
		t.Fatal(err)
	}
	db := openWorkflowDB(t)
	limitedUntil := time.Now().Add(time.Hour).Unix()
	if _, err := db.ExecContext(ctx, `
INSERT INTO dns_accounts VALUES(1,'dns','cloudflare','{}');
INSERT INTO ca_accounts VALUES(1,'alpha',json_object('alias','alpha','url',?1),'alpha@example.org',?2,?3);
INSERT INTO certs(id,name,domains,dns_account_id,enabled) VALUES
 (1,'interrupted','["example.org"]',1,0),(2,'limited','["limited.example.org"]',1,0);
INSERT INTO issuers(id,cert_id,ca_account_id) VALUES(1,1,1),(2,2,1);
INSERT INTO jobs(id,issuer_id,kind,status,phase,work,attempts) VALUES(1,1,'issue','running','ordering',?4,1);
INSERT INTO jobs(id,issuer_id,kind,status,next_run_at,last_error) VALUES
 (2,2,'issue','queued',?5,json_object('code','rate_limited','retry_after_at',?5));`, ca.URL+"/directory", ca.URL+"/account", key, string(work), limitedUntil); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Scheduler.DailyInterval = time.Second
	cfg.Scheduler.MaxAttempts = 3
	cfg.Scheduler.PerCAConcurrency = 1

	restarted := New(db, cfg, nil)
	done := make(chan error, 1)
	go func() { done <- restarted.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("run scheduler: %v", err)
		}
	}()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var runningStatus, limitedStatus string
		var attempts, limitedAttempts int
		var next, retry, limitedDue sql.NullInt64
		err := db.QueryRowContext(ctx, `SELECT a.status,a.attempts,a.next_run_at,json_extract(a.last_error,'$.retry_after_at'),
 b.status,b.attempts,b.next_run_at FROM jobs a, jobs b WHERE a.id=1 AND b.id=2`).
			Scan(&runningStatus, &attempts, &next, &retry, &limitedStatus, &limitedAttempts, &limitedDue)
		if err != nil {
			t.Fatal(err)
		}
		if runningStatus != "running" {
			if runningStatus != "failed" || attempts != 1 || next.Valid || !retry.Valid || retry.Int64 < limitedUntil {
				t.Fatalf("interrupted job = %s, attempts %d, next run %v, upstream limit %v", runningStatus, attempts, next, retry)
			}
			if limitedStatus != "queued" || limitedAttempts != 0 || limitedDue.Int64 != limitedUntil {
				t.Fatalf("queued job = %s, attempts %d, next run %v", limitedStatus, limitedAttempts, limitedDue)
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("restarted scheduler did not resume the persisted order")
		case <-ticker.C:
		}
	}
}

func TestExhaustedIssuerStopsRetryWithoutAffectingSibling(t *testing.T) {
	ctx := t.Context()
	db := openWorkflowDB(t)
	if _, err := db.ExecContext(ctx, `
INSERT INTO dns_accounts VALUES(1,'dns','cloudflare','{}');
INSERT INTO ca_accounts VALUES
 (1,'alpha','{"alias":"alpha","url":"https://alpha.example/directory"}','alpha@example.org','https://alpha.example/account',''),
 (2,'beta','{"alias":"beta","url":"https://beta.example/directory"}','beta@example.org','https://beta.example/account','');
INSERT INTO certs(id,name,domains,dns_account_id) VALUES(1,'site','["example.org"]',1);
INSERT INTO issuers(id,cert_id,ca_account_id,renew_on,not_before,not_after,fullchain_pem,private_key_pem) VALUES
 (1,1,1,'2026-12-13',100,200,'alpha chain','alpha key'),
 (2,1,2,'2026-12-13',100,200,'beta chain','beta key');
INSERT INTO jobs(id,issuer_id,kind,status,attempts) VALUES
 (1,1,'issue','running',7),(2,2,'issue','succeeded',1),
 (3,1,'publish','succeeded',1),(4,2,'publish','succeeded',1);`); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Scheduler.MaxAttempts = 7
	cfg.Scheduler.DailyInterval = time.Hour
	engine := New(db, cfg, nil)
	now := time.Unix(1_800_000_000, 0)

	if err := engine.fail(ctx, 1, errors.New("temporary CA failure"), now); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.scan(ctx, now); err != nil {
		t.Fatal(err)
	}

	var status, siblingStatus, chain string
	var next sql.NullInt64
	var enabled bool
	err := db.QueryRowContext(ctx, `SELECT j.status,j.next_run_at,i.fullchain_pem,c.enabled,
 (SELECT status FROM jobs WHERE id=2)
 FROM jobs j JOIN issuers i ON i.id=j.issuer_id JOIN certs c ON c.id=i.cert_id
 WHERE j.id=1`).Scan(&status, &next, &chain, &enabled, &siblingStatus)
	if err != nil {
		t.Fatal(err)
	}
	if status != "failed" || next.Valid || chain != "alpha chain" || !enabled || siblingStatus != "queued" {
		t.Fatalf("failed instance status/schedule/chain = %q/%v/%q, enabled = %t, sibling status = %q, want failed/no schedule/alpha chain, true, queued",
			status, next, chain, enabled, siblingStatus)
	}
}

func TestDisabledIssuanceCommitsUploadWorkAndWritesLocal(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	db := openWorkflowDB(t)
	setupPublish(t, db)
	if _, err := db.ExecContext(ctx, `
INSERT INTO storages(id,name,type,endpoint,region,bucket,access_key_id,secret_access_key)
 VALUES(12,'edge','s3','','us-east-1','edge',?1,?2);
UPDATE certs SET storage_ids='[12]',enabled=0 WHERE id=1;
UPDATE jobs SET status='succeeded',
 results='{"12":{"status":"succeeded","not_before":50,"not_after":150,"encryption":"age"}}' WHERE id=1;
INSERT INTO jobs(id,issuer_id,kind,status) VALUES(2,1,'issue','running');`, rand.Text(), rand.Text()); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{LocalStorage: root}
	now := time.Now()
	job := issuance{id: 2, issuerID: 1, certID: 1, alias: "alpha", order: orderState{Key: "new key"}}
	result := acme.Result{Chain: "new chain", NotBefore: now.Unix(), NotAfter: now.Add(day).Unix()}

	issuing := New(db, cfg, nil)
	if err := issuing.commit(ctx, &job, result, now); err != nil {
		t.Fatal(err)
	}

	var status, target, encryption, work, issueStatus string
	var before, after int64
	err := db.QueryRowContext(ctx, `SELECT status,work,json_extract(results,'$.12.status'),
 json_extract(results,'$.12.not_before'),json_extract(results,'$.12.not_after'),
 json_extract(results,'$.12.encryption'),(SELECT status FROM jobs WHERE id=2) FROM jobs WHERE id=1`).
		Scan(&status, &work, &target, &before, &after, &encryption, &issueStatus)
	if err != nil {
		t.Fatal(err)
	}
	if issueStatus != "succeeded" || status != "queued" || work != `{"pending_s3":[12]}` || target != "pending" {
		t.Errorf("issue = %s, publication = %s/%s, work = %s", issueStatus, status, target, work)
	}
	if before != 50 || after != 150 || encryption != "age" {
		t.Errorf("last success = %d/%d/%s, want 50/150/age", before, after, encryption)
	}
	chain, err := os.ReadFile(filepath.Join(root, "alpha", "site", "fullchain.pem"))
	if err != nil || string(chain) != result.Chain {
		t.Fatalf("local chain = %q, error = %v", chain, err)
	}
}

func TestIssuanceWithoutRemoteStorageCommitsDespiteLocalWriteFailure(t *testing.T) {
	ctx := t.Context()
	db := openWorkflowDB(t)
	setupPublish(t, db)
	if _, err := db.ExecContext(ctx, "INSERT INTO jobs(id,issuer_id,kind,status) VALUES(2,1,'issue','running')"); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(root, nil, 0600); err != nil {
		t.Fatal(err)
	}
	engine := New(db, &config.Config{LocalStorage: root}, nil)
	now := time.Now()
	job := issuance{id: 2, issuerID: 1, certID: 1, alias: "alpha", order: orderState{Key: "new key"}}
	result := acme.Result{Chain: "new chain", NotBefore: now.Unix(), NotAfter: now.Add(day).Unix()}

	if err := engine.commit(ctx, &job, result, now); err != nil {
		t.Fatal(err)
	}

	var chain, key, issueStatus, publishStatus string
	var work sql.NullString
	err := db.QueryRowContext(ctx, `SELECT i.fullchain_pem,i.private_key_pem,j.status,p.status,p.work
 FROM issuers i JOIN jobs j ON j.issuer_id=i.id AND j.kind='issue'
 JOIN jobs p ON p.issuer_id=i.id AND p.kind='publish' WHERE i.id=1`).
		Scan(&chain, &key, &issueStatus, &publishStatus, &work)
	if err != nil {
		t.Fatal(err)
	}
	if chain != result.Chain || key != job.order.Key || issueStatus != "succeeded" || publishStatus != "idle" || work.Valid {
		t.Errorf("fresh certificate = %t, issue = %s, publication = %s, work = %v",
			chain == result.Chain && key == job.order.Key, issueStatus, publishStatus, work)
	}
}
