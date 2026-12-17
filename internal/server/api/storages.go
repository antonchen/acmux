package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"acmux/internal/server/artifact"
	"acmux/internal/server/config"
	"acmux/internal/server/store"
)

const storageCertCount = `(SELECT count(*) FROM certs c
 WHERE EXISTS (SELECT 1 FROM json_each(c.storage_ids) WHERE value=storages.id))`

const localStorageQuery = `SELECT json_object('id',0,'name','local','type','local',
 'required',json('true'),'read_only',json('true'),'path',?,'cert_count',count(*)) FROM certs`

const storageQuery = `SELECT id,name,type,endpoint,region,bucket,prefix,access_key_id,force_path_style,` + storageCertCount + ` FROM storages`

type storageView struct {
	artifact.Connection
	ID        int64              `json:"id"`
	Name      string             `json:"name"`
	CertCount int                `json:"cert_count"`
	Required  bool               `json:"required"`
	ReadOnly  bool               `json:"read_only"`
	Effective artifact.Effective `json:"effective"`
}

func readStorage(row interface{ Scan(...any) error }) (storageView, error) {
	var v storageView
	err := row.Scan(&v.ID, &v.Name, &v.Type, &v.Endpoint, &v.Region, &v.Bucket, &v.Prefix, &v.AccessKeyID, &v.ForcePathStyle, &v.CertCount)
	if err != nil {
		return v, err
	}
	var ok bool
	v.Effective, ok = v.Resolve()
	if !ok {
		return v, errors.New("invalid storage configuration")
	}
	return v, nil
}

type storageDraft struct {
	artifact.Connection
	Name            string          `json:"name"`
	SecretAccessKey json.RawMessage `json:"secret_access_key"`
}

func (s *Server) storageRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/storages", s.listStorages)
	mux.HandleFunc("GET /v1/storages/0", func(w http.ResponseWriter, r *http.Request) {
		s.one(w, r, localStorageQuery, s.Config.LocalStorage)
	})
	mux.HandleFunc("POST /v1/storages", s.createStorage)
	mux.HandleFunc("POST /v1/storages/test", func(w http.ResponseWriter, r *http.Request) {
		s.testStorage(w, r, 0)
	})
	for pattern, handle := range map[string]func(http.ResponseWriter, *http.Request, int64){
		"GET /v1/storages/{id}":       s.storageDetail,
		"PUT /v1/storages/{id}":       s.updateStorage,
		"DELETE /v1/storages/{id}":    s.deleteStorage,
		"POST /v1/storages/{id}/test": s.testStorage,
	} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
			if err != nil || id <= 0 {
				invalid(w)
				return
			}
			handle(w, r, id)
		})
	}
}

func (s *Server) listStorages(w http.ResponseWriter, r *http.Request) {
	var local []byte
	if err := s.DB.QueryRowContext(r.Context(), localStorageQuery, s.Config.LocalStorage).Scan(&local); err != nil {
		failure(w, err)
		return
	}
	rows, err := s.DB.QueryContext(r.Context(), storageQuery+" ORDER BY name")
	if err != nil {
		failure(w, err)
		return
	}
	defer rows.Close()
	items := []any{json.RawMessage(local)}
	for rows.Next() {
		item, err := readStorage(rows)
		if err != nil {
			failure(w, err)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		failure(w, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{
		"items":         items,
		"providers":     artifact.Providers(),
		"archive_ready": s.Config.RequireArchive() == nil,
		"encryption":    s.Config.Archive.Encryption,
	})
}

func (s *Server) storageDetail(w http.ResponseWriter, r *http.Request, id int64) {
	view, err := readStorage(s.DB.QueryRowContext(r.Context(), storageQuery+" WHERE id=?", id))
	if err != nil {
		failure(w, err)
		return
	}
	respond(w, http.StatusOK, view)
}

func (draft *storageDraft) connection(previous artifact.Connection, secret string) (artifact.Storage, bool) {
	draft.Name = strings.TrimSpace(draft.Name)
	if draft.Endpoint != "" && !config.ValidHTTPSURL(draft.Endpoint) {
		return artifact.Storage{}, false
	}
	effective, ok := draft.Resolve()
	if !ok {
		return artifact.Storage{}, false
	}
	if draft.SecretAccessKey != nil {
		var submitted *string
		if err := json.Unmarshal(draft.SecretAccessKey, &submitted); err != nil || submitted == nil {
			return artifact.Storage{}, false
		}
		secret = *submitted
	} else {
		old, valid := previous.Resolve()
		if !valid || previous.Type != draft.Type || previous.AccessKeyID != draft.AccessKeyID || old.Endpoint != effective.Endpoint || (effective.Endpoint == "" && old.Region != effective.Region) {
			return artifact.Storage{}, false
		}
	}
	if strings.TrimSpace(secret) == "" {
		return artifact.Storage{}, false
	}
	return draft.Target(effective, secret), true
}

func (s *Server) createStorage(w http.ResponseWriter, r *http.Request) {
	var draft *storageDraft
	if !decode(r, &draft) || draft == nil {
		invalid(w)
		return
	}
	target, ok := draft.connection(artifact.Connection{}, "")
	if !ok || draft.Name == "" {
		invalid(w)
		return
	}
	if err := s.Config.RequireArchive(); err != nil {
		problem(w, http.StatusConflict, "archive_not_ready")
		return
	}
	var id int64
	ctx := r.Context()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		failure(w, err)
		return
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `INSERT INTO storages
 (name,type,endpoint,region,bucket,prefix,access_key_id,secret_access_key,force_path_style)
 VALUES(?,?,?,?,?,?,?,?,?) RETURNING id`, draft.Name, draft.Type, draft.Endpoint, draft.Region, target.Bucket,
		target.Prefix, target.AccessKeyID, target.SecretAccessKey, draft.ForcePathStyle).Scan(&id)
	if err != nil {
		failure(w, store.WriteError(err))
		return
	}
	storageWriteResponse(w, r, tx, id, http.StatusCreated)
}

func (s *Server) updateStorage(w http.ResponseWriter, r *http.Request, id int64) {
	var draft *storageDraft
	if !decode(r, &draft) || draft == nil {
		invalid(w)
		return
	}
	ctx := r.Context()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		failure(w, err)
		return
	}
	defer tx.Rollback()
	previous, secret, err := store.StorageConnection(ctx, tx, id)
	if err != nil {
		failure(w, err)
		return
	}
	target, ok := draft.connection(previous, secret)
	if !ok || draft.Name == "" {
		invalid(w)
		return
	}
	a, b := draft.ForcePathStyle, previous.ForcePathStyle
	styleChanged := (a == nil) != (b == nil) || a != nil && b != nil && *a != *b
	if draft.Type != previous.Type || draft.Endpoint != previous.Endpoint || draft.Region != previous.Region ||
		draft.Bucket != previous.Bucket || draft.Prefix != previous.Prefix || styleChanged {
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT "+storageCertCount+" FROM storages WHERE id=?", id).Scan(&count); err != nil {
			failure(w, err)
			return
		}
		if count > 0 {
			problem(w, http.StatusConflict, "storage_in_use")
			return
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE storages
 SET name=?,type=?,endpoint=?,region=?,bucket=?,prefix=?,access_key_id=?,secret_access_key=?,force_path_style=?
 WHERE id=?`, draft.Name, draft.Type, draft.Endpoint, draft.Region, target.Bucket, target.Prefix,
		target.AccessKeyID, target.SecretAccessKey, draft.ForcePathStyle, id)
	if err != nil {
		failure(w, store.WriteError(err))
		return
	}
	storageWriteResponse(w, r, tx, id, http.StatusOK)
}

func storageWriteResponse(w http.ResponseWriter, r *http.Request, tx *sql.Tx, id int64, status int) {
	data, err := readStorage(tx.QueryRowContext(r.Context(), storageQuery+" WHERE id=?", id))
	if err != nil {
		failure(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		failure(w, store.WriteError(err))
		return
	}
	respond(w, status, data)
}

func (s *Server) deleteStorage(w http.ResponseWriter, r *http.Request, id int64) {
	ctx := r.Context()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		failure(w, err)
		return
	}
	defer tx.Rollback()
	var inUse bool
	err = tx.QueryRowContext(ctx, `SELECT `+storageCertCount+` > 0 OR EXISTS (
 SELECT 1 FROM jobs j, json_each(j.work,'$.pending_s3')
 WHERE j.kind='publish' AND value=storages.id) FROM storages WHERE id=?`, id).Scan(&inUse)
	if err != nil {
		failure(w, err)
		return
	}
	if inUse {
		problem(w, http.StatusConflict, "storage_in_use")
		return
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM storages WHERE id=?", id); err != nil {
		failure(w, store.WriteError(err))
		return
	}
	if err := tx.Commit(); err != nil {
		failure(w, store.WriteError(err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) testStorage(w http.ResponseWriter, r *http.Request, id int64) {
	ctx := r.Context()
	var previous artifact.Connection
	var secret string
	if id != 0 {
		var err error
		previous, secret, err = store.StorageConnection(ctx, s.DB, id)
		if err != nil {
			failure(w, err)
			return
		}
	}
	var raw json.RawMessage
	if !decode(r, &raw) {
		invalid(w)
		return
	}
	var in storageDraft
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil {
		invalid(w)
		return
	}
	if id != 0 && raw[0] == '{' && len(bytes.TrimSpace(raw[1:len(raw)-1])) == 0 {
		in.Connection = previous
	}
	target, ok := in.connection(previous, secret)
	if !ok {
		invalid(w)
		return
	}
	key, err := artifact.TestWrite(ctx, target)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		problem(w, http.StatusGatewayTimeout, "storage_write_timeout")
	case err != nil:
		problem(w, http.StatusBadGateway, "storage_write_failed")
	default:
		respond(w, http.StatusOK, map[string]any{"ok": true, "object_key": key})
	}
}
