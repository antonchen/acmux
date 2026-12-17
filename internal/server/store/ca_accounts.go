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

// OrderDirectory selects the directory used for both scheduling and signing.
func OrderDirectory(alias, primary, keyType string) string {
	if keyType == "EC256" || keyType == "EC384" {
		if ecc := acme.SSLComECCDirectory(alias, primary); ecc != "" {
			return ecc
		}
	}
	return primary
}

// ForOrder chooses the matching account identity and directory for a certificate key.
func (a CAIdentity) ForOrder(ctx context.Context, db *sql.DB, keyType string) (CAIdentity, error) {
	directory := OrderDirectory(a.Alias, a.Directory, keyType)
	if directory == a.Directory {
		return a, nil
	}

	err := db.QueryRowContext(ctx, `SELECT account_url,private_key_pem FROM ca_account_registrations
 WHERE ca_account_id=? AND directory_url=?`, a.ID, directory).Scan(&a.Account.URL, &a.Account.PrivateKey)
	if errors.Is(err, sql.ErrNoRows) {
		return CAIdentity{}, ErrMissingCARegistration
	}
	if err != nil {
		return CAIdentity{}, err
	}
	a.Directory = directory
	return a, nil
}
