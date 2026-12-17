package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"modernc.org/sqlite"
)

// ErrReference indicates an unknown account or storage reference.
var ErrReference = errors.New("invalid resource reference")

// ErrConflict indicates a duplicate name or an active or referenced resource.
var ErrConflict = errors.New("resource conflict")

// Certificate contains the shared, editable fields of a domain certificate.
type Certificate struct {
	Name         string   `json:"name"`
	Domains      []string `json:"domains"`
	DNSAccountID int64    `json:"dns_account_id"`
	CAAccountIDs []int64  `json:"ca_account_ids"`
	KeyType      string   `json:"key_type"`
	Enabled      bool     `json:"enabled"`
	StorageIDs   []int64  `json:"storage_ids"`
}

// TaskIDs associates task IDs created by one configuration update with an issuer.
type TaskIDs struct {
	IssuerID int64   `json:"issuer_id"`
	IDs      []int64 `json:"task_ids"`
}

// Created identifies a configuration and the tasks scheduled for its issuers.
type Created struct {
	ID      int64     `json:"id"`
	TaskIDs []TaskIDs `json:"-"`
}

// WriteError maps SQLite constraints to public resource errors.
func WriteError(err error) error {
	var e *sqlite.Error
	if errors.As(err, &e) {
		switch e.Code() {
		case 2067, 1811:
			return ErrConflict
		case 787:
			return ErrReference
		}
	}
	return err
}

type caSelection struct {
	alias string
	id    int64
}

func (c Certificate) references(ctx context.Context, tx *sql.Tx, certID int64) ([]caSelection, error) {
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM dns_accounts WHERE id=?)", c.DNSAccountID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrReference
	}
	if len(c.CAAccountIDs) == 0 {
		return nil, ErrReference
	}
	aliases := make(map[string]bool, len(c.CAAccountIDs))
	accounts := make([]caSelection, 0, len(c.CAAccountIDs))
	for _, id := range c.CAAccountIDs {
		var alias string
		if err := tx.QueryRowContext(ctx, "SELECT json_extract(directory,'$.alias') FROM ca_accounts WHERE id=?", id).Scan(&alias); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrReference
			}
			return nil, err
		}
		if aliases[alias] {
			return nil, ErrReference
		}
		aliases[alias] = true
		accounts = append(accounts, caSelection{alias: alias, id: id})
	}
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM certs WHERE name=? AND id<>?)", c.Name, certID).Scan(&exists); err != nil {
		return nil, err
	}
	if exists {
		return nil, ErrConflict
	}
	for i, id := range c.StorageIDs {
		if id <= 0 || (i > 0 && c.StorageIDs[i-1] == id) {
			return nil, ErrReference
		}
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM storages WHERE id=?)", id).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			return nil, ErrReference
		}
	}
	return accounts, nil
}

func (c Certificate) encodeLists() (string, string, error) {
	domains, err := json.Marshal(c.Domains)
	if err != nil {
		return "", "", err
	}
	storageIDs, err := json.Marshal(c.StorageIDs)
	return string(domains), string(storageIDs), err
}

func insertIssuer(ctx context.Context, tx *sql.Tx, certID, caAccountID int64, enabled bool) (TaskIDs, error) {
	var result TaskIDs
	err := tx.QueryRowContext(ctx, "INSERT INTO issuers(cert_id,ca_account_id) VALUES(?,?) RETURNING id", certID, caAccountID).Scan(&result.IssuerID)
	if err != nil {
		return result, err
	}
	for _, kind := range []string{"issue", "publish"} {
		var id int64
		if err := tx.QueryRowContext(ctx, "INSERT INTO jobs(issuer_id,kind) VALUES(?,?) RETURNING id", result.IssuerID, kind).Scan(&id); err != nil {
			return result, err
		}
		if kind == "issue" && enabled {
			if _, err := tx.ExecContext(ctx, "UPDATE jobs SET status='queued',phase='ordering',next_run_at=? WHERE id=?", time.Now().Unix(), id); err != nil {
				return result, err
			}
			result.IDs = append(result.IDs, id)
		}
	}
	return result, nil
}

// CreateCertificate commits a shared configuration, its issuers, and their permanent jobs together.
func CreateCertificate(ctx context.Context, db *sql.DB, c Certificate) (Created, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Created{}, err
	}
	defer tx.Rollback()
	plan, err := planCertificate(ctx, tx, 0, c, 0, nil, time.Now())
	if err != nil {
		return Created{}, err
	}
	c = plan.cert
	domains, storageIDs, err := c.encodeLists()
	if err != nil {
		return Created{}, err
	}
	var result Created
	err = tx.QueryRowContext(ctx, `INSERT INTO certs(name,domains,dns_account_id,storage_ids,key_type,enabled)
 VALUES(?,?,?,?,?,?) RETURNING id`, c.Name, domains, c.DNSAccountID, storageIDs, c.KeyType, c.Enabled).Scan(&result.ID)
	if err != nil {
		return Created{}, WriteError(err)
	}
	for _, change := range plan.changes {
		item, err := insertIssuer(ctx, tx, result.ID, change.accountID, change.preview.Issue == "queue")
		if err != nil {
			return Created{}, WriteError(err)
		}
		result.TaskIDs = append(result.TaskIDs, item)
	}
	return result, tx.Commit()
}

// Delete removes an unused resource while preserving referenced credentials and active jobs.
func Delete(ctx context.Context, db *sql.DB, resource string, id int64) error {
	var query, table string
	switch resource {
	case "ca-accounts":
		query, table = "DELETE FROM ca_accounts WHERE id=?", "ca_accounts"
	case "dns-accounts":
		query, table = "DELETE FROM dns_accounts WHERE id=?", "dns_accounts"
	case "certs":
		query, table = `DELETE FROM certs WHERE id=? AND NOT EXISTS(
 SELECT 1 FROM jobs j JOIN issuers i ON i.id=j.issuer_id WHERE i.cert_id=certs.id AND j.status='running')`, "certs"
	default:
		return sql.ErrNoRows
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, query, id)
	if err != nil {
		mapped := WriteError(err)
		if errors.Is(mapped, ErrReference) {
			return ErrConflict
		}
		return mapped
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		var exists int
		if err := tx.QueryRowContext(ctx, "SELECT 1 FROM "+table+" WHERE id=?", id).Scan(&exists); err != nil {
			return err
		}
		return ErrConflict
	}
	return tx.Commit()
}
