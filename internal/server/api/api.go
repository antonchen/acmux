// Package api serves authenticated management and client requests.
package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"acmux/internal/protocol"
	"acmux/internal/server/config"
	"acmux/internal/server/dns"
	"acmux/internal/server/ip"
	"acmux/internal/server/store"
	"acmux/internal/server/workflow"
)

// Server owns the handlers sharing a database and startup configuration.
type Server struct {
	StartedAt time.Time
	Version   string
	DB        *sql.DB
	Config    *config.Config
	DNS       *dns.Service
	Engine    *workflow.Engine
	IP        *ip.Service
}

// Handler builds the service routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.readRoutes(mux)
	if s.IP != nil {
		s.ipRoutes(mux)
	}
	mux.HandleFunc("POST /v1/issuers/issue", s.issue)
	mux.HandleFunc("POST /v1/issuers/{id}/publish", s.publish)
	mux.HandleFunc("POST /v1/issuers/publish", s.batch)
	mux.HandleFunc("PUT /v1/ca-accounts/{id}", s.editCA)
	mux.HandleFunc("PUT /v1/dns-accounts/{id}", s.editDNS)
	mux.HandleFunc("PUT /v1/certs/{cert_id}", s.editCertificate)
	mux.HandleFunc("DELETE /v1/certs/{cert_id}", s.deleteCertificate)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("POST /v1/certs", s.createCertificate)
	mux.HandleFunc("POST /v1/certs/preview", s.previewCertificate)
	mux.HandleFunc("POST /v1/dns-accounts", s.createDNS)
	mux.HandleFunc("POST /v1/ca-accounts", s.createCA)
	for _, resource := range []string{"dns-accounts", "ca-accounts"} {
		mux.HandleFunc("DELETE /v1/"+resource+"/{id}", func(w http.ResponseWriter, r *http.Request) {
			id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
			if err != nil || id <= 0 {
				invalid(w)
				return
			}
			remove := func() error { return store.Delete(r.Context(), s.DB, resource, id) }
			if resource == "dns-accounts" {
				err = s.DNS.Edit(id, remove)
			} else {
				err = remove()
			}
			if err != nil {
				failure(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			auth := r.Header.Get("Authorization")
			switch {
			case auth == "Bearer "+s.Config.APIToken:
				if s.IP != nil && strings.HasPrefix(r.URL.Path, "/v1/ip/orders") {
					problem(w, 403, "forbidden")
					return
				}
			case s.Config.ClientToken != "" && auth == "Bearer "+s.Config.ClientToken:
				if !(r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/v1/certs/")) && !strings.HasPrefix(r.URL.Path, "/v1/ip/orders") {
					problem(w, 403, "forbidden")
					return
				}
			default:
				problem(w, 401, "unauthorized")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) deleteCertificate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("cert_id"), 10, 64)
	if err != nil || id <= 0 {
		invalid(w)
		return
	}
	rows, err := s.DB.QueryContext(r.Context(), `SELECT json_extract(a.directory,'$.alias'),c.name FROM issuers i
 JOIN certs c ON c.id=i.cert_id JOIN ca_accounts a ON a.id=i.ca_account_id WHERE c.id=?`, id)
	if err != nil {
		failure(w, err)
		return
	}
	type output struct{ alias, name string }
	var outputs []output
	for rows.Next() {
		var item output
		if err := rows.Scan(&item.alias, &item.name); err != nil {
			rows.Close()
			failure(w, err)
			return
		}
		outputs = append(outputs, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		failure(w, err)
		return
	}
	if err := rows.Close(); err != nil {
		failure(w, err)
		return
	}
	if err := store.Delete(r.Context(), s.DB, "certs", id); err != nil {
		failure(w, err)
		return
	}
	for _, item := range outputs {
		s.Engine.RemoveLocal(item.alias, item.name)
	}
	w.WriteHeader(http.StatusNoContent)
}

func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		return
	}
}

func problem(w http.ResponseWriter, status int, code string) {
	respond(w, status, protocol.Error{Code: code, Message: http.StatusText(status)})
}

func invalid(w http.ResponseWriter) { problem(w, 400, "invalid_request") }

func failure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrReference):
		invalid(w)
	case errors.Is(err, store.ErrConflict), errors.Is(err, dns.ErrBusy):
		problem(w, 409, "conflict")
	case errors.Is(err, sql.ErrNoRows):
		problem(w, 404, "not_found")
	default:
		problem(w, 500, "internal_error")
	}
}

func decode(r *http.Request, dst any) bool {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	return d.Decode(dst) == nil && d.Decode(new(any)) == io.EOF
}
