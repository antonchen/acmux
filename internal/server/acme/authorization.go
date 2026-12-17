package acme

import (
	"context"
	"errors"
	"strings"
	"time"

	upstream "golang.org/x/crypto/acme"
)

// ErrUnsupported indicates a missing challenge type.
var ErrUnsupported = errors.New("unsupported_challenge")

// AuthorizationFailure carries a bounded reason without the CA response body.
type AuthorizationFailure struct{ Reason string }

func (e *AuthorizationFailure) Error() string { return e.Reason }

// Pending couples a challenge to its original identifier.
type Pending struct {
	Name      string
	Challenge *upstream.Challenge
}

func invalidAuthorization(a *upstream.Authorization) error {
	reason := "invalid_authorization"
	for _, ch := range a.Challenges {
		var detail *upstream.Error
		if !errors.As(ch.Error, &detail) {
			continue
		}
		switch strings.TrimPrefix(detail.ProblemType, "urn:ietf:params:acme:error:") {
		case "dns":
			reason = "dns"
			if strings.Contains(strings.ToUpper(detail.Detail), "NXDOMAIN") {
				reason = "NXDOMAIN"
			}
		case "connection":
			reason = "connection"
		case "unauthorized":
			reason = "unauthorized"
		case "rateLimited":
			reason = "rate_limited"
		}
	}
	return &AuthorizationFailure{Reason: reason}
}

// Challenges skips valid authorizations and challenges already being processed.
func Challenges(ctx context.Context, c *upstream.Client, urls []string, kind string) ([]Pending, error) {
	var pending []Pending
	for _, uri := range urls {
		a, err := c.GetAuthorization(ctx, uri)
		if err != nil {
			return nil, err
		}
		switch a.Status {
		case upstream.StatusValid, upstream.StatusProcessing:
			continue
		case upstream.StatusPending:
		default:
			return nil, invalidAuthorization(a)
		}
		var selected *upstream.Challenge
		for _, ch := range a.Challenges {
			if ch.Type == kind {
				selected = ch
				break
			}
		}
		if selected == nil {
			return nil, ErrUnsupported
		}
		switch selected.Status {
		case upstream.StatusProcessing, upstream.StatusValid:
			continue
		case upstream.StatusPending:
		default:
			return nil, invalidAuthorization(a)
		}
		name := a.Identifier.Value
		if a.Wildcard {
			name = "*." + name
		}
		pending = append(pending, Pending{Name: name, Challenge: selected})
	}
	return pending, nil
}

// Confirm submits the whole prepared batch before polling any authorization.
func Confirm(ctx context.Context, c *upstream.Client, pending []Pending) error {
	for _, item := range pending {
		if _, err := c.Accept(ctx, item.Challenge); err != nil {
			return err
		}
	}
	return nil
}

// WaitAuthorizations keeps sibling challenges deployed until validation finishes.
func WaitAuthorizations(ctx context.Context, c *upstream.Client, urls []string) error {
	var failure error
	outstanding := append([]string(nil), urls...)
	for len(outstanding) > 0 {
		remaining := outstanding[:0]
		for _, uri := range outstanding {
			a, err := c.GetAuthorization(ctx, uri)
			if err != nil {
				return err
			}
			switch a.Status {
			case upstream.StatusValid:
			case upstream.StatusProcessing, upstream.StatusPending:
				remaining = append(remaining, uri)
			default:
				failure = invalidAuthorization(a)
			}
		}
		outstanding = remaining
		if len(outstanding) > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
			}
		}
	}
	return failure
}
