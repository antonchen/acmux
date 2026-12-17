// Package store owns SQLite persistence for domain certificates and tasks.
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// CheckDirectories prevents an existing account alias from changing CA.
func CheckDirectories(ctx context.Context, db *sql.DB, directories map[string]string) error {
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT json_extract(directory,'$.alias'),json_extract(directory,'$.url') FROM ca_accounts`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var alias, raw string
		if err := rows.Scan(&alias, &raw); err != nil {
			return err
		}
		if directories[alias] != raw {
			return errors.New("registered CA directory removed or changed")
		}
	}
	return rows.Err()
}

//go:embed schema.sql
var schema string

// Open initializes the database and configures every pooled connection.
func Open(ctx context.Context, path string) (*sql.DB, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	err = f.Chmod(0600)
	closeErr := f.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize schema: %w", err)
	}
	return db, nil
}
