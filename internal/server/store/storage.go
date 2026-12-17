package store

import (
	"context"
	"database/sql"

	"acmux/internal/server/artifact"
)

// StorageConnection reads the current credentials for an edit, probe or upload.
func StorageConnection(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id int64) (artifact.Connection, string, error) {
	var c artifact.Connection
	var secret string
	err := db.QueryRowContext(ctx, `SELECT type,endpoint,region,force_path_style,bucket,prefix,access_key_id,secret_access_key
 FROM storages WHERE id=?`, id).Scan(&c.Type, &c.Endpoint, &c.Region, &c.ForcePathStyle,
		&c.Bucket, &c.Prefix, &c.AccessKeyID, &secret)
	return c, secret, err
}
