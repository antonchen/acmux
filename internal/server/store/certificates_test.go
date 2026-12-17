package store_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"acmux/internal/server/store"
)

func openStoreTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
	return db
}

func seedStoreAccounts(t *testing.T, db *sql.DB, aliases ...string) (int64, []int64) {
	t.Helper()
	result, err := db.ExecContext(t.Context(), `INSERT INTO dns_accounts(name,provider,credentials)
 VALUES('dns','cloudflare','{}')`)
	if err != nil {
		t.Fatal(err)
	}
	dnsID, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	caIDs := make([]int64, 0, len(aliases))
	for _, alias := range aliases {
		directory, err := json.Marshal(map[string]string{
			"alias": alias,
			"url":   "https://ca.example/" + alias + "/directory",
		})
		if err != nil {
			t.Fatal(err)
		}
		result, err := db.ExecContext(t.Context(), `INSERT INTO ca_accounts(name,directory,email,account_url,private_key_pem)
 VALUES(?,?,?,'https://ca.example/account/'||?,'key')`, alias, string(directory), alias+"@example.org", alias)
		if err != nil {
			t.Fatal(err)
		}
		id, err := result.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		caIDs = append(caIDs, id)
	}
	return dnsID, caIDs
}

func seedStoreTargets(t *testing.T, db *sql.DB, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := db.ExecContext(t.Context(), `INSERT INTO storages(name,type,region,bucket,access_key_id,secret_access_key)
 VALUES(?,'s3','test-region','test-bucket','test-access','test-secret')`, name); err != nil {
			t.Fatal(err)
		}
	}
}

func createStoreTestCertificate(t *testing.T, db *sql.DB, name string, dnsID int64, caIDs []int64, enabled bool) int64 {
	t.Helper()
	created, err := store.CreateCertificate(t.Context(), db, store.Certificate{
		Name: name, Domains: []string{"example.org"}, DNSAccountID: dnsID,
		CAAccountIDs: caIDs, KeyType: "EC384", Enabled: enabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	return created.ID
}

func TestCreateCertificateCreatesOneCompleteTaskPairPerCA(t *testing.T) {
	db := openStoreTestDB(t)
	dnsID, caIDs := seedStoreAccounts(t, db, "alpha", "beta")
	created, err := store.CreateCertificate(t.Context(), db, store.Certificate{
		Name: "example.org", Domains: []string{"example.org"}, DNSAccountID: dnsID,
		CAAccountIDs: caIDs, KeyType: "EC384", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(created.TaskIDs) != len(caIDs) {
		t.Fatalf("CreateCertificate() returned %d task groups, want %d", len(created.TaskIDs), len(caIDs))
	}
	for i, group := range created.TaskIDs {
		if len(group.IDs) != 1 {
			t.Fatalf("issuer %d task_ids = %v, want one queued issue task", group.IssuerID, group.IDs)
		}
		var issueStatus, publishStatus string
		if err := db.QueryRowContext(t.Context(), `SELECT issue.status,publish.status FROM jobs issue JOIN jobs publish
 ON publish.issuer_id=issue.issuer_id WHERE issue.issuer_id=? AND issue.id=? AND publish.kind='publish'`, group.IssuerID, group.IDs[0]).
			Scan(&issueStatus, &publishStatus); err != nil {
			t.Fatal(err)
		}
		if issueStatus != "queued" || publishStatus != "idle" {
			t.Fatalf("CA %q issue/publish status = %s/%s, want queued/idle", []string{"alpha", "beta"}[i], issueStatus, publishStatus)
		}
	}
	var issuers, tasks int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*),(SELECT count(*) FROM jobs j JOIN issuers i ON i.id=j.issuer_id WHERE i.cert_id=?)
 FROM issuers WHERE cert_id=?`, created.ID, created.ID).Scan(&issuers, &tasks); err != nil {
		t.Fatal(err)
	}
	if issuers != 2 || tasks != 4 {
		t.Fatalf("created issuer/task counts = %d/%d, want 2/4", issuers, tasks)
	}
}

func TestCreateCertificateRejectsInvalidSelectionsAtomically(t *testing.T) {
	cases := []struct {
		name       string
		caIDs      func([]int64) []int64
		invalidate func(*testing.T, *sql.DB, int64, []int64) (int64, []int64)
		storageIDs []int64
	}{
		{name: "empty CA list", caIDs: func([]int64) []int64 { return nil }},
		{name: "duplicate CA ID", caIDs: func(ids []int64) []int64 { return []int64{ids[0], ids[0]} }},
		{name: "unknown CA ID", caIDs: func(ids []int64) []int64 { return []int64{ids[0], ids[1] + 100} }},
		{name: "duplicate directory alias", caIDs: func(ids []int64) []int64 { return ids }, invalidate: func(t *testing.T, db *sql.DB, dnsID int64, ids []int64) (int64, []int64) {
			t.Helper()
			if _, err := db.ExecContext(t.Context(), `UPDATE ca_accounts SET directory=json_set(directory,'$.alias','alpha'),
 account_url='https://ca.example/account/duplicate' WHERE id=?`, ids[1]); err != nil {
				t.Fatal(err)
			}
			return dnsID, ids
		}},
		{name: "unknown DNS ID", caIDs: func(ids []int64) []int64 { return ids }, invalidate: func(_ *testing.T, _ *sql.DB, dnsID int64, ids []int64) (int64, []int64) { return dnsID + 100, ids }},
		{name: "nonpositive storage ID", storageIDs: []int64{0}},
		{name: "duplicate storage ID", storageIDs: []int64{1, 1}},
		{name: "unknown storage ID", storageIDs: []int64{2}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := openStoreTestDB(t)
			dnsID, registeredCAIDs := seedStoreAccounts(t, db, "alpha", "beta")
			seedStoreTargets(t, db, "edge")
			caIDs := registeredCAIDs
			if tc.caIDs != nil {
				caIDs = tc.caIDs(registeredCAIDs)
			}
			if tc.invalidate != nil {
				dnsID, caIDs = tc.invalidate(t, db, dnsID, caIDs)
			}
			_, err := store.CreateCertificate(t.Context(), db, store.Certificate{
				Name: "example.org", Domains: []string{"example.org"}, DNSAccountID: dnsID,
				CAAccountIDs: caIDs, KeyType: "EC384", Enabled: true, StorageIDs: tc.storageIDs,
			})
			if !errors.Is(err, store.ErrReference) {
				t.Fatalf("CreateCertificate() error = %v, want ErrReference", err)
			}
			var certs, issuers, jobs int
			if err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM certs),(SELECT count(*) FROM issuers),(SELECT count(*) FROM jobs)`).
				Scan(&certs, &issuers, &jobs); err != nil {
				t.Fatal(err)
			}
			if certs != 0 || issuers != 0 || jobs != 0 {
				t.Fatalf("rows after rejected write = certs:%d issuers:%d jobs:%d, want all zero", certs, issuers, jobs)
			}
		})
	}
}

func TestCreateCertificateRollsBackWhenSecondIssuerCannotSchedule(t *testing.T) {
	ctx := t.Context()
	db := openStoreTestDB(t)
	dnsID, caIDs := seedStoreAccounts(t, db, "alpha", "beta")
	// Abort after the first CA has already inserted its issuer and tasks.
	if _, err := db.ExecContext(ctx, `CREATE TRIGGER reject_beta_publish BEFORE INSERT ON jobs
 WHEN new.kind='publish' AND (SELECT ca_account_id FROM issuers WHERE id=new.issuer_id)=2
 BEGIN SELECT raise(ABORT,'test write failure'); END;`); err != nil {
		t.Fatal(err)
	}

	_, err := store.CreateCertificate(ctx, db, store.Certificate{
		Name: "site", Domains: []string{"example.org"}, DNSAccountID: dnsID,
		CAAccountIDs: caIDs, KeyType: "EC384", Enabled: true,
	})

	if err == nil {
		t.Error("CreateCertificate() error = nil, want write failure")
	}
	var configs, issuers, jobs int
	err = db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM certs),
 (SELECT count(*) FROM issuers),(SELECT count(*) FROM jobs)`).Scan(&configs, &issuers, &jobs)
	if err != nil {
		t.Fatal(err)
	}
	if configs != 0 || issuers != 0 || jobs != 0 {
		t.Errorf("rows after failed write = %d/%d/%d, want 0/0/0", configs, issuers, jobs)
	}
}

func TestReplaceReconcilesIssuersByDirectoryAlias(t *testing.T) {
	db := openStoreTestDB(t)
	dnsID, caIDs := seedStoreAccounts(t, db, "alpha", "beta", "gamma")
	certID := createStoreTestCertificate(t, db, "example.org", dnsID, caIDs[:2], true)
	var oldAlpha, oldBeta int64
	if err := db.QueryRowContext(t.Context(), "SELECT id FROM issuers WHERE cert_id=? AND ca_account_id=?", certID, caIDs[0]).Scan(&oldAlpha); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(t.Context(), "SELECT id FROM issuers WHERE cert_id=? AND ca_account_id=?", certID, caIDs[1]).Scan(&oldBeta); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE jobs SET status='succeeded',next_run_at=NULL WHERE issuer_id IN (?,?) AND kind='issue'`, oldAlpha, oldBeta); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE issuers SET fullchain_pem='chain',private_key_pem='key',not_before=100,not_after=200,renew_on='2099-01-01' WHERE id IN (?,?)`, oldAlpha, oldBeta); err != nil {
		t.Fatal(err)
	}

	next := store.Certificate{
		Name: "example.org", Domains: []string{"example.org"}, DNSAccountID: dnsID,
		CAAccountIDs: []int64{caIDs[2], caIDs[1]}, KeyType: "EC384", Enabled: true,
	}
	preview, err := store.PreviewCertificate(t.Context(), db, certID, next, 7, neverBusy)
	if err != nil {
		t.Fatal(err)
	}
	if changes := preview.Changes; len(changes) != 3 ||
		changes[0].CA != "gamma" || changes[0].Instance != "add" || changes[0].Issue != "queue" || changes[0].IssuerID != nil ||
		changes[1].CA != "beta" || changes[1].Instance != "keep" || changes[1].Issue != "unchanged" ||
		changes[2].CA != "alpha" || changes[2].Instance != "remove" || changes[2].RemoveLocalName != "example.org" {
		t.Fatalf("PreviewCertificate() changes = %+v, want add gamma, keep beta, remove alpha", changes)
	}
	result, err := store.Replace(t.Context(), db, certID, next, 7, neverBusy)
	if err != nil {
		t.Fatal(err)
	}
	var retainedID int64
	if err := db.QueryRowContext(t.Context(), "SELECT id FROM issuers WHERE cert_id=? AND ca_account_id=?", certID, caIDs[1]).Scan(&retainedID); err != nil {
		t.Fatal(err)
	}
	if retainedID != oldBeta {
		t.Fatalf("beta issuer ID = %d, want preserved ID %d", retainedID, oldBeta)
	}
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM issuers WHERE id=?", oldAlpha).Scan(&retainedID); err != nil {
		t.Fatal(err)
	}
	if retainedID != 0 {
		t.Fatalf("removed alpha issuer still exists, count = %d", retainedID)
	}
	if len(result.Removed) != 1 || result.Removed[0] != (store.RemovedIssuer{Alias: "alpha", Name: "example.org"}) {
		t.Fatalf("removed issuer outputs = %#v, want alpha/example.org", result.Removed)
	}
	if len(result.TaskIDs) != 1 || len(result.TaskIDs[0].IDs) != 1 {
		t.Fatalf("replacement scheduled task groups = %#v, want only the new CA issue task", result.TaskIDs)
	}
	var newIssuerID int64
	if err := db.QueryRowContext(t.Context(), "SELECT id FROM issuers WHERE cert_id=? AND ca_account_id=?", certID, caIDs[2]).Scan(&newIssuerID); err != nil {
		t.Fatal(err)
	}
	if result.TaskIDs[0].IssuerID != newIssuerID {
		t.Fatalf("new issuer task belongs to issuer %d, want %d", result.TaskIDs[0].IssuerID, newIssuerID)
	}
	var newIssueStatus, retainedIssueStatus string
	if err := db.QueryRowContext(t.Context(), `SELECT status FROM jobs WHERE issuer_id=? AND kind='issue'`, newIssuerID).Scan(&newIssueStatus); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(t.Context(), `SELECT status FROM jobs WHERE issuer_id=? AND kind='issue'`, oldBeta).Scan(&retainedIssueStatus); err != nil {
		t.Fatal(err)
	}
	if newIssueStatus != "queued" || retainedIssueStatus != "succeeded" {
		t.Fatalf("new/retained issue status = %q/%q, want queued/succeeded", newIssueStatus, retainedIssueStatus)
	}
}

func TestReplaceAccountWithinAliasKeepsOldCertificateUntilReissued(t *testing.T) {
	db := openStoreTestDB(t)
	dnsID, caIDs := seedStoreAccounts(t, db, "alpha", "beta", "gamma")
	certID := createStoreTestCertificate(t, db, "example.org", dnsID, caIDs[:2], true)
	var alphaIssuerID int64
	if err := db.QueryRowContext(t.Context(), "SELECT id FROM issuers WHERE cert_id=? AND ca_account_id=?", certID, caIDs[0]).Scan(&alphaIssuerID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE issuers SET fullchain_pem='old chain',private_key_pem='old key',
 not_before=100,not_after=200,renew_on='2099-01-01' WHERE id=?`, alphaIssuerID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE jobs SET status='succeeded',attempts=3 WHERE issuer_id=? AND kind='issue'`, alphaIssuerID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE ca_accounts SET directory=json_set(directory,'$.alias','alpha'),
 account_url='https://ca.example/account/alpha-new' WHERE id=?`, caIDs[2]); err != nil {
		t.Fatal(err)
	}
	next := store.Certificate{
		Name: "example.org", Domains: []string{"example.org"}, DNSAccountID: dnsID,
		CAAccountIDs: []int64{caIDs[2], caIDs[1]}, KeyType: "EC384", Enabled: true,
	}
	preview, err := store.PreviewCertificate(t.Context(), db, certID, next, 7, neverBusy)
	if err != nil {
		t.Fatal(err)
	}
	if change := preview.Changes[0]; change.Instance != "replace_account" || change.IssuerID == nil ||
		*change.IssuerID != alphaIssuerID || change.Issue != "queue" {
		t.Fatalf("PreviewCertificate() first change = %+v, want reissue with the same issuer ID", change)
	}
	result, err := store.Replace(t.Context(), db, certID, next, 7, neverBusy)
	if err != nil {
		t.Fatal(err)
	}
	var issuerID, accountID int64
	var chain, key, issueStatus string
	var attempts int
	if err := db.QueryRowContext(t.Context(), `SELECT i.id,i.ca_account_id,i.fullchain_pem,i.private_key_pem,j.status,j.attempts
 FROM issuers i JOIN jobs j ON j.issuer_id=i.id AND j.kind='issue' WHERE i.cert_id=? AND json_extract((SELECT directory FROM ca_accounts WHERE id=i.ca_account_id),'$.alias')='alpha'`, certID).
		Scan(&issuerID, &accountID, &chain, &key, &issueStatus, &attempts); err != nil {
		t.Fatal(err)
	}
	if issuerID != alphaIssuerID || accountID != caIDs[2] || chain != "old chain" || key != "old key" || issueStatus != "queued" || attempts != 0 {
		t.Fatalf("replaced issuer = id:%d account:%d chain:%q key:%q task:%s attempts:%d", issuerID, accountID, chain, key, issueStatus, attempts)
	}
	if len(result.TaskIDs) != 1 || result.TaskIDs[0].IssuerID != alphaIssuerID || len(result.TaskIDs[0].IDs) != 1 {
		t.Fatalf("replacement task groups = %#v, want queued issue task for preserved issuer", result.TaskIDs)
	}
}

func TestReplaceDisableChangeAndReenableQueuesAffectedIssuers(t *testing.T) {
	db := openStoreTestDB(t)
	dnsID, caIDs := seedStoreAccounts(t, db, "alpha", "beta")
	certID := createStoreTestCertificate(t, db, "example.org", dnsID, caIDs, true)
	if _, err := db.ExecContext(t.Context(), `UPDATE issuers SET fullchain_pem='chain',private_key_pem='key',
 not_before=100,not_after=4102444800,renew_on='2099-01-01' WHERE cert_id=?`, certID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE jobs SET status='succeeded',next_run_at=NULL
 WHERE kind='issue' AND issuer_id IN (SELECT id FROM issuers WHERE cert_id=?)`, certID); err != nil {
		t.Fatal(err)
	}
	update := func(enabled bool, domains []string) error {
		_, err := store.Replace(t.Context(), db, certID, store.Certificate{
			Name: "example.org", Domains: domains, DNSAccountID: dnsID,
			CAAccountIDs: caIDs, KeyType: "EC384", Enabled: enabled,
		}, 7, neverBusy)
		return err
	}
	if err := update(false, []string{"www.example.org"}); err != nil {
		t.Fatal(err)
	}
	var nullRenewals int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM issuers WHERE cert_id=? AND renew_on IS NULL", certID).Scan(&nullRenewals); err != nil {
		t.Fatal(err)
	}
	if nullRenewals != 2 {
		t.Fatalf("disabled changed config has %d empty renew_on values, want 2", nullRenewals)
	}
	if err := update(true, []string{"www.example.org"}); err != nil {
		t.Fatal(err)
	}
	var queued int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM jobs WHERE kind='issue' AND status='queued' AND issuer_id IN (SELECT id FROM issuers WHERE cert_id=?)", certID).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if queued != 2 {
		t.Fatalf("reenable queued %d issuers after domain change, want 2", queued)
	}
}

func TestReplaceAddsOnlyNewStorageTargetAndRemovesDeletedResult(t *testing.T) {
	db := openStoreTestDB(t)
	dnsID, caIDs := seedStoreAccounts(t, db, "alpha")
	seedStoreTargets(t, db, "old", "edge")
	created, createErr := store.CreateCertificate(t.Context(), db, store.Certificate{
		Name: "example.org", Domains: []string{"example.org"}, DNSAccountID: dnsID,
		CAAccountIDs: caIDs, KeyType: "EC384", Enabled: true, StorageIDs: []int64{1},
	})
	if createErr != nil {
		t.Fatal(createErr)
	}
	var issuerID, publishID int64
	if err := db.QueryRowContext(t.Context(), "SELECT id FROM issuers WHERE cert_id=?", created.ID).Scan(&issuerID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(t.Context(), "SELECT id FROM jobs WHERE issuer_id=? AND kind='publish'", issuerID).Scan(&publishID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE issuers SET fullchain_pem='chain',private_key_pem='key',not_before=100,not_after=200 WHERE id=?`, issuerID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE jobs SET status='succeeded',results='{"1":{"status":"succeeded"}}' WHERE id=?`, publishID); err != nil {
		t.Fatal(err)
	}
	result, err := store.Replace(t.Context(), db, created.ID, store.Certificate{
		Name: "example.org", Domains: []string{"example.org"}, DNSAccountID: dnsID,
		CAAccountIDs: caIDs, KeyType: "EC384", Enabled: true, StorageIDs: []int64{2, 1},
	}, 7, neverBusy)
	if err != nil {
		t.Fatal(err)
	}
	var storedIDs, work, results string
	var status string
	if scanErr := db.QueryRowContext(t.Context(), `SELECT c.storage_ids,j.work,j.results,j.status FROM certs c JOIN issuers i ON i.cert_id=c.id
 JOIN jobs j ON j.issuer_id=i.id AND j.kind='publish' WHERE c.id=?`, created.ID).Scan(&storedIDs, &work, &results, &status); scanErr != nil {
		t.Fatal(scanErr)
	}
	if storedIDs != `[1,2]` || !strings.Contains(work, `"pending_s3":[2]`) || status != "queued" || !strings.Contains(results, `"1":{"status":"succeeded"}`) {
		t.Fatalf("storage update state = ids:%s work:%s results:%s status:%s", storedIDs, work, results, status)
	}
	if len(result.TaskIDs) != 1 || result.TaskIDs[0].IssuerID != issuerID || len(result.TaskIDs[0].IDs) != 1 || result.TaskIDs[0].IDs[0] != publishID {
		t.Fatalf("storage update task IDs = %#v, want publish task %d", result.TaskIDs, publishID)
	}
	next := store.Certificate{
		Name: "example.org", Domains: []string{"example.org"}, DNSAccountID: dnsID,
		CAAccountIDs: caIDs, KeyType: "EC384", Enabled: true,
	}
	preview, err := store.PreviewCertificate(t.Context(), db, created.ID, next, 7, neverBusy)
	if err != nil {
		t.Fatal(err)
	}
	change := preview.Changes[0]
	if !slices.Equal(change.RemovedStorageIDs, []int64{1, 2}) || !slices.Equal(change.CancelledStorageIDs, []int64{2}) {
		t.Fatalf("preview removed/cancelled storage IDs = %v/%v, want [1 2]/[2]", change.RemovedStorageIDs, change.CancelledStorageIDs)
	}
	result, err = store.Replace(t.Context(), db, created.ID, next, 7, neverBusy)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.TaskIDs) != 0 {
		t.Fatalf("removing all storage targets scheduled tasks %v, want none", result.TaskIDs)
	}
	var finalIDs, finalResults, finalStatus string
	var finalWork sql.NullString
	if err := db.QueryRowContext(t.Context(), `SELECT c.storage_ids,j.work,j.results,j.status FROM certs c JOIN issuers i ON i.cert_id=c.id
 JOIN jobs j ON j.issuer_id=i.id AND j.kind='publish' WHERE c.id=?`, created.ID).Scan(&finalIDs, &finalWork, &finalResults, &finalStatus); err != nil {
		t.Fatal(err)
	}
	if finalIDs != `[]` || finalWork.Valid || finalResults != `{}` || finalStatus != "idle" {
		t.Fatalf("state after removing targets = ids:%s work:%v results:%s status:%s, want []/NULL/{}/idle", finalIDs, finalWork, finalResults, finalStatus)
	}
}

func TestReplaceRejectsRunningIssuerWithoutChangingConfiguration(t *testing.T) {
	db := openStoreTestDB(t)
	dnsID, caIDs := seedStoreAccounts(t, db, "alpha")
	certID := createStoreTestCertificate(t, db, "example.org", dnsID, caIDs, true)
	if _, err := db.ExecContext(t.Context(), `UPDATE jobs SET status='running' WHERE issuer_id=(SELECT id FROM issuers WHERE cert_id=?) AND kind='issue'`, certID); err != nil {
		t.Fatal(err)
	}
	_, err := store.Replace(t.Context(), db, certID, store.Certificate{
		Name: "example.org", Domains: []string{"www.example.org"}, DNSAccountID: dnsID,
		CAAccountIDs: caIDs, KeyType: "EC384", Enabled: true,
	}, 7, neverBusy)
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("Replace() error = %v, want ErrConflict", err)
	}
	var domains, status string
	if err := db.QueryRowContext(t.Context(), `SELECT c.domains,j.status FROM certs c JOIN issuers i ON i.cert_id=c.id
 JOIN jobs j ON j.issuer_id=i.id AND j.kind='issue' WHERE c.id=?`, certID).Scan(&domains, &status); err != nil {
		t.Fatal(err)
	}
	if domains != `["example.org"]` || status != "running" {
		t.Fatalf("configuration after conflict = domains:%s status:%s, want original domains and running task", domains, status)
	}
}

func TestReplaceRejectsStorageDeletedAfterPreview(t *testing.T) {
	ctx := t.Context()
	db := openStoreTestDB(t)
	dnsID, caIDs := seedStoreAccounts(t, db, "alpha")
	certID := createStoreTestCertificate(t, db, "site", dnsID, caIDs, false)
	seedStoreTargets(t, db, "edge")
	var storageID int64
	if err := db.QueryRowContext(ctx, "SELECT id FROM storages WHERE name='edge'").Scan(&storageID); err != nil {
		t.Fatal(err)
	}
	cert := store.Certificate{Name: "site", Domains: []string{"example.org"}, DNSAccountID: dnsID,
		CAAccountIDs: caIDs, KeyType: "EC384", StorageIDs: []int64{storageID}}
	if _, err := store.PreviewCertificate(ctx, db, certID, cert, 7, neverBusy); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM storages WHERE id=?", storageID); err != nil {
		t.Fatal(err)
	}
	seedStoreTargets(t, db, "edge")

	_, err := store.Replace(ctx, db, certID, cert, 7, neverBusy)

	if !errors.Is(err, store.ErrReference) {
		t.Fatalf("Replace() after deleting and recreating target = %v, want ErrReference", err)
	}
	var ids string
	if err := db.QueryRowContext(ctx, "SELECT storage_ids FROM certs WHERE id=?", certID).Scan(&ids); err != nil {
		t.Fatal(err)
	}
	if ids != "[]" {
		t.Fatalf("storage_ids after rejected write = %s, want []", ids)
	}
}
