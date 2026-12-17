// Package ip relays short-lived IP orders without persisting client material.
package ip

import (
	"context"
	"crypto/x509"
	"database/sql"
	"encoding/pem"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/netip"
	"slices"
	"sync"
	"time"

	upstream "golang.org/x/crypto/acme"

	"acmux/internal/protocol"
	"acmux/internal/server/acme"
	"acmux/internal/server/store"
	"acmux/internal/server/workflow"
)

// Order errors are translated into HTTP responses by the API.
var (
	ErrInvalid  = errors.New("invalid_request")
	ErrUnknown  = errors.New("unknown_ca_account")
	ErrBusy     = errors.New("rate_limited")
	ErrConflict = errors.New("conflict")
	ErrMissing  = errors.New("not_found")
)

type entry struct {
	request protocol.Request
	order   protocol.Order
	chain   string
	ready   chan struct{}
	cancel  context.CancelFunc
	ids     []int
	retry   time.Time
}

// Service owns all in-memory orders for the single configured client token.
type Service struct {
	engine  *workflow.Engine
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	orders  map[string]*entry
	workers sync.WaitGroup
}

// New binds all order lifetimes to the server process.
func New(ctx context.Context, e *workflow.Engine) *Service {
	ctx, cancel := context.WithCancel(ctx)
	return &Service{engine: e, ctx: ctx, cancel: cancel, orders: make(map[string]*entry)}
}

// Close cancels outstanding requests and waits for workers to exit.
func (s *Service) Close() { s.cancel(); s.workers.Wait() }

func parse(raw string) (*x509.CertificateRequest, []string, error) {
	block, rest := pem.Decode([]byte(raw))
	if block == nil || block.Type != "CERTIFICATE REQUEST" || len(rest) != 0 {
		return nil, nil, ErrInvalid
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil || csr.CheckSignature() != nil || protocol.KeyType(csr.PublicKey) == "" || !protocol.IPOnly(csr) {
		return nil, nil, ErrInvalid
	}
	var addresses []string
	for _, ip := range csr.IPAddresses {
		addr, ok := netip.AddrFromSlice(ip)
		if !ok || !protocol.PublicIP(addr) {
			return nil, nil, ErrInvalid
		}
		addresses = append(addresses, addr.Unmap().String())
	}
	slices.Sort(addresses)
	return csr, slices.Compact(addresses), nil
}

// Start deduplicates requests before reserving CA capacity.
func (s *Service) Start(ctx context.Context, in protocol.Request) (protocol.Order, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old := s.orders[in.ID]; old != nil {
		if old.request != in {
			return protocol.Order{}, ErrConflict
		}
		return old.order, nil
	}
	csr, addresses, err := parse(in.CSR)
	if err != nil {
		return protocol.Order{}, err
	}
	var a store.CAIdentity
	err = s.engine.DB.QueryRowContext(ctx, `SELECT id,json_extract(directory,'$.url'),json_extract(directory,'$.alias'),account_url,private_key_pem FROM ca_accounts WHERE name=?`,
		in.Account).Scan(&a.ID, &a.Directory, &a.Alias, &a.Account.URL, &a.Account.PrivateKey)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.Order{}, ErrUnknown
	}
	if err != nil {
		return protocol.Order{}, err
	}
	identity, err := a.ForOrder(ctx, s.engine.DB, protocol.KeyType(csr.PublicKey))
	if err != nil {
		return protocol.Order{}, err
	}
	c, err := identity.Account.Client(identity.Directory)
	if err != nil {
		return protocol.Order{}, err
	}
	release, ok := s.engine.Acquire(c.DirectoryURL)
	if !ok {
		return protocol.Order{}, ErrBusy
	}
	deadline := time.Now().Add(s.engine.Config.IPOrderTimeout)
	lifetime, cancel := context.WithDeadline(s.ctx, deadline)
	item := &entry{request: in, order: protocol.Order{ID: in.ID, Status: protocol.Ordering, ExpiresAt: deadline.Unix()}, ready: make(chan struct{}), cancel: cancel}
	s.orders[in.ID] = item
	s.workers.Go(func() {
		defer cancel()
		err := s.run(lifetime, item, c, csr, addresses, s.engine.Config.IPProfiles[a.Alias], release)
		if err != nil {
			s.mu.Lock()
			code := "ca_error"
			var remote *upstream.Error
			if errors.As(err, &remote) {
				item.retry = protocol.RetryAfter(remote.Header.Get("Retry-After"), time.Now())
				if remote.StatusCode == 429 {
					code = "rate_limited"
				} else if acme.PermanentRejection(remote.StatusCode) {
					code = "rejected"
				}
			}
			if errors.Is(err, acme.ErrUnsupported) {
				code = "unsupported_challenge"
			}
			item.order.Status = protocol.Failed
			item.order.ErrorCode = &code
			item.order.Challenges = nil
			s.mu.Unlock()
		}
		<-lifetime.Done()
		s.mu.Lock()
		if s.orders[in.ID] == item {
			delete(s.orders, in.ID)
		}
		s.mu.Unlock()
	})
	return item.order, nil
}

func (s *Service) run(ctx context.Context, item *entry, c *upstream.Client, csr *x509.CertificateRequest, addresses []string, profile string, release func()) error {
	defer func() {
		if release != nil {
			release()
		}
	}()
	order, err := acme.OpenOrder(ctx, c, "", profile, upstream.IPIDs(addresses...))
	if err != nil {
		return err
	}
	authorizations := acme.IPAuthorizations(c, order.AuthzURLs)
	pending, err := authorizations.Challenges(ctx)
	if err != nil {
		return err
	}
	if len(pending) > 0 {
		var challenges []protocol.Challenge
		var ids []int
		for _, auth := range pending {
			value, err := c.HTTP01ChallengeResponse(auth.Challenge.Token)
			if err != nil {
				return err
			}
			id := rand.IntN(1<<30) + 1
			ids = append(ids, id)
			challenges = append(challenges, protocol.Challenge{ID: id, Type: "http-01", Identifier: auth.Name, Token: auth.Challenge.Token, Authorization: value})
		}
		release()
		release = nil
		s.mu.Lock()
		item.ids = ids
		item.order.Challenges = challenges
		item.order.Status = protocol.AwaitingChallenge
		s.mu.Unlock()
		select {
		case <-item.ready:
		case <-ctx.Done():
			return ctx.Err()
		}
		for release == nil {
			release, _ = s.engine.Acquire(c.DirectoryURL)
			if release == nil {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Second):
				}
			}
		}
		if err := acme.Confirm(ctx, c, pending); err != nil {
			return err
		}
	}
	if err := authorizations.Wait(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	item.order.Status = protocol.Finalizing
	s.mu.Unlock()
	result, err := acme.Finish(ctx, c, order.URI, csr)
	if err != nil {
		return err
	}
	if result.P256CA {
		slog.Warn("p256_ca_in_chain", "request_id", item.request.ID)
	}
	s.mu.Lock()
	item.chain = result.Chain
	item.order.Status = protocol.Succeeded
	s.mu.Unlock()
	return nil
}

// Ready accepts the exact challenge set once, including on repeated delivery.
func (s *Service) Ready(id string, ids []int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.orders[id]
	if item == nil {
		return ErrMissing
	}
	slices.Sort(ids)
	slices.Sort(item.ids)
	if len(ids) == 0 || !slices.Equal(ids, item.ids) {
		return ErrConflict
	}
	if item.order.Status == protocol.AwaitingChallenge {
		item.order.Status = protocol.Validating
		item.order.Challenges = nil
		close(item.ready)
	}
	return nil
}

// Snapshot reads status and any downloadable chain without advancing the order.
func (s *Service) Snapshot(id string) (protocol.Order, string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.orders[id]
	if item == nil {
		return protocol.Order{}, "", time.Time{}, ErrMissing
	}
	return item.order, item.chain, item.retry, nil
}

// Release drops a received or abandoned order immediately.
func (s *Service) Release(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.orders[id]
	if item == nil {
		return ErrMissing
	}
	delete(s.orders, id)
	item.cancel()
	return nil
}
