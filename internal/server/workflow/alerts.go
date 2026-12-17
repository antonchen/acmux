package workflow

import (
	"context"
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	upstream "golang.org/x/crypto/acme"

	"acmux/internal/protocol"
	"acmux/internal/server/acme"
	"acmux/internal/server/dns"
	"acmux/internal/server/store"
	"acmux/internal/server/webhook"
)

func classify(cause error, now time.Time) (detail store.JobError, permanent, discard bool) {
	var auth *acme.AuthorizationFailure
	var remote *upstream.Error
	var unknownAuthority x509.UnknownAuthorityError
	switch {
	case errors.As(cause, &auth):
		detail.Code = auth.Reason
		discard = true
		permanent = auth.Reason == "unauthorized"
	case errors.As(cause, &remote):
		detail.Code = "ca_error"
		if remote.StatusCode == 429 {
			detail.Code = "rate_limited"
		}
		permanent = remote.StatusCode >= 400 && remote.StatusCode < 500 && remote.StatusCode != 429 && remote.StatusCode != 408
		if at := protocol.RetryAfter(remote.Header.Get("Retry-After"), now); !at.IsZero() {
			detail.RetryAfter = at.Unix()
			if at.Nanosecond() != 0 {
				detail.RetryAfter++
			}
		}
	case errors.Is(cause, dns.ErrDelegation), errors.Is(cause, acme.ErrUnsupported):
		detail.Code = "invalid_configuration"
		permanent = true
	case errors.Is(cause, store.ErrMissingCARegistration):
		detail.Code = "ca_registration_missing"
		permanent = true
	case errors.Is(cause, errUpload):
		detail.Code = "upload_failed"
	case errors.Is(cause, context.DeadlineExceeded):
		detail.Code = "timeout"
	case errors.As(cause, &unknownAuthority):
		detail.Code = "untrusted_certificate_chain"
	default:
		detail.Code = "operation_failed"
	}
	return detail, permanent, discard
}

func logJobCause(cause error) slog.Attr {
	var unknownAuthority x509.UnknownAuthorityError
	var remote *upstream.Error
	var provider interface{ ErrorCode() string }
	switch {
	case errors.As(cause, &unknownAuthority):
		return slog.String("error", unknownAuthority.Error())
	case errors.As(cause, &remote):
		return slog.Int("http_status", remote.StatusCode)
	case errors.As(cause, &provider):
		return slog.String("provider_error_code", provider.ErrorCode())
	case errors.Is(cause, context.DeadlineExceeded):
		return slog.String("error", context.DeadlineExceeded.Error())
	default:
		// Transport errors may include request URLs containing credentials.
		return slog.String("error_type", fmt.Sprintf("%T", cause))
	}
}

func (e *Engine) reportFailure(ctx context.Context, id int64, status string, detail store.JobError, next int64, cause error) {
	a := webhook.Alert{JobID: id, ErrorCode: detail.Code}
	var before sql.NullInt64
	var kind string
	err := e.DB.QueryRowContext(ctx, `SELECT c.name,json_extract(ca.directory,'$.alias'),i.id,i.not_before,i.not_after,j.kind
 FROM jobs j JOIN issuers i ON i.id=j.issuer_id JOIN certs c ON c.id=i.cert_id
 JOIN ca_accounts ca ON ca.id=i.ca_account_id WHERE j.id=?`, id).Scan(&a.Name, &a.CA, &a.IssuerID, &before, &a.After, &kind)
	if err != nil {
		slog.Error("load failure details", "job_id", id)
		return
	}
	slog.Error("job failed", "name", a.Name, "ca", a.CA, "issuer_id", a.IssuerID, "job_id", id, "status", status, "code", detail.Code, logJobCause(cause))
	if status == "failed" {
		a.Event = kind + "_failed"
	} else if a.After != nil && before.Valid && kind == "issue" {
		_, force := RenewalWindow(e.Config, before.Int64, *a.After)
		if max(next, detail.RetryAfter) > force.Unix() {
			a.Event = "renewal_due"
		}
	}
	if a.Event != "" {
		e.notify(ctx, a)
	}
}

func (e *Engine) notify(ctx context.Context, a webhook.Alert) {
	slog.Warn(a.Event, "name", a.Name, "ca", a.CA, "issuer_id", a.IssuerID, "job_id", a.JobID, "code", a.ErrorCode)
	if err := e.Webhook.Send(ctx, a); err != nil {
		slog.Warn("webhook delivery failed", "job_id", a.JobID, "error", err)
	}
}
