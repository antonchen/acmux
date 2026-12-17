package dns

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	wire "github.com/miekg/dns"
)

func query(ctx context.Context, server, name string, kind uint16) (*wire.Msg, error) {
	req := new(wire.Msg).SetQuestion(name, kind)
	client := wire.Client{Timeout: 5 * time.Second}
	msg, _, err := client.ExchangeContext(ctx, req, server)
	if err == nil && msg.Truncated {
		client.Net = "tcp"
		msg, _, err = client.ExchangeContext(ctx, req, server)
	}
	if err != nil {
		return nil, err
	}
	if msg.Rcode != wire.RcodeSuccess && msg.Rcode != wire.RcodeNameError {
		return nil, fmt.Errorf("DNS response code %d", msg.Rcode)
	}
	return msg, nil
}

func target(ctx context.Context, server, name string) (string, error) {
	seen := map[string]bool{}
	for !seen[name] {
		seen[name] = true
		msg, err := query(ctx, server, name, wire.TypeCNAME)
		if err != nil {
			return "", err
		}
		next := ""
		for _, rr := range msg.Answer {
			if alias, ok := rr.(*wire.CNAME); ok && strings.EqualFold(alias.Hdr.Name, name) {
				next = strings.ToLower(alias.Target)
				break
			}
		}
		if next == "" {
			return name, nil
		}
		name = next
	}
	return "", ErrDelegation
}

// ErrDelegation identifies an invalid DNS delegation or conflicting credentials.
var ErrDelegation = errors.New("invalid DNS delegation or conflicting accounts")

func zoneFor(ctx context.Context, server, name string) (string, error) {
	for name != "" {
		msg, err := query(ctx, server, name, wire.TypeSOA)
		if err != nil {
			return "", err
		}
		for _, rr := range msg.Answer {
			if soa, ok := rr.(*wire.SOA); ok && strings.EqualFold(soa.Hdr.Name, name) {
				return name, nil
			}
		}
		_, name, _ = strings.Cut(name, ".")
	}
	return "", ErrDelegation
}

func (g *group) check(ctx context.Context, server, original string) string {
	msg, err := query(ctx, server, original, wire.TypeTXT)
	if err != nil {
		return "query_failed"
	}
	if msg.Rcode == wire.RcodeNameError {
		return "NXDOMAIN"
	}
	found := make(map[string]bool)
	for _, rr := range msg.Answer {
		if txt, ok := rr.(*wire.TXT); ok && strings.EqualFold(txt.Hdr.Name, g.name) {
			found[strings.Join(txt.Txt, "")] = true
		}
	}
	for _, value := range g.values {
		if !found[value] {
			return "missing_value"
		}
	}
	return ""
}

func (b *Batch) visible(ctx context.Context) bool {
	var wg sync.WaitGroup
	results := make(chan bool, len(b.service.Resolvers))
	for _, server := range b.service.Resolvers {
		wg.Go(func() {
			for _, g := range b.groups {
				for _, original := range g.originals {
					if g.check(ctx, server, original) != "" {
						results <- false
						return
					}
				}
			}
			results <- true
		})
	}
	wg.Wait()
	close(results)
	for ok := range results {
		if !ok {
			return false
		}
	}
	return true
}

// Diagnose samples authoritative TXT answers while the batch is still deployed.
func (b *Batch) Diagnose(ctx context.Context, jobID int64, reason string) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	logger := slog.With("job_id", jobID, "reason", reason)
	for _, g := range b.groups {
		if ctx.Err() != nil {
			break
		}
		g.diagnose(ctx, b.service.Resolvers[0], logger)
	}
	if ctx.Err() == context.DeadlineExceeded {
		logger.Warn("DNS diagnostic timeout")
	}
}

func (g *group) diagnose(ctx context.Context, resolver string, logger *slog.Logger) {
	logResult := func(server, status string) {
		for _, original := range g.originals {
			logger.Warn("DNS diagnostic", "name", original, "target", g.name, "server", server, "status", status)
		}
	}
	msg, err := query(ctx, resolver, g.zone, wire.TypeNS)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		logResult(resolver, "ns_query_failed")
		return
	}
	found := false
	for _, rr := range msg.Answer {
		ns, ok := rr.(*wire.NS)
		if !ok || !strings.EqualFold(ns.Hdr.Name, g.zone) {
			continue
		}
		found = true
		if ctx.Err() != nil {
			return
		}
		server := net.JoinHostPort(ns.Ns, "53")
		status := g.check(ctx, server, g.name)
		if ctx.Err() != nil {
			return
		}
		if status == "" {
			status = "visible"
		}
		logResult(server, status)
	}
	if !found {
		logResult(resolver, "ns_query_failed")
	}
}

// Wait brackets the whole batch's visibility checks with propagation delays.
func (b *Batch) Wait(ctx context.Context, deadline time.Time, delay, interval time.Duration) error {
	// Reserve the final delay even when resuming with a partial time budget.
	checkBy := deadline.Add(-delay)
	if err := propagationDelay(ctx, checkBy, delay); err != nil {
		return err
	}
	polling, cancel := context.WithDeadline(ctx, checkBy)
	defer cancel()
	for {
		if b.visible(polling) {
			if err := polling.Err(); err != nil {
				return err
			}
			return propagationDelay(ctx, deadline, delay)
		}
		select {
		case <-polling.Done():
			return polling.Err()
		case <-time.After(interval):
		}
	}
}

func propagationDelay(ctx context.Context, deadline time.Time, delay time.Duration) error {
	if time.Until(deadline) <= delay {
		return context.DeadlineExceeded
	}
	if delay > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		if !time.Now().Before(deadline) {
			return context.DeadlineExceeded
		}
	}
	return ctx.Err()
}
