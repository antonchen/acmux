package api

import (
	"io"
	"net/http"

	"acmux/internal/protocol"
	"acmux/internal/server/config"
	"acmux/internal/server/ip"
	"acmux/internal/server/store"
)

func (s *Server) ipRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/ip/orders", func(w http.ResponseWriter, r *http.Request) {
		var req protocol.Request
		if !decode(r, &req) || !config.ValidName(req.ID) || req.Account == "" {
			invalid(w)
			return
		}
		order, err := s.IP.Start(r.Context(), req)
		if err != nil {
			ipFailure(w, err)
			return
		}
		respond(w, 202, order)
	})
	mux.HandleFunc("GET /v1/ip/orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		order, _, retry, err := s.IP.Snapshot(r.PathValue("id"))
		if err != nil {
			ipFailure(w, err)
			return
		}
		if !retry.IsZero() {
			w.Header().Set("Retry-After", retry.UTC().Format(http.TimeFormat))
		}
		respond(w, 200, order)
	})
	mux.HandleFunc("POST /v1/ip/orders/{id}/ready", func(w http.ResponseWriter, r *http.Request) {
		var ready protocol.Ready
		if !decode(r, &ready) {
			invalid(w)
			return
		}
		if err := s.IP.Ready(r.PathValue("id"), ready.IDs); err != nil {
			ipFailure(w, err)
			return
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("GET /v1/ip/orders/{id}/certificate", func(w http.ResponseWriter, r *http.Request) {
		order, chain, _, err := s.IP.Snapshot(r.PathValue("id"))
		if err != nil {
			ipFailure(w, err)
			return
		}
		if order.Status != protocol.Succeeded {
			ipFailure(w, ip.ErrConflict)
			return
		}
		w.Header().Set("Content-Type", "application/pem-certificate-chain")
		io.WriteString(w, chain)
	})
	mux.HandleFunc("DELETE /v1/ip/orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.IP.Release(r.PathValue("id")); err != nil {
			ipFailure(w, err)
			return
		}
		w.WriteHeader(204)
	})
}

func ipFailure(w http.ResponseWriter, err error) {
	switch err {
	case ip.ErrBusy:
		w.Header().Set("Retry-After", "1")
		problem(w, 429, "rate_limited")
	case ip.ErrUnknown:
		problem(w, 400, "unknown_ca_account")
	case ip.ErrInvalid:
		invalid(w)
	case ip.ErrConflict:
		problem(w, 409, "conflict")
	case store.ErrMissingCARegistration:
		problem(w, 409, "ca_registration_missing")
	case ip.ErrMissing:
		problem(w, 404, "not_found")
	default:
		failure(w, err)
	}
}
