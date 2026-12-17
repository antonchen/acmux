package api

import (
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"time"

	upstream "golang.org/x/crypto/acme"

	"acmux/internal/protocol"
	"acmux/internal/server/acme"
	"acmux/internal/server/store"
)

func validEmail(value string) bool {
	a, err := mail.ParseAddress(value)
	return err == nil && a.Address == value
}

func (s *Server) createCA(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name      string        `json:"name"`
		Email     string        `json:"email"`
		Directory string        `json:"directory"`
		Binding   *acme.Binding `json:"eab"`
	}
	if !decode(r, &in) || strings.TrimSpace(in.Name) == "" || !validEmail(in.Email) {
		invalid(w)
		return
	}
	directory, ok := s.Config.Directories[in.Directory]
	if !ok {
		invalid(w)
		return
	}
	ctx := r.Context()
	var exists bool
	if err := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ca_accounts WHERE name=?)", in.Name).Scan(&exists); err != nil {
		failure(w, err)
		return
	}
	if exists {
		failure(w, store.ErrConflict)
		return
	}
	account, err := acme.Register(ctx, in.Directory, directory, in.Email, in.Binding)
	eccDirectory := acme.SSLComECCDirectory(in.Directory, directory)
	var eccAccount acme.Account
	if err == nil && eccDirectory != "" {
		eccAccount, err = acme.Register(ctx, in.Directory, eccDirectory, in.Email, in.Binding)
	}
	if err != nil {
		var problemDetail *upstream.Error
		switch {
		case errors.Is(err, acme.ErrBinding):
			problem(w, 400, "invalid_eab")
		case errors.As(err, &problemDetail) && problemDetail.StatusCode == 429:
			if retry := protocol.RetryAfter(problemDetail.Header.Get("Retry-After"), time.Now()); !retry.IsZero() {
				w.Header().Set("Retry-After", retry.UTC().Format(http.TimeFormat))
			}
			problem(w, 429, "rate_limited")
		default:
			problem(w, 502, "registration_failed")
		}
		return
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		failure(w, err)
		return
	}
	defer tx.Rollback()
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO ca_accounts(name,directory,email,account_url,private_key_pem)
 VALUES(?,json_object('alias',?,'url',?),?,?,?) RETURNING id`, in.Name, in.Directory, directory, in.Email, account.URL, account.PrivateKey).Scan(&id)
	if err != nil {
		failure(w, store.WriteError(err))
		return
	}
	if eccDirectory != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO ca_account_registrations(ca_account_id,directory_url,account_url,private_key_pem)
 VALUES(?,?,?,?)`, id, eccDirectory, eccAccount.URL, eccAccount.PrivateKey); err != nil {
			failure(w, store.WriteError(err))
			return
		}
	}
	if err := tx.Commit(); err != nil {
		failure(w, store.WriteError(err))
		return
	}
	respond(w, 201, map[string]int64{"id": id})
}
