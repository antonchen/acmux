package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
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
		slog.Warn("CA account creation failed", "stage", "validate", "code", "invalid_request")
		invalid(w)
		return
	}
	directory, ok := s.Config.Directories[in.Directory]
	if !ok {
		slog.Warn("CA account creation failed", "stage", "validate", "code", "unknown_directory")
		invalid(w)
		return
	}
	ctx := r.Context()
	logger := slog.With("ca", in.Directory)
	databaseFailure := func(stage string, err error) {
		logger.Error("CA account creation failed", "stage", stage, "error_type", fmt.Sprintf("%T", err))
		failure(w, err)
	}
	var exists bool
	if err := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ca_accounts WHERE name=?)", in.Name).Scan(&exists); err != nil {
		databaseFailure("lookup", err)
		return
	}
	if exists {
		logger.Warn("CA account creation failed", "stage", "lookup", "code", "conflict")
		failure(w, store.ErrConflict)
		return
	}
	eccDirectory := acme.SSLComECCDirectory(in.Directory, directory)
	stage := "register"
	if eccDirectory != "" {
		stage = "register_rsa"
	}
	account, err := acme.Register(ctx, in.Directory, directory, in.Email, in.Binding)
	var eccAccount acme.Account
	if err == nil && eccDirectory != "" {
		stage = "register_ecc"
		eccAccount, err = acme.Register(ctx, in.Directory, eccDirectory, in.Email, in.Binding)
	}
	if err != nil {
		registrationFailure(w, logger, stage, err)
		return
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		databaseFailure("begin", err)
		return
	}
	defer tx.Rollback()
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO ca_accounts(name,directory,email,account_url,private_key_pem)
 VALUES(?,json_object('alias',?,'url',?),?,?,?) RETURNING id`, in.Name, in.Directory, directory, in.Email, account.URL, account.PrivateKey).Scan(&id)
	if err != nil {
		databaseFailure("save_account", store.WriteError(err))
		return
	}
	if eccDirectory != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO ca_account_registrations(ca_account_id,directory_url,account_url,private_key_pem)
 VALUES(?,?,?,?)`, id, eccDirectory, eccAccount.URL, eccAccount.PrivateKey); err != nil {
			databaseFailure("save_ecc", store.WriteError(err))
			return
		}
	}
	if err := tx.Commit(); err != nil {
		databaseFailure("commit", store.WriteError(err))
		return
	}
	respond(w, 201, map[string]int64{"id": id})
}

func registrationFailure(w http.ResponseWriter, logger *slog.Logger, stage string, err error) {
	status, code := http.StatusBadGateway, "registration_failed"
	remote, isRemote := errors.AsType[*upstream.Error](err)
	switch {
	case errors.Is(err, acme.ErrBinding):
		stage, status, code = "validate", http.StatusBadRequest, "invalid_eab"
	case isRemote:
		logger = logger.With("http_status", remote.StatusCode)
		if kind, ok := strings.CutPrefix(remote.ProblemType, "urn:ietf:params:acme:error:"); ok {
			logger = logger.With("acme_problem", kind)
		}
		if remote.StatusCode == http.StatusTooManyRequests {
			status, code = http.StatusTooManyRequests, "rate_limited"
			if retry := protocol.RetryAfter(remote.Header.Get("Retry-After"), time.Now()); !retry.IsZero() {
				w.Header().Set("Retry-After", retry.UTC().Format(http.TimeFormat))
			}
		} else {
			logger = logger.With("error_type", fmt.Sprintf("%T", err))
		}
	case errors.Is(err, context.DeadlineExceeded):
		logger = logger.With("error", context.DeadlineExceeded.Error())
	case errors.Is(err, context.Canceled):
		logger = logger.With("error", context.Canceled.Error())
	default:
		// Transport errors can include private URLs. Log only the underlying type.
		if transport, ok := errors.AsType[*url.Error](err); ok {
			err = transport.Err
		}
		logger = logger.With("error_type", fmt.Sprintf("%T", err))
	}
	logger.Error("CA account creation failed", "stage", stage, "code", code)
	problem(w, status, code)
}
