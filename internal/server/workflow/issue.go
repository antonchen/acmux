// Package workflow coordinates durable domain certificate jobs.
package workflow

import (
	"context"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	upstream "golang.org/x/crypto/acme"

	"acmux/internal/protocol"
	"acmux/internal/server/acme"
	"acmux/internal/server/config"
	"acmux/internal/server/dns"
	"acmux/internal/server/store"
	"acmux/internal/server/webhook"
)

// Engine shares the service database and DNS coordinator.
type Engine struct {
	DB      *sql.DB
	Config  *config.Config
	DNS     *dns.Service
	Webhook *webhook.Client
	wake    chan struct{}
	mu      sync.Mutex
	active  map[string]int
	locks   map[int64]*sync.Mutex
	localMu sync.Mutex
}

type orderState struct {
	URL      string `json:"url,omitempty"`
	CSR      []byte `json:"csr"`
	Key      string `json:"private_key_pem"`
	Deadline int64  `json:"deadline_at,omitempty"`
}

type issuance struct {
	id       int64
	issuerID int64
	certID   int64
	alias    string
	phase    string
	order    orderState
}

func (e *Engine) save(ctx context.Context, j *issuance, phase string, limit time.Duration) error {
	if j.phase != phase || j.order.Deadline == 0 {
		j.order.Deadline = 0
		if limit > 0 {
			j.order.Deadline = time.Now().Add(limit).Unix()
		}
	}
	j.phase = phase
	raw, err := json.Marshal(map[string]orderState{"order": j.order})
	if err != nil {
		return err
	}
	_, err = e.DB.ExecContext(ctx, "UPDATE jobs SET phase=?,work=? WHERE id=? AND status='running'", phase, string(raw), j.id)
	return err
}

func (e *Engine) issue(ctx context.Context, j *issuance) (acme.Result, error) {
	var keyType, domains, work string
	var dnsAccountID int64
	var a store.CAIdentity
	err := e.DB.QueryRowContext(ctx, `SELECT i.cert_id,c.key_type,c.domains,c.dns_account_id,
 a.id,json_extract(a.directory,'$.alias'),json_extract(a.directory,'$.url'),a.account_url,a.private_key_pem,
 coalesce(j.phase,''),coalesce(j.work,'{}') FROM jobs j JOIN issuers i ON i.id=j.issuer_id
 JOIN certs c ON c.id=i.cert_id JOIN ca_accounts a ON a.id=i.ca_account_id WHERE j.id=?`, j.id).
		Scan(&j.certID, &keyType, &domains, &dnsAccountID, &a.ID, &j.alias, &a.Directory, &a.Account.URL, &a.Account.PrivateKey, &j.phase, &work)
	if err != nil {
		return acme.Result{}, err
	}
	a.Alias = j.alias
	var names []string
	if err := json.Unmarshal([]byte(domains), &names); err != nil {
		return acme.Result{}, err
	}
	var state struct {
		Order orderState `json:"order"`
	}
	if err := json.Unmarshal([]byte(work), &state); err != nil {
		return acme.Result{}, err
	}
	j.order = state.Order
	if len(j.order.CSR) == 0 {
		j.order.Key, j.order.CSR, err = protocol.NewRequest(keyType, &x509.CertificateRequest{DNSNames: names})
		if err != nil {
			return acme.Result{}, err
		}
		if err := e.save(ctx, j, "ordering", 0); err != nil {
			return acme.Result{}, err
		}
	}
	csr, err := x509.ParseCertificateRequest(j.order.CSR)
	if err != nil {
		return acme.Result{}, err
	}
	identity, err := a.ForOrder(ctx, e.DB, protocol.KeyType(csr.PublicKey))
	if err != nil {
		return acme.Result{}, err
	}
	c, err := identity.Account.Client(identity.Directory)
	if err != nil {
		return acme.Result{}, err
	}
	order, err := acme.OpenOrder(ctx, c, j.order.URL, e.Config.DomainProfiles[j.alias], upstream.DomainIDs(names...))
	if err != nil {
		return acme.Result{}, err
	}
	if order.URI == "" {
		return acme.Result{}, errors.New("missing order URL")
	}
	if j.order.URL == "" {
		j.order.URL = order.URI
		if err := e.save(ctx, j, "ordering", 0); err != nil {
			return acme.Result{}, err
		}
	}
	switch order.Status {
	case upstream.StatusInvalid:
		return acme.Result{}, &acme.AuthorizationFailure{Reason: "invalid_order"}
	case upstream.StatusPending:
		domainsInOrder := make(map[string]bool, len(names))
		for _, name := range names {
			domainsInOrder[strings.TrimPrefix(name, "*.")] = true
		}
		if err = e.validate(ctx, j, c, order.AuthzURLs, dnsAccountID, domainsInOrder); err != nil {
			return acme.Result{}, err
		}
	}
	if order.Status != upstream.StatusValid {
		if err := e.save(ctx, j, "finalizing", e.Config.DNS.Timeout); err != nil {
			return acme.Result{}, err
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, time.Unix(j.order.Deadline, 0))
		defer cancel()
	}
	result, err := acme.Finish(ctx, c, j.order.URL, csr)
	if result.P256CA {
		slog.Warn("p256_ca_in_chain", "job_id", j.id)
	}
	return result, err
}

func (e *Engine) validate(ctx context.Context, j *issuance, c *upstream.Client, urls []string, accountID int64, domainsInOrder map[string]bool) error {
	authorizations := acme.DNSAuthorizations(c, urls)
	pending, err := authorizations.Challenges(ctx)
	if err != nil {
		return err
	}
	var items []dns.Challenge
	for _, auth := range pending {
		if !domainsInOrder[strings.TrimPrefix(auth.Name, "*.")] {
			return dns.ErrDelegation
		}
		value, err := c.DNS01ChallengeRecord(auth.Challenge.Token)
		if err != nil {
			return err
		}
		items = append(items, dns.Challenge{Domain: auth.Name, Value: value})
	}
	cfg := e.Config.DNS
	var batch *dns.Batch
	if len(items) > 0 {
		batch, err = e.DNS.Deploy(ctx, accountID, items)
		if err != nil {
			return err
		}
		defer batch.Cleanup()
		if j.phase != "validating" || j.order.Deadline == 0 {
			if err := e.save(ctx, j, "preparing_dns", cfg.Timeout+2*cfg.PropagationDelay); err != nil {
				return err
			}
		}
		deadline := time.Unix(j.order.Deadline, 0)
		if err := batch.Wait(ctx, deadline, cfg.PropagationDelay, cfg.PollInterval); err != nil {
			if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
				batch.Diagnose(ctx, j.id, "precheck_timeout")
			}
			return err
		}
	}
	if err := e.save(ctx, j, "validating", cfg.Timeout); err != nil {
		return err
	}
	validation, cancel := context.WithDeadline(ctx, time.Unix(j.order.Deadline, 0))
	defer cancel()
	if err := acme.Confirm(validation, c, pending); err != nil {
		return err
	}
	err = authorizations.Wait(validation)
	if _, failed := errors.AsType[*acme.AuthorizationFailure](err); failed && batch != nil && ctx.Err() == nil {
		batch.Diagnose(ctx, j.id, "authorization_failed")
	}
	return err
}
