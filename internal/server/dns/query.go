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

func (b *Batch) diagnose(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for _, g := range b.groups {
		msg, err := query(ctx, b.service.Resolvers[0], g.zone, wire.TypeNS)
		if err != nil {
			continue
		}
		for _, rr := range msg.Answer {
			ns, ok := rr.(*wire.NS)
			if !ok {
				continue
			}
			server := net.JoinHostPort(ns.Ns, "53")
			status := g.check(ctx, server, g.name)
			if status == "" {
				status = "visible"
			}
			slog.Warn("DNS propagation timeout", "name", g.name, "server", server, "status", status)
		}
	}
}

// Wait checks every resolver against all original challenge names.
func (b *Batch) Wait(ctx context.Context, deadline time.Time, interval time.Duration) error {
	polling, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	for {
		if b.visible(polling) {
			return nil
		}
		select {
		case <-polling.Done():
			if ctx.Err() == nil {
				b.diagnose(ctx)
			}
			return polling.Err()
		case <-time.After(interval):
		}
	}
}
