package api

import (
	"net/http"

	"acmux/internal/server/store"
)

func (s *Server) previewCertificate(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID   *int64            `json:"cert_id"`
		Cert *certificateInput `json:"cert"`
	}
	if !decode(r, &input) || input.Cert == nil || input.ID != nil && *input.ID <= 0 {
		invalid(w)
		return
	}
	creating := input.ID == nil
	cert, addedDomains, ok := input.Cert.normalize(creating)
	if !ok {
		invalid(w)
		return
	}

	var result store.CertificatePreview
	var err error
	if creating {
		result, err = store.PreviewCertificate(r.Context(), s.DB, 0, cert, 0, nil)
	} else {
		err = s.DNS.EditReferences(func(busy func(int64) bool) error {
			var previewErr error
			result, previewErr = store.PreviewCertificate(r.Context(), s.DB, *input.ID, cert, s.Config.Scheduler.MaxAttempts, busy)
			return previewErr
		})
	}
	if err != nil {
		failure(w, err)
		return
	}
	respond(w, http.StatusOK, struct {
		store.CertificatePreview

		AddedDomains []string `json:"added_domains"`
	}{CertificatePreview: result, AddedDomains: addedDomains})
}
