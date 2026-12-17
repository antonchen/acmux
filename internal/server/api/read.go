package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"

	"acmux/internal/server/acme"
	"acmux/internal/server/dns"
)

const jobJSON = `json_object('id',j.id,'issuer_id',j.issuer_id,'kind',j.kind,'status',j.status,
 'phase',j.phase,'attempts',j.attempts,'next_run_at',j.next_run_at,'last_error',json(j.last_error))`

const publishStatus = `coalesce(r.value->>'status','idle')`

const publishJSON = `json_object('cert_id',c.id,'issuer_id',i.id,'ca',json_extract(a.directory,'$.alias'),
 'storage_id',s.id,'storage_name',s.name,'status',` + publishStatus + `,'not_before',r.value->>'not_before',
 'not_after',r.value->>'not_after','encryption',r.value->>'encryption','last_error',json(r.value->'last_error'))`

const issuerJSON = `json_object('issuer_id',i.id,'ca_account_id',i.ca_account_id,'ca',json_extract(a.directory,'$.alias'),
 'not_before',i.not_before,'not_after',i.not_after,'renew_on',i.renew_on,
 'issue',json((SELECT ` + jobJSON + ` FROM jobs j WHERE j.issuer_id=i.id AND j.kind='issue')),
 'publish',json((SELECT ` + jobJSON + ` FROM jobs j WHERE j.issuer_id=i.id AND j.kind='publish')),
 'publish_results',json((SELECT json_group_array(` + publishJSON + ` ORDER BY s.name)
 FROM jobs p JOIN ` + publishTargets + ` WHERE p.issuer_id=i.id AND p.kind='publish')))`

const certJSON = `json_object('id',c.id,'name',c.name,'domains',json(c.domains),
 'dns_account_id',c.dns_account_id,'storage_ids',json(c.storage_ids),'key_type',c.key_type,
 'enabled',json(iif(c.enabled,'true','false')),
 'issuers',json(coalesce((SELECT json_group_array(` + issuerJSON + ` ORDER BY json_extract(a.directory,'$.alias'))
 FROM issuers i JOIN ca_accounts a ON a.id=i.ca_account_id WHERE i.cert_id=c.id), '[]')))`

const certQuery = "SELECT " + certJSON + " FROM certs c"

const jobDetailJSON = `json_set(` + jobJSON + `,'$.cert_id',c.id,'$.name',c.name,'$.ca',json_extract(a.directory,'$.alias'))`
const jobsFrom = ` FROM jobs j JOIN issuers i ON i.id=j.issuer_id JOIN certs c ON c.id=i.cert_id
 JOIN ca_accounts a ON a.id=i.ca_account_id`

const caJSON = `json_object('id',id,'name',name,'directory',json_extract(directory,'$.alias'),'email',email,'account_url',account_url)`
const dnsJSON = `json_object('id',id,'name',name,'provider',provider)`
const caQuery = "SELECT " + caJSON + " FROM ca_accounts"
const dnsQuery = "SELECT " + dnsJSON + " FROM dns_accounts"

func (s *Server) readRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/directories", func(w http.ResponseWriter, r *http.Request) {
		items := []map[string]string{}
		for _, name := range slices.Sorted(maps.Keys(s.Config.Directories)) {
			items = append(items, map[string]string{
				"name": name, "url": s.Config.Directories[name], "eab_mode": acme.EABMode(name),
			})
		}
		respond(w, 200, map[string]any{"items": items})
	})
	s.storageRoutes(mux)
	mux.HandleFunc("GET /v1/dns-providers", func(w http.ResponseWriter, r *http.Request) {
		respond(w, http.StatusOK, map[string]any{"items": dns.Providers()})
	})
	mux.HandleFunc("GET /v1/overview", s.overview)
	mux.HandleFunc("GET /v1/system", s.systemInfo)
	mux.HandleFunc("GET /v1/certs", s.certList)
	mux.HandleFunc("GET /v1/publish", s.publishList)
	mux.HandleFunc("GET /v1/jobs", s.jobList)
	mux.HandleFunc("GET /v1/ca-accounts", s.caList)
	mux.HandleFunc("GET /v1/dns-accounts", s.dnsList)
	mux.HandleFunc("GET /v1/certs/{name}", s.detail)
	mux.HandleFunc("GET /v1/jobs/{id}", s.jobDetail)
	mux.HandleFunc("GET /v1/dns-accounts/{id}", s.dnsDetail)
	mux.HandleFunc("GET /v1/ca-accounts/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			invalid(w)
			return
		}
		s.one(w, r, caQuery+" WHERE id=?", id)
	})
}

func (s *Server) one(w http.ResponseWriter, r *http.Request, query string, key any) {
	var data string
	if err := s.DB.QueryRowContext(r.Context(), query, key).Scan(&data); err != nil {
		failure(w, err)
		return
	}
	respond(w, 200, json.RawMessage(data))
}

func (s *Server) detail(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if r.Header.Get("Authorization") == "Bearer "+s.Config.APIToken {
		s.one(w, r, certQuery+" WHERE c.name=?", name)
		return
	}
	values, present := r.URL.Query()["ca"]
	if !present || len(values) != 1 || values[0] == "" {
		invalid(w)
		return
	}
	var before, after int64
	err := s.DB.QueryRowContext(r.Context(), `SELECT i.not_before,i.not_after
 FROM certs c JOIN issuers i ON i.cert_id=c.id JOIN ca_accounts a ON a.id=i.ca_account_id
 WHERE c.name=? AND json_extract(a.directory,'$.alias')=? AND i.not_after IS NOT NULL`, name, values[0]).Scan(&before, &after)
	if err != nil {
		failure(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	fmt.Fprintln(w, before, after)
}

func (s *Server) jobDetail(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		invalid(w)
		return
	}
	s.one(w, r, "SELECT "+jobDetailJSON+jobsFrom+" WHERE j.id=?", id)
}
