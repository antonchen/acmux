package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"acmux/internal/server/store"
	"acmux/internal/server/workflow"
)

type batchPublishRequest struct {
	All       json.RawMessage `json:"all"`
	StorageID json.RawMessage `json:"storage_id"`
	Items     json.RawMessage `json:"items"`
}

// An omitted storage selects all linked targets. Explicit null must not expand the scope.
func publishStorage(raw json.RawMessage) (*int64, bool) {
	if raw == nil {
		return nil, true
	}
	var id *int64
	if err := json.Unmarshal(raw, &id); err != nil || id == nil || *id < 0 {
		return nil, false
	}
	return id, true
}

func (r batchPublishRequest) targets() ([]actionResult, *int64, bool) {
	if r.All != nil {
		storage, ok := publishStorage(r.StorageID)
		return nil, storage, ok && string(r.All) == "true" && r.Items == nil
	}
	if r.StorageID != nil || r.Items == nil {
		return nil, nil, false
	}
	var rows []struct {
		ID        int64           `json:"issuer_id"`
		StorageID json.RawMessage `json:"storage_id"`
	}
	decoder := json.NewDecoder(bytes.NewReader(r.Items))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&rows); err != nil || len(rows) == 0 {
		return nil, nil, false
	}
	type target struct{ issuer, storage int64 }
	seen := make(map[target]bool, len(rows))
	items := make([]actionResult, 0, len(rows))
	for _, row := range rows {
		storage, ok := publishStorage(row.StorageID)
		if !ok || row.ID <= 0 || (row.StorageID == nil) != (rows[0].StorageID == nil) {
			return nil, nil, false
		}
		key := target{issuer: row.ID}
		if storage != nil {
			key.storage = *storage
		}
		if !seen[key] {
			seen[key] = true
			items = append(items, actionResult{ID: row.ID, StorageID: storage})
		}
	}
	return items, nil, true
}

type actionResult struct {
	StorageID   *int64 `json:"storage_id,omitempty"`
	ID          int64  `json:"issuer_id"`
	Status      string `json:"status"`
	JobID       *int64 `json:"job_id,omitempty"`
	LocalStatus string `json:"local_status,omitempty"`
}

const (
	localWritten = "local_written"
	localFailed  = "local_failed"
)

// Each issuer has one publish job, even when several records were selected.
type publishGroup struct {
	id     int64
	local  *actionResult
	remote []*actionResult
	queued bool
}

func (g *publishGroup) queue(ctx context.Context, tx *sql.Tx) error {
	if len(g.remote) == 0 {
		return nil
	}
	var jobID int64
	var status, targets, results string
	var issued bool
	err := tx.QueryRowContext(ctx, `SELECT j.id,j.status,c.storage_ids,j.results,
 i.fullchain_pem IS NOT NULL AND i.private_key_pem IS NOT NULL
 FROM issuers i JOIN certs c ON c.id=i.cert_id JOIN jobs j ON j.issuer_id=i.id AND j.kind='publish'
 WHERE i.id=?`, g.id).Scan(&jobID, &status, &targets, &results, &issued)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if !issued {
		for _, item := range g.remote {
			item.Status = "no_certificate"
			if err != nil {
				item.Status = "not_found"
			}
		}
		return nil
	}
	var linked []int64
	if err := json.Unmarshal([]byte(targets), &linked); err != nil {
		return err
	}
	busy := status == "running" || status == "queued" || status == "retry_wait"
	var pending []int64
	for _, item := range g.remote {
		switch {
		case item.StorageID == nil && len(linked) == 0:
			g.local = item
			continue
		case item.StorageID != nil && !slices.Contains(linked, *item.StorageID):
			item.Status = "storage_not_configured"
			continue
		case busy:
			item.Status = "busy"
			item.JobID = &jobID
			continue
		case item.StorageID == nil:
			pending = linked
			g.local = item
		default:
			pending = append(pending, *item.StorageID)
		}
		item.Status = "queued"
		item.JobID = &jobID
	}
	if len(pending) == 0 {
		return nil
	}
	if err := store.QueuePublish(ctx, tx, jobID, pending, results); err != nil {
		return err
	}
	g.queued = true
	return nil
}

func (s *Server) localPublish(ctx context.Context, issuerID int64) string {
	err := s.Engine.WriteLocal(ctx, issuerID)
	switch {
	case err == nil:
		return localWritten
	case errors.Is(err, workflow.ErrLocalBusy):
		return "busy"
	case errors.Is(err, sql.ErrNoRows):
		var exists bool
		err = s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM issuers WHERE id=?)", issuerID).Scan(&exists)
		if err == nil {
			if exists {
				return "no_certificate"
			}
			return "not_found"
		}
	}
	slog.Error("write local certificate", "issuer_id", issuerID, "error", err)
	return localFailed
}

func respondLocalPublish(w http.ResponseWriter, status string) {
	switch status {
	case localWritten:
		w.WriteHeader(http.StatusNoContent)
	case "busy", "no_certificate":
		problem(w, http.StatusConflict, "conflict")
	case "not_found":
		problem(w, http.StatusNotFound, "not_found")
	default:
		problem(w, http.StatusInternalServerError, "internal_error")
	}
}

type issueTarget struct {
	ID   int64  `json:"issuer_id"`
	Name string `json:"name"`
	CA   string `json:"ca"`
}

func rollbackAction(tx *sql.Tx) {
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		slog.Error("rollback issuer action", "error", err)
	}
}

func (s *Server) issue(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Items []issueTarget `json:"items"`
	}
	if !decode(r, &in) || len(in.Items) == 0 {
		invalid(w)
		return
	}
	seen := make(map[int64]issueTarget, len(in.Items))
	targets := in.Items[:0]
	for _, target := range in.Items {
		previous, duplicate := seen[target.ID]
		if target.ID <= 0 || strings.TrimSpace(target.Name) == "" || strings.TrimSpace(target.CA) == "" || (duplicate && previous != target) {
			invalid(w)
			return
		}
		if !duplicate {
			seen[target.ID] = target
			targets = append(targets, target)
		}
	}
	ctx := r.Context()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		failure(w, err)
		return
	}
	defer rollbackAction(tx)
	items := make([]actionResult, 0, len(targets))
	wake := false
	for _, target := range targets {
		id, running, err := store.QueueIssue(ctx, tx, target.ID, target.Name, target.CA)
		item := actionResult{ID: target.ID}
		switch {
		case errors.Is(err, sql.ErrNoRows):
			item.Status = "not_found"
		case err != nil:
			failure(w, err)
			return
		case running:
			item.Status = "running"
			item.JobID = &id
		default:
			item.Status = "queued"
			item.JobID = &id
			wake = true
		}
		items = append(items, item)
	}
	if err := tx.Commit(); err != nil {
		failure(w, err)
		return
	}
	if wake {
		s.Engine.Wake()
	}
	respond(w, http.StatusAccepted, map[string]any{"items": items})
}

func (s *Server) publish(w http.ResponseWriter, r *http.Request) {
	issuerID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in *struct {
		StorageID json.RawMessage `json:"storage_id"`
	}
	if err != nil || issuerID <= 0 || !decode(r, &in) || in == nil {
		invalid(w)
		return
	}
	storage, ok := publishStorage(in.StorageID)
	if !ok {
		invalid(w)
		return
	}
	items, err := s.publishIssuers(r.Context(), []actionResult{{ID: issuerID, StorageID: storage}}, nil)
	if err != nil {
		failure(w, err)
		return
	}
	item := items[0]
	switch {
	case item.JobID != nil:
		respond(w, http.StatusAccepted, struct {
			JobID       int64  `json:"job_id"`
			LocalStatus string `json:"local_status,omitempty"`
		}{*item.JobID, item.LocalStatus})
	case item.Status == "storage_not_configured":
		invalid(w)
	default:
		respondLocalPublish(w, item.Status)
	}
}

func (s *Server) queuedLocalStatus(ctx context.Context, issuerID int64) string {
	if err := s.Engine.ExportLocal(ctx, issuerID); err != nil {
		slog.Error("write local certificate", "issuer_id", issuerID, "error", err)
		return localFailed
	}
	return localWritten
}

func (s *Server) batch(w http.ResponseWriter, r *http.Request) {
	var in batchPublishRequest
	if !decode(r, &in) {
		invalid(w)
		return
	}
	targets, storage, ok := in.targets()
	if !ok {
		invalid(w)
		return
	}
	items, err := s.publishIssuers(r.Context(), targets, storage)
	if err != nil {
		failure(w, err)
		return
	}
	for i := range items {
		if items[i].Status == "busy" {
			items[i].JobID = nil
		}
	}
	respond(w, http.StatusAccepted, map[string]any{"items": items})
}

func (s *Server) publishIssuers(ctx context.Context, items []actionResult, allStorage *int64) ([]actionResult, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer rollbackAction(tx)
	if items == nil {
		items, err = allPublishTargets(ctx, tx, allStorage)
		if err != nil {
			return nil, err
		}
	}
	byID := make(map[int64]*publishGroup)
	var groups []*publishGroup
	for i := range items {
		item := &items[i]
		g := byID[item.ID]
		if g == nil {
			g = &publishGroup{id: item.ID}
			byID[item.ID] = g
			groups = append(groups, g)
		}
		if item.StorageID != nil && *item.StorageID == 0 {
			g.local = item
		} else {
			g.remote = append(g.remote, item)
		}
	}
	for _, g := range groups {
		if err := g.queue(ctx, tx); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	// File writes must not precede the commit of any remote work in this batch.
	wake := false
	for _, g := range groups {
		wake = wake || g.queued
		if g.local == nil {
			continue
		}
		if !g.queued {
			g.local.Status = s.localPublish(ctx, g.id)
			continue
		}
		status := s.queuedLocalStatus(ctx, g.id)
		if g.local.StorageID == nil {
			g.local.LocalStatus = status
		} else {
			g.local.Status = status
		}
	}
	if wake {
		s.Engine.Wake()
	}
	return items, nil
}

func allPublishTargets(ctx context.Context, tx *sql.Tx, storageID *int64) ([]actionResult, error) {
	query := "SELECT i.id FROM issuers i"
	if storageID != nil && *storageID == 0 {
		query += " WHERE " + localPublishReady
	}
	rows, err := tx.QueryContext(ctx, query+" ORDER BY i.id")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Error("close publish target rows", "error", err)
		}
	}()
	items := make([]actionResult, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		items = append(items, actionResult{ID: id, StorageID: storageID})
	}
	return items, rows.Err()
}
