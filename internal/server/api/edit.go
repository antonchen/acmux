package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"acmux/internal/server/dns"
	"acmux/internal/server/store"
)

func (s *Server) editCA(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 || !decode(r, &in) || strings.TrimSpace(in.Name) == "" || !validEmail(in.Email) {
		invalid(w)
		return
	}
	err = s.DB.QueryRowContext(r.Context(), "UPDATE ca_accounts SET name=?,email=? WHERE id=? RETURNING id", in.Name, in.Email, id).Scan(&id)
	if err != nil {
		failure(w, store.WriteError(err))
		return
	}
	s.one(w, r, caQuery+" WHERE id=?", id)
}

func (s *Server) editDNS(w http.ResponseWriter, r *http.Request) {
	var a dns.Account
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 || !decode(r, &a) {
		invalid(w)
		return
	}
	ctx := r.Context()
	err = s.DNS.Edit(id, func() error {
		if a.Credentials == nil {
			var raw string
			if err := s.DB.QueryRowContext(ctx, "SELECT credentials FROM dns_accounts WHERE id=?", id).Scan(&raw); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(raw), &a.Credentials); err != nil {
				return err
			}
		}
		if !a.Valid() {
			return store.ErrReference
		}
		raw, err := json.Marshal(a.Credentials)
		if err != nil {
			return err
		}
		return s.DB.QueryRowContext(ctx, "UPDATE dns_accounts SET name=?,provider=?,credentials=? WHERE id=? RETURNING id", a.Name, a.Provider, string(raw), id).Scan(&id)
	})
	if err != nil {
		failure(w, store.WriteError(err))
		return
	}
	s.one(w, r, dnsQuery+" WHERE id=?", id)
}

func (s *Server) editCertificate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("cert_id"), 10, 64)
	if err != nil || id <= 0 {
		invalid(w)
		return
	}
	var input certificateInput
	if !decode(r, &input) {
		invalid(w)
		return
	}
	c, _, ok := input.normalize(false)
	if !ok {
		invalid(w)
		return
	}
	var result store.ReplaceResult
	err = s.DNS.EditReferences(func(busy func(int64) bool) error {
		var updateErr error
		result, updateErr = store.Replace(r.Context(), s.DB, id, c, s.Config.Scheduler.MaxAttempts, busy)
		return updateErr
	})
	if err != nil {
		failure(w, err)
		return
	}
	for _, removed := range result.Removed {
		s.Engine.RemoveLocal(removed.Alias, removed.Name)
	}
	ctx := context.WithoutCancel(r.Context())
	for _, issuerID := range result.WriteLocalIDs {
		if err := s.Engine.ExportLocal(ctx, issuerID); err != nil {
			slog.Error("write renamed local certificate", "issuer_id", issuerID, "error", err)
		}
	}
	s.Engine.Wake()
	s.writeCertificate(w, r, 200, id, result.TaskIDs)
}
