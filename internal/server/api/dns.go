package api

import (
	"encoding/json"
	"net/http"
	"strconv"

	"acmux/internal/server/dns"
	"acmux/internal/server/store"
)

func (s *Server) dnsDetail(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		invalid(w)
		return
	}
	var name, provider, raw string
	if err := s.DB.QueryRowContext(r.Context(), "SELECT name,provider,credentials FROM dns_accounts WHERE id=?", id).Scan(&name, &provider, &raw); err != nil {
		failure(w, err)
		return
	}
	var stored map[string]string
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		failure(w, err)
		return
	}
	visible := make(map[string]string)
	for _, field := range dns.Fields(provider) {
		if value, ok := stored[field.Key]; ok && !field.Secret {
			visible[field.Key] = value
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, http.StatusOK, map[string]any{
		"id": id, "name": name, "provider": provider, "credentials": visible,
	})
}

func (s *Server) createDNS(w http.ResponseWriter, r *http.Request) {
	var a dns.Account
	if !decode(r, &a) || !a.Valid() {
		invalid(w)
		return
	}
	credentials, err := json.Marshal(a.Credentials)
	if err != nil {
		failure(w, err)
		return
	}
	var id int64
	err = s.DB.QueryRowContext(r.Context(), "INSERT INTO dns_accounts(name,provider,credentials) VALUES(?,?,?) RETURNING id", a.Name, a.Provider, string(credentials)).Scan(&id)
	if err != nil {
		failure(w, store.WriteError(err))
		return
	}
	respond(w, 201, map[string]int64{"id": id})
}
