package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"acmux/internal/server/config"
	"acmux/internal/server/workflow"
)

type attention string

const (
	expiring     attention = "expiring"
	issueFailed  attention = "issue_failed"
	publishError attention = "publish_error"
)

type certFilter struct {
	name        string
	enabled     *bool
	ca          string
	status      string
	expiresFrom *int64
	expiresTo   *int64
	attention   attention
}

func parseCertFilter(q url.Values) (certFilter, bool) {
	f := certFilter{name: q.Get("name")}
	if q.Has("enabled") {
		enabled, err := strconv.ParseBool(q.Get("enabled"))
		if err != nil {
			return certFilter{}, false
		}
		f.enabled = &enabled
	}
	if q.Has("ca") {
		f.ca = q.Get("ca")
		if !config.ValidName(f.ca) {
			return certFilter{}, false
		}
	}
	if q.Has("status") {
		f.status = q.Get("status")
		if !validJobStatus(f.status) {
			return certFilter{}, false
		}
	}
	if q.Has("expires_from") {
		from, err := strconv.ParseInt(q.Get("expires_from"), 10, 64)
		if err != nil {
			return certFilter{}, false
		}
		f.expiresFrom = &from
	}
	if q.Has("expires_to") {
		to, err := strconv.ParseInt(q.Get("expires_to"), 10, 64)
		if err != nil || f.expiresFrom != nil && to < *f.expiresFrom {
			return certFilter{}, false
		}
		f.expiresTo = &to
	}
	if q.Has("attention") {
		f.attention = attention(q.Get("attention"))
		switch f.attention {
		case expiring, issueFailed, publishError:
		default:
			return certFilter{}, false
		}
	}
	return f, true
}

func (f certFilter) filtersIssuers() bool {
	return f.ca != "" || f.status != "" || f.expiresFrom != nil || f.expiresTo != nil || f.attention != ""
}

type issuerFacts struct {
	id           sql.NullInt64
	ca           string
	status       string
	before       sql.NullInt64
	after        sql.NullInt64
	publishError bool
}

func (i issuerFacts) needsAttention(kind attention, cfg *config.Config, now time.Time) bool {
	switch kind {
	case issueFailed:
		return i.status == "failed"
	case publishError:
		return i.publishError
	case expiring:
		at := now.Unix()
		if !i.after.Valid || at < i.before.Int64 || at >= i.after.Int64 {
			return false
		}
		start, _ := workflow.RenewalWindow(cfg, i.before.Int64, i.after.Int64)
		return !now.Before(start)
	}
	return false
}

func (f certFilter) matches(i issuerFacts, cfg *config.Config, now time.Time) bool {
	return (f.ca == "" || f.ca == i.ca) &&
		(f.status == "" || f.status == i.status) &&
		(f.expiresFrom == nil || i.after.Valid && i.after.Int64 >= *f.expiresFrom) &&
		(f.expiresTo == nil || i.after.Valid && i.after.Int64 < *f.expiresTo) &&
		(f.attention == "" || i.needsAttention(f.attention, cfg, now))
}

type certFacts struct {
	id      int64
	issuers []issuerFacts
}

func readCertFacts(ctx context.Context, tx *sql.Tx, f certFilter, includePublishErrors bool) ([]certFacts, error) {
	publishFailed, publishJoin := "0", ""
	if includePublishErrors {
		publishFailed = `EXISTS(SELECT 1 FROM ` + publishTargets + ` WHERE ` + publishStatus + `='failed')`
		publishJoin = ` LEFT JOIN jobs p ON p.issuer_id=i.id AND p.kind='publish'`
	}
	query := `SELECT c.id,i.id,coalesce(json_extract(a.directory,'$.alias'),''),
 coalesce(j.status,''),i.not_before,i.not_after,` + publishFailed + `
 FROM certs c LEFT JOIN issuers i ON i.cert_id=c.id
 LEFT JOIN ca_accounts a ON a.id=i.ca_account_id
 LEFT JOIN jobs j ON j.issuer_id=i.id AND j.kind='issue'` + publishJoin + `
 WHERE instr(c.name,?)>0`
	args := []any{f.name}
	if f.enabled != nil {
		query += " AND c.enabled=?"
		args = append(args, *f.enabled)
	}
	rows, err := tx.QueryContext(ctx, query+" ORDER BY c.id,i.id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var certs []certFacts
	for rows.Next() {
		var id int64
		var i issuerFacts
		if err := rows.Scan(&id, &i.id, &i.ca, &i.status, &i.before, &i.after, &i.publishError); err != nil {
			return nil, err
		}
		if len(certs) == 0 || certs[len(certs)-1].id != id {
			certs = append(certs, certFacts{id: id})
		}
		if i.id.Valid {
			cert := &certs[len(certs)-1]
			cert.issuers = append(cert.issuers, i)
		}
	}
	return certs, rows.Err()
}

type certMatch struct {
	ID               int64   `json:"id"`
	MatchedIssuerIDs []int64 `json:"matched_issuer_ids,omitempty"`
	expires          sql.NullInt64
}

func (s *Server) certList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, validPage := parsePagination(q)
	filter, validFilter := parseCertFilter(q)
	if !validPage || !validFilter {
		invalid(w)
		return
	}
	ctx := r.Context()
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		failure(w, err)
		return
	}
	defer tx.Rollback()
	certs, err := readCertFacts(ctx, tx, filter, filter.attention == publishError)
	if err != nil {
		failure(w, err)
		return
	}
	now := time.Now()
	filterIssuers := filter.filtersIssuers()
	matches := make([]certMatch, 0, len(certs))
	for _, cert := range certs {
		match := certMatch{ID: cert.id}
		for _, i := range cert.issuers {
			if filterIssuers {
				if !filter.matches(i, s.Config, now) {
					continue
				}
				match.MatchedIssuerIDs = append(match.MatchedIssuerIDs, i.id.Int64)
			}
			if i.after.Valid && (!match.expires.Valid || i.after.Int64 < match.expires.Int64) {
				match.expires = i.after
			}
		}
		if !filterIssuers || len(match.MatchedIssuerIDs) > 0 {
			matches = append(matches, match)
		}
	}
	slices.SortFunc(matches, func(a, b certMatch) int {
		switch {
		case a.expires.Valid && !b.expires.Valid:
			return -1
		case !a.expires.Valid && b.expires.Valid:
			return 1
		case a.expires.Int64 != b.expires.Int64:
			return cmp.Compare(a.expires.Int64, b.expires.Int64)
		default:
			return cmp.Compare(a.ID, b.ID)
		}
	})

	result := page.result(len(matches))
	if offset := page.offset(result.Total); offset < result.Total {
		selected, err := json.Marshal(matches[offset : offset+min(page.size, result.Total-offset)])
		if err != nil {
			failure(w, err)
			return
		}
		// Use the page order while reading full certificate details from the same snapshot.
		if err := result.readItems(ctx, tx, `SELECT json_patch(`+certJSON+`,selected.value)
 FROM json_each(?) selected JOIN certs c ON c.id=selected.value->>'id' ORDER BY selected.key`, string(selected)); err != nil {
			failure(w, err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		failure(w, err)
		return
	}
	respond(w, http.StatusOK, result)
}

func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		failure(w, err)
		return
	}
	defer tx.Rollback()
	certs, err := readCertFacts(ctx, tx, certFilter{}, true)
	if err != nil {
		failure(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		failure(w, err)
		return
	}
	now := time.Now()
	counts := map[attention]int{"total": len(certs), expiring: 0, issueFailed: 0, publishError: 0}
	for _, cert := range certs {
		for _, category := range []attention{expiring, issueFailed, publishError} {
			if slices.ContainsFunc(cert.issuers, func(i issuerFacts) bool {
				return i.needsAttention(category, s.Config, now)
			}) {
				counts[category]++
			}
		}
	}
	respond(w, http.StatusOK, counts)
}
