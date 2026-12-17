package acme

import (
	"context"
	"errors"
	"strings"
	"time"

	upstream "golang.org/x/crypto/acme"

	"acmux/internal/protocol"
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

// Authorizations tracks challenges and polling deadlines for one order.
type Authorizations struct {
	client *upstream.Client
	urls   []string
	kind   string
	next   map[string]time.Time
}

// DNSAuthorizations schedules DNS challenges independently by authorization URL.
func DNSAuthorizations(c *upstream.Client, urls []string) *Authorizations {
	return &Authorizations{client: c, urls: urls, kind: "dns-01", next: make(map[string]time.Time)}
}

// IPAuthorizations polls HTTP challenges in fixed-interval rounds.
func IPAuthorizations(c *upstream.Client, urls []string) *Authorizations {
	return &Authorizations{client: c, urls: urls, kind: "http-01"}
}

// Challenges skips valid authorizations and challenges already being processed.
func (b *Authorizations) Challenges(ctx context.Context) ([]Pending, error) {
	var pending []Pending
	for _, uri := range b.urls {
		a, err := b.poll(ctx, uri)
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
			if ch.Type == b.kind {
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

const authorizationInterval = 2 * time.Second

func (b *Authorizations) poll(ctx context.Context, uri string) (*upstream.Authorization, error) {
	if b.kind != "dns-01" {
		return b.client.GetAuthorization(ctx, uri)
	}
	var hint string
	a, err := b.client.GetAuthorization(context.WithValue(ctx, retryAfterKey{}, &hint), uri)
	if err == nil && (a.Status == upstream.StatusProcessing || a.Status == upstream.StatusPending) {
		now := time.Now()
		due := protocol.RetryAfter(hint, now)
		if floor := now.Add(authorizationInterval); due.Before(floor) {
			due = floor
		}
		b.next[uri] = due
	}
	return a, err
}

// Wait keeps sibling challenges deployed until every authorization finishes.
func (b *Authorizations) Wait(ctx context.Context) error {
	var failure error
	outstanding := append([]string(nil), b.urls...)
	for len(outstanding) > 0 {
		remaining := outstanding[:0]
		var earliest time.Time
		for _, uri := range outstanding {
			if !time.Now().Before(b.next[uri]) {
				a, err := b.poll(ctx, uri)
				if err != nil {
					return err
				}
				switch a.Status {
				case upstream.StatusValid:
					continue
				case upstream.StatusProcessing, upstream.StatusPending:
					// Keep the challenge deployed until the whole batch finishes.
				default:
					failure = invalidAuthorization(a)
					continue
				}
			}
			remaining = append(remaining, uri)
			if due := b.next[uri]; earliest.IsZero() || due.Before(earliest) {
				earliest = due
			}
		}
		outstanding = remaining
		if len(outstanding) == 0 {
			break
		}
		delay := authorizationInterval
		if b.kind == "dns-01" {
			delay = time.Until(earliest)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
	return failure
}
