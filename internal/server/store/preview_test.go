package store_test

import (
	"database/sql"
	"slices"
	"testing"
	"time"

	"acmux/internal/server/store"
)

func neverBusy(int64) bool { return false }

func TestClosingCancelsUnclaimedWorkAndPreservesInFlightJobs(t *testing.T) {
	ctx := t.Context()
	db := openStoreTestDB(t)
	dnsID, accounts := seedStoreAccounts(t, db, "alpha", "beta")
	seedStoreTargets(t, db, "edge", "backup", "third")
	cert := store.Certificate{Name: "site", Domains: []string{"example.org"}, DNSAccountID: dnsID,
		CAAccountIDs: accounts, KeyType: "EC384", Enabled: true, StorageIDs: []int64{1, 2, 3}}
	created, createErr := store.CreateCertificate(ctx, db, cert)
	if createErr != nil {
		t.Fatal(createErr)
	}
	alpha, beta := created.TaskIDs[0].IssuerID, created.TaskIDs[1].IssuerID
	rateLimit := time.Now().Add(time.Hour).Unix()
	if _, err := db.ExecContext(ctx, `UPDATE jobs SET status=CASE issuer_id WHEN ? THEN 'running' ELSE 'retry_wait' END,
 phase='finalizing', attempts=2, work='{"order":{"url":"https://ca.example/order","csr":"Y3Ny","private_key_pem":"key"}}',
 next_run_at=CASE WHEN issuer_id=? THEN ? END,last_error=CASE WHEN issuer_id=? THEN json_object('retry_after_at',?) END
 WHERE kind='issue'`, alpha, beta, rateLimit, beta, rateLimit); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE jobs SET status=CASE issuer_id WHEN ? THEN 'queued' ELSE 'running' END,
 phase='publishing',next_run_at=CASE WHEN issuer_id=? THEN unixepoch() END,
 work='{"pending_s3":[1,2]}',
 results='{"1":{"status":"pending","not_before":100,"not_after":200,"encryption":"age"},
 "2":{"status":"failed","last_error":{"code":"upload_failed"}},"3":{"status":"succeeded"}}'
 WHERE kind='publish'`, alpha, alpha); err != nil {
		t.Fatal(err)
	}
	cert.Enabled = false

	preview, err := store.PreviewCertificate(ctx, db, created.ID, cert, 7, neverBusy)
	if err != nil {
		t.Fatal(err)
	}
	first, second := preview.Changes[0], preview.Changes[1]
	if first.Publish != "after_issue" || !slices.Equal(first.ContinuingTasks, []string{"issue"}) ||
		!slices.Equal(first.CancelledTasks, []string{"publish"}) ||
		!slices.Equal(first.CancelledStorageIDs, []int64{1, 2}) ||
		!slices.Equal(second.ContinuingTasks, []string{"publish"}) || !slices.Equal(second.CancelledTasks, []string{"issue"}) {
		t.Fatalf("PreviewCertificate() changes = %+v", preview.Changes)
	}
	var before string
	if err = db.QueryRowContext(ctx, "SELECT status FROM jobs WHERE issuer_id=? AND kind='publish'", alpha).Scan(&before); err != nil || before != "queued" {
		t.Fatalf("publication status after preview = %q, %v, want queued", before, err)
	}
	saved, err := store.Replace(ctx, db, created.ID, cert, 7, neverBusy)
	if err != nil || len(saved.TaskIDs) != 0 {
		t.Fatalf("Replace() = %+v, %v, want no new tasks", saved, err)
	}
	var matches int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM jobs WHERE
 (issuer_id=? AND kind='issue' AND status='running' AND phase='finalizing' AND attempts=2 AND work IS NOT NULL) OR
 (issuer_id=? AND kind='issue' AND status='idle' AND phase='finalizing' AND attempts=2 AND work IS NOT NULL
  AND next_run_at IS NULL AND json_extract(last_error,'$.retry_after_at')=?) OR
 (issuer_id=? AND kind='publish' AND status='running' AND work IS NOT NULL) OR
 (issuer_id=? AND kind='publish' AND status='idle' AND phase IS NULL AND work IS NULL AND next_run_at IS NULL
  AND json_extract(results,'$.1.status')='idle' AND json_extract(results,'$.1.not_before')=100
  AND json_extract(results,'$.1.not_after')=200 AND json_extract(results,'$.1.encryption')='age'
  AND json_extract(results,'$.2.status')='failed' AND json_extract(results,'$.2.last_error.code')='upload_failed'
  AND json_extract(results,'$.3.status')='succeeded')`, alpha, beta, rateLimit, beta, alpha).Scan(&matches); err != nil || matches != 4 {
		t.Fatalf("jobs matching post-close contract = %d, %v, want 4", matches, err)
	}
}

func TestReplacePreservesOrRestartsQueuedManualIssueAccordingToParameters(t *testing.T) {
	for _, tc := range []struct {
		name       string
		enabled    bool
		changeKey  bool
		wantStatus string
		wantWork   bool
	}{
		{name: "save while disabled", wantStatus: "queued", wantWork: true},
		{name: "reopen with manual issue queued", enabled: true, wantStatus: "queued", wantWork: true},
		{name: "change key while disabled", changeKey: true, wantStatus: "idle"},
		{name: "change key while enabling", enabled: true, changeKey: true, wantStatus: "queued"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			db := openStoreTestDB(t)
			dnsID, accounts := seedStoreAccounts(t, db, "alpha")
			id := createStoreTestCertificate(t, db, "site", dnsID, accounts, false)
			rateLimit := time.Now().Add(time.Hour).Unix()
			runAt := rateLimit + 60
			if _, err := db.ExecContext(ctx, `UPDATE jobs SET status='queued',phase='finalizing',attempts=2,next_run_at=?,
 last_error=json_object('retry_after_at',?),work='{"order":{"url":"https://ca.example/order"}}' WHERE kind='issue'`, runAt, rateLimit); err != nil {
				t.Fatal(err)
			}
			cert := store.Certificate{Name: "site", Domains: []string{"example.org"}, DNSAccountID: dnsID,
				CAAccountIDs: accounts, KeyType: "EC384", Enabled: tc.enabled}
			if tc.changeKey {
				cert.KeyType = "EC256"
			}

			result, err := store.Replace(ctx, db, id, cert, 7, neverBusy)

			if err != nil {
				t.Fatal(err)
			}
			var status, phase string
			var hasWork bool
			var retryAfter int64
			var due sql.NullInt64
			if err := db.QueryRowContext(ctx, `SELECT status,coalesce(phase,''),work IS NOT NULL,next_run_at,
 json_extract(last_error,'$.retry_after_at') FROM jobs WHERE kind='issue'`).Scan(&status, &phase, &hasWork, &due, &retryAfter); err != nil {
				t.Fatal(err)
			}
			if status != tc.wantStatus || hasWork != tc.wantWork || retryAfter != rateLimit {
				t.Fatalf("issue status/work/limit = %q/%t/%d, want %q/%t/%d", status, hasWork, retryAfter, tc.wantStatus, tc.wantWork, rateLimit)
			}
			switch {
			case tc.wantWork:
				if phase != "finalizing" || !due.Valid || due.Int64 != runAt || len(result.TaskIDs) != 0 {
					t.Fatalf("preserved issue phase/due/tasks = %q/%+v/%v", phase, due, result.TaskIDs)
				}
			case tc.enabled:
				if phase != "ordering" || !due.Valid || due.Int64 != rateLimit || len(result.TaskIDs) != 1 {
					t.Fatalf("new order phase/due/tasks = %q/%+v/%v", phase, due, result.TaskIDs)
				}
			default:
				if phase != "" || due.Valid || len(result.TaskIDs) != 0 {
					t.Fatalf("cancelled issue phase/due/tasks = %q/%+v/%v", phase, due, result.TaskIDs)
				}
			}
		})
	}
}

func TestReopenUsesOrderAndRenewalStateOfEachIssuer(t *testing.T) {
	ctx := t.Context()
	db := openStoreTestDB(t)
	dnsID, accounts := seedStoreAccounts(t, db, "alpha", "beta", "gamma")
	cert := store.Certificate{Name: "site", Domains: []string{"example.org"}, DNSAccountID: dnsID,
		CAAccountIDs: accounts, KeyType: "EC384", Enabled: false}
	created, createErr := store.CreateCertificate(ctx, db, cert)
	if createErr != nil {
		t.Fatal(createErr)
	}
	alpha, beta, gamma := created.TaskIDs[0].IssuerID, created.TaskIDs[1].IssuerID, created.TaskIDs[2].IssuerID
	rateLimit := time.Now().Add(time.Hour).Unix()
	if _, err := db.ExecContext(ctx, `UPDATE jobs SET phase='finalizing',attempts=1,work='{"order":{"url":"https://ca.example/order"}}',
 last_error=json_object('retry_after_at',?) WHERE issuer_id=? AND kind='issue'`, rateLimit, alpha); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE issuers SET fullchain_pem='chain',private_key_pem='key',not_before=100,
 not_after=unixepoch()+86400,renew_on=CASE id WHEN ? THEN date('now','+1 day') ELSE date('now') END
 WHERE id IN (?,?)`, beta, beta, gamma); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE jobs SET status='succeeded',attempts=7 WHERE issuer_id IN (?,?) AND kind='issue'", beta, gamma); err != nil {
		t.Fatal(err)
	}
	cert.Enabled = true

	result, err := store.Replace(ctx, db, created.ID, cert, 7, neverBusy)

	if err != nil || len(result.TaskIDs) != 2 || result.TaskIDs[0].IssuerID != alpha || result.TaskIDs[1].IssuerID != gamma {
		t.Fatalf("Replace() = %+v, %v, want alpha and gamma scheduled", result, err)
	}
	var matched bool
	if err := db.QueryRowContext(ctx, `SELECT status='queued' AND phase='finalizing' AND attempts=1 AND work IS NOT NULL
 AND next_run_at=? FROM jobs WHERE issuer_id=? AND kind='issue'`, rateLimit, alpha).Scan(&matched); err != nil || !matched {
		t.Fatalf("alpha resumed existing order at upstream time = %t, %v", matched, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT status='queued' AND phase='ordering' AND attempts=0 AND work IS NULL
 FROM jobs WHERE issuer_id=? AND kind='issue'`, gamma).Scan(&matched); err != nil || !matched {
		t.Fatalf("gamma starts a new renewal round = %t, %v", matched, err)
	}
}

func TestDisabledStorageAdditionKeepsQueuedManualPublishScoped(t *testing.T) {
	ctx := t.Context()
	db := openStoreTestDB(t)
	dnsID, accounts := seedStoreAccounts(t, db, "alpha")
	seedStoreTargets(t, db, "edge", "backup")
	cert := store.Certificate{Name: "site", Domains: []string{"example.org"}, DNSAccountID: dnsID,
		CAAccountIDs: accounts, KeyType: "EC384", StorageIDs: []int64{1}}
	created, createErr := store.CreateCertificate(ctx, db, cert)
	if createErr != nil {
		t.Fatal(createErr)
	}
	if _, err := db.ExecContext(ctx, `UPDATE issuers SET fullchain_pem='chain',private_key_pem='key',not_before=100,not_after=200`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE jobs SET status='queued',phase='publishing',next_run_at=unixepoch(),
 work='{"pending_s3":[1]}',results='{"1":{"status":"pending"}}' WHERE kind='publish'`); err != nil {
		t.Fatal(err)
	}
	cert.StorageIDs = []int64{1, 2}

	preview, err := store.PreviewCertificate(ctx, db, created.ID, cert, 7, neverBusy)
	if err != nil {
		t.Fatal(err)
	}
	if change := preview.Changes[0]; change.Publish != "manual" || !slices.Equal(change.StorageIDs, []int64{2}) {
		t.Fatalf("PreviewCertificate() change = %+v, want backup available for manual publication", change)
	}
	result, err := store.Replace(ctx, db, created.ID, cert, 7, neverBusy)
	if err != nil || len(result.TaskIDs) != 0 {
		t.Fatalf("Replace() = %+v, %v, want no new tasks", result, err)
	}
	var preserved bool
	if err := db.QueryRowContext(ctx, `SELECT status='queued' AND json_extract(work,'$.pending_s3')='[1]'
 AND json_extract(results,'$.2') IS NULL FROM jobs WHERE kind='publish'`).Scan(&preserved); err != nil || !preserved {
		t.Fatalf("existing manual publication remains scoped to edge = %t, %v", preserved, err)
	}
}

func TestEnabledStorageAdditionDoesNotRequeueFailedTarget(t *testing.T) {
	ctx := t.Context()
	db := openStoreTestDB(t)
	dnsID, accounts := seedStoreAccounts(t, db, "alpha")
	seedStoreTargets(t, db, "edge", "backup")
	cert := store.Certificate{Name: "site", Domains: []string{"example.org"}, DNSAccountID: dnsID,
		CAAccountIDs: accounts, KeyType: "EC384", Enabled: true, StorageIDs: []int64{1}}
	created, createErr := store.CreateCertificate(ctx, db, cert)
	if createErr != nil {
		t.Fatal(createErr)
	}
	if _, err := db.ExecContext(ctx, `UPDATE issuers SET fullchain_pem='chain',private_key_pem='key',not_before=100,not_after=200`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE jobs SET status='failed',
 work='{"pending_s3":[1]}',
 results='{"1":{"status":"failed","not_after":200,"last_error":{"code":"upload_failed"}}}'
 WHERE kind='publish'`); err != nil {
		t.Fatal(err)
	}
	cert.StorageIDs = []int64{1, 2}

	result, err := store.Replace(ctx, db, created.ID, cert, 7, neverBusy)

	if err != nil || len(result.TaskIDs) != 1 {
		t.Fatalf("Replace() = %+v, %v, want one publication task", result, err)
	}
	var matches bool
	if err := db.QueryRowContext(ctx, `SELECT status='queued' AND json_extract(work,'$.pending_s3')='[2]'
 AND json_extract(results,'$.1.status')='failed' AND json_extract(results,'$.1.not_after')=200
 FROM jobs WHERE kind='publish'`).Scan(&matches); err != nil || !matches {
		t.Fatalf("only backup is queued and edge history is preserved = %t, %v", matches, err)
	}
}

func TestRenameReturnsOnlyImmediateLocalWrites(t *testing.T) {
	for _, tc := range []struct {
		name        string
		enabled     bool
		bindStorage bool
		changeKey   bool
		wantPublish string
		wantTasks   int
		wantWrite   bool
	}{
		{name: "local only", enabled: true, wantPublish: "unchanged", wantWrite: true},
		{name: "local and remote storage", enabled: true, bindStorage: true, wantPublish: "queue", wantTasks: 1, wantWrite: true},
		{name: "wait for issuance", enabled: true, changeKey: true, wantPublish: "after_issue", wantTasks: 1},
		{name: "manual", wantPublish: "manual"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			db := openStoreTestDB(t)
			dnsID, accounts := seedStoreAccounts(t, db, "alpha")
			cert := store.Certificate{Name: "before", Domains: []string{"example.org"}, DNSAccountID: dnsID,
				CAAccountIDs: accounts, KeyType: "EC384", Enabled: tc.enabled}
			if tc.bindStorage {
				seedStoreTargets(t, db, "edge")
				cert.StorageIDs = []int64{1}
			}
			created, err := store.CreateCertificate(ctx, db, cert)
			if err != nil {
				t.Fatal(err)
			}
			issuerID := created.TaskIDs[0].IssuerID
			if _, err := db.ExecContext(ctx, `UPDATE issuers SET fullchain_pem='chain',private_key_pem='key',not_before=100,not_after=200`); err != nil {
				t.Fatal(err)
			}
			if tc.bindStorage {
				if _, err := db.ExecContext(ctx, `UPDATE jobs SET status='succeeded',results='{"1":{"status":"succeeded","not_after":200}}'
 WHERE issuer_id=? AND kind='publish'`, issuerID); err != nil {
					t.Fatal(err)
				}
			}
			cert.Name = "after"
			if tc.changeKey {
				cert.KeyType = "EC256"
			}

			preview, err := store.PreviewCertificate(ctx, db, created.ID, cert, 7, neverBusy)
			if err != nil {
				t.Fatal(err)
			}
			change := preview.Changes[0]
			if change.Publish != tc.wantPublish || change.WriteLocalName != "after" {
				t.Fatalf("preview publish/write_local_name = %q/%q, want %q/after", change.Publish, change.WriteLocalName, tc.wantPublish)
			}
			result, err := store.Replace(ctx, db, created.ID, cert, 7, neverBusy)
			if err != nil {
				t.Fatal(err)
			}

			var wantWrites []int64
			if tc.wantWrite {
				wantWrites = []int64{issuerID}
			}
			if !slices.Equal(result.WriteLocalIDs, wantWrites) || len(result.TaskIDs) != tc.wantTasks {
				t.Fatalf("Replace() write IDs/task groups = %v/%v, want %v/%d groups", result.WriteLocalIDs, result.TaskIDs, wantWrites, tc.wantTasks)
			}
			var pending sql.NullString
			var status, results string
			if err := db.QueryRowContext(ctx, "SELECT status,work,results FROM jobs WHERE issuer_id=? AND kind='publish'", issuerID).
				Scan(&status, &pending, &results); err != nil {
				t.Fatal(err)
			}
			if tc.bindStorage {
				if status != "queued" || pending.String != `{"pending_s3":[1]}` || results != `{"1":{"status":"pending"}}` {
					t.Fatalf("renamed publication = %q/%v/%q, want only remote storage queued with a fresh result", status, pending, results)
				}
			} else if status != "idle" || pending.Valid || results != "{}" {
				t.Fatalf("renamed publication = %q/%v/%q, want idle/NULL/{}", status, pending, results)
			}
		})
	}
}
