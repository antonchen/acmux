package store

import (
	"context"
	"database/sql"
	"errors"

	"acmux/internal/server/acme"
)

// ErrMissingCARegistration means the account has no identity for the selected directory.
var ErrMissingCARegistration = errors.New("missing registration for selected CA directory")

// CAIdentity contains the primary registration and the account it belongs to.
type CAIdentity struct {
	ID        int64
	Alias     string
	Directory string
	Account   acme.Account
}

// ForOrder chooses the matching account identity and directory for a certificate key.
func (a CAIdentity) ForOrder(ctx context.Context, db *sql.DB, keyType string) (CAIdentity, error) {
	eccDirectory := acme.SSLComECCDirectory(a.Alias, a.Directory)
	if eccDirectory == "" || (keyType != "EC256" && keyType != "EC384") {
		return a, nil
	}

	err := db.QueryRowContext(ctx, `SELECT account_url,private_key_pem FROM ca_account_registrations
 WHERE ca_account_id=? AND directory_url=?`, a.ID, eccDirectory).Scan(&a.Account.URL, &a.Account.PrivateKey)
	if errors.Is(err, sql.ErrNoRows) {
		return CAIdentity{}, ErrMissingCARegistration
	}
	if err != nil {
		return CAIdentity{}, err
	}
	a.Directory = eccDirectory
	return a, nil
}
