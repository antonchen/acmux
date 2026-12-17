package store_test

import (
	"errors"
	"testing"

	"acmux/internal/server/acme"
	"acmux/internal/server/store"
)

func TestSSLComOrderSelectsMatchingRegistration(t *testing.T) {
	ctx := t.Context()
	db := openStoreTestDB(t)
	_, ids := seedStoreAccounts(t, db, "sslcom")
	const rsaDirectory = "https://acme.ssl.com/sslcom-dv-rsa"
	const eccDirectory = "https://acme.ssl.com/sslcom-dv-ecc"
	if _, err := db.ExecContext(ctx, `UPDATE ca_accounts SET directory=json_set(directory,'$.url',?) WHERE id=?`, rsaDirectory, ids[0]); err != nil {
		t.Fatal(err)
	}
	primary := store.CAIdentity{
		ID: ids[0], Alias: "sslcom", Directory: rsaDirectory,
		Account: acme.Account{URL: rsaDirectory + "/account/1"},
	}

	if _, err := primary.ForOrder(ctx, db, "EC256"); !errors.Is(err, store.ErrMissingCARegistration) {
		t.Fatalf("ECC with no registration: %v", err)
	}

	eccAccountURL := eccDirectory + "/account/2"
	if _, err := db.ExecContext(ctx, `INSERT INTO ca_account_registrations(ca_account_id,directory_url,account_url,private_key_pem)
 VALUES(?,?,?,?)`, primary.ID, eccDirectory, eccAccountURL, ""); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ keyType, directory, accountURL string }{
		{"RSA2048", rsaDirectory, primary.Account.URL},
		{"EC256", eccDirectory, eccAccountURL},
	} {
		got, err := primary.ForOrder(ctx, db, tc.keyType)
		if err != nil {
			t.Fatal(err)
		}
		if got.Directory != tc.directory || got.Account.URL != tc.accountURL || got.ID != primary.ID {
			t.Errorf("%s: directory and account = %q, %q, id %d", tc.keyType, got.Directory, got.Account.URL, got.ID)
		}
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sslcom_registrations
 WHERE ca_account_id=? AND ((name='sslcom_rsa' AND directory_url=?) OR (name='sslcom_ecc' AND directory_url=?))`,
		primary.ID, rsaDirectory, eccDirectory).Scan(&count); err != nil || count != 2 {
		t.Fatalf("named SSL.com registrations = %d, err = %v", count, err)
	}
}
