package api_test

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"

	"acmux/internal/server/api"
	"acmux/internal/server/config"
	"acmux/internal/server/store"
	"acmux/internal/server/workflow"
)

func openTestDB(t *testing.T) *sql.DB {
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

func seedAccounts(t *testing.T, db *sql.DB, aliases ...string) (int64, []int64) {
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

func newTestServer(t *testing.T) (*api.Server, *config.Config) {
	t.Helper()
	db := openTestDB(t)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO storages(id,name,type,region,bucket,access_key_id,secret_access_key)
 VALUES(1,'edge','s3','test','edge','fixture','fixture'),(2,'backup','b2','test','backup','fixture','fixture')`); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{APIToken: rand.Text(), ClientToken: rand.Text(), LocalStorage: t.TempDir()}
	server := &api.Server{DB: db, Config: cfg, Engine: workflow.New(db, cfg, nil)}
	return server, cfg
}

func createTestCertificate(t *testing.T, db *sql.DB, name string, dnsID int64, caIDs []int64, storageIDs []int64, enabled bool) (int64, []int64) {
	t.Helper()
	created, err := store.CreateCertificate(t.Context(), db, store.Certificate{
		Name: name, Domains: []string{"example.org"}, DNSAccountID: dnsID,
		CAAccountIDs: caIDs, KeyType: "EC384", Enabled: enabled, StorageIDs: storageIDs,
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(t.Context(), "SELECT id FROM issuers WHERE cert_id=? ORDER BY id", created.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Errorf("close issuer rows: %v", err)
		}
	}()
	var issuerIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		issuerIDs = append(issuerIDs, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return created.ID, issuerIDs
}

func giveIssuerCertificate(t *testing.T, db *sql.DB, issuerID int64) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), `UPDATE issuers SET fullchain_pem='chain',private_key_pem='key',
 not_before=100,not_after=200,renew_on='2099-01-01' WHERE id=?`, issuerID)
	if err != nil {
		t.Fatal(err)
	}
}
