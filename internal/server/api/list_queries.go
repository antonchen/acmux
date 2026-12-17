package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type pagination struct {
	number int
	size   int
}

func parsePagination(q url.Values) (pagination, bool) {
	p := pagination{number: 1, size: 20}
	var err error
	if q.Has("page") {
		p.number, err = strconv.Atoi(q.Get("page"))
		if err != nil || p.number < 1 {
			return pagination{}, false
		}
	}
	if q.Has("page_size") {
		p.size, err = strconv.Atoi(q.Get("page_size"))
		if err != nil || p.size < 1 || p.size > 100 {
			return pagination{}, false
		}
	}
	return p, true
}

func (p pagination) offset(total int) int {
	if total == 0 || p.number-1 > (total-1)/p.size {
		return total
	}
	return (p.number - 1) * p.size
}

type listPage struct {
	Items    []json.RawMessage `json:"items"`
	Total    int               `json:"total"`
	Page     int               `json:"page"`
	PageSize int               `json:"page_size"`
}

func (p pagination) result(total int) listPage {
	return listPage{Items: []json.RawMessage{}, Total: total, Page: p.number, PageSize: p.size}
}

func (p *listPage) readItems(ctx context.Context, tx *sql.Tx, query string, args ...any) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item []byte
		if err := rows.Scan(&item); err != nil {
			return err
		}
		p.Items = append(p.Items, item)
	}
	return rows.Err()
}

func (s *Server) list(w http.ResponseWriter, r *http.Request, projection, from, order string, args ...any) {
	page, ok := parsePagination(r.URL.Query())
	if !ok {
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
	var total int
	if err := tx.QueryRowContext(ctx, "SELECT count(*)"+from, args...).Scan(&total); err != nil {
		failure(w, err)
		return
	}
	result := page.result(total)
	if offset := page.offset(total); offset < total {
		args = append(args, page.size, offset)
		if err := result.readItems(ctx, tx, "SELECT "+projection+from+order+" LIMIT ? OFFSET ?", args...); err != nil {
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

func (s *Server) caList(w http.ResponseWriter, r *http.Request) {
	s.list(w, r, `json_set(`+caJSON+`,'$.cert_count',
 (SELECT count(DISTINCT i.cert_id) FROM issuers i WHERE i.ca_account_id=ca_accounts.id))`,
		" FROM ca_accounts", " ORDER BY id")
}

func (s *Server) dnsList(w http.ResponseWriter, r *http.Request) {
	s.list(w, r, `json_set(`+dnsJSON+`,'$.cert_count',
 (SELECT count(*) FROM certs c WHERE c.dns_account_id=dns_accounts.id))`,
		" FROM dns_accounts", " ORDER BY id")
}

const publishTargets = `json_each(c.storage_ids) target JOIN storages s ON s.id=target.value
 LEFT JOIN json_each(p.results) r ON r.key=CAST(s.id AS TEXT)`

const localPublishReady = `i.fullchain_pem IS NOT NULL AND i.private_key_pem IS NOT NULL`

const publishIssuers = ` FROM certs c JOIN issuers i ON i.cert_id=c.id JOIN ca_accounts a ON a.id=i.ca_account_id`

const publishListRows = ` FROM (
 SELECT c.id AS cert_id,i.id AS issuer_id,0 AS storage_id,'local' AS storage_name,'' AS status,
 json_object('name',c.name,'ca',json_extract(a.directory,'$.alias'),'cert_id',c.id,'issuer_id',i.id,
 'storage_id',0,'storage_name','local','status','','not_before',i.not_before,'not_after',i.not_after) AS item` +
	publishIssuers + ` WHERE ` + localPublishReady + `
 UNION ALL
 SELECT c.id,i.id,s.id,s.name,` + publishStatus + `,json_set(` + publishJSON + `,'$.name',c.name)` +
	publishIssuers + ` JOIN jobs p ON p.issuer_id=i.id AND p.kind='publish' JOIN ` + publishTargets + `
 ) WHERE TRUE`

func (s *Server) publishList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	from := publishListRows
	var args []any
	if q.Has("storage_id") {
		id, err := strconv.ParseInt(q.Get("storage_id"), 10, 64)
		if err != nil || id < 0 {
			invalid(w)
			return
		}
		from += " AND storage_id=?"
		args = append(args, id)
	}
	if q.Has("status") {
		status := q.Get("status")
		switch status {
		case "idle", "pending", "succeeded", "failed":
		default:
			invalid(w)
			return
		}
		from += " AND status=?"
		args = append(args, status)
	}
	s.list(w, r, "item", from, " ORDER BY cert_id,issuer_id,storage_id<>0,storage_name,storage_id", args...)
}

func validJobStatus(status string) bool {
	switch status {
	case "idle", "queued", "running", "retry_wait", "succeeded", "failed":
		return true
	}
	return false
}

func (s *Server) jobList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	from := jobsFrom + " WHERE TRUE"
	var args []any
	if q.Has("kind") {
		kind := q.Get("kind")
		if kind != "issue" && kind != "publish" {
			invalid(w)
			return
		}
		from += " AND j.kind=?"
		args = append(args, kind)
	}
	if q.Has("issuer_id") {
		id, err := strconv.ParseInt(q.Get("issuer_id"), 10, 64)
		if err != nil || id <= 0 {
			invalid(w)
			return
		}
		from += " AND j.issuer_id=?"
		args = append(args, id)
	}
	if statuses := q["status"]; len(statuses) > 0 {
		seen := make(map[string]bool)
		for _, status := range statuses {
			if !validJobStatus(status) {
				invalid(w)
				return
			}
			if !seen[status] {
				args = append(args, status)
				seen[status] = true
			}
		}
		from += " AND j.status IN (?" + strings.Repeat(",?", len(seen)-1) + ")"
	}
	s.list(w, r, jobDetailJSON, from, " ORDER BY j.id", args...)
}
