package dns

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/libdns/libdns"
)

// Challenge associates an authorization value with its configured account.
type Challenge struct {
	Domain string
	Value  string
}

// Service coordinates overlapping orders within one process.
type Service struct {
	DB        *sql.DB
	Resolvers []string
	connect   func(Account) (Provider, error)
	mu        sync.Mutex
	names     map[string]chan struct{}
	accounts  map[int64]int
}

// Edit runs an account mutation only when no provider operation is using it.
func (s *Service) Edit(id int64, change func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.accounts[id] > 0 {
		return ErrBusy
	}
	return change()
}

// EditReferences serializes a certificate edit with provider access. Only
// changes to an account currently in use conflict with a deployment.
func (s *Service) EditReferences(change func(func(int64) bool) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return change(func(id int64) bool { return s.accounts[id] > 0 })
}

// ErrBusy indicates that the account is in use by a DNS operation.
var ErrBusy = errors.New("DNS account in use")

type group struct {
	name, zone               string
	originals, values        []string
	existing, missing, added []libdns.Record
}

// Batch owns record locks and the exact values added by one deployment.
type Batch struct {
	service   *Service
	accountID int64
	provider  Provider
	groups    []*group
}

func (s *Service) plan(ctx context.Context, accountID int64, items []Challenge) (*Batch, error) {
	b := &Batch{service: s, accountID: accountID}
	groups := make(map[string]*group)
	resolved := make(map[string]string)
	for _, item := range items {
		original := "_acme-challenge." + strings.TrimPrefix(item.Domain, "*.") + "."
		name := resolved[original]
		if name == "" {
			var err error
			name, err = target(ctx, s.Resolvers[0], original)
			if err != nil {
				return nil, err
			}
			resolved[original] = name
		}
		g := groups[name]
		if g == nil {
			zone, err := zoneFor(ctx, s.Resolvers[0], name)
			if err != nil {
				return nil, err
			}
			g = &group{name: name, zone: zone}
			groups[name] = g
			b.groups = append(b.groups, g)
		}
		if !slices.Contains(g.originals, original) {
			g.originals = append(g.originals, original)
		}
		if !slices.Contains(g.values, item.Value) {
			g.values = append(g.values, item.Value)
		}
	}
	slices.SortFunc(b.groups, func(a, c *group) int { return strings.Compare(a.name, c.name) })
	return b, nil
}

func (s *Service) lock(ctx context.Context, name string) error {
	for {
		s.mu.Lock()
		if s.names == nil {
			s.names = make(map[string]chan struct{})
		}
		wait := s.names[name]
		if wait == nil {
			s.names[name] = make(chan struct{})
			s.mu.Unlock()
			return nil
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wait:
		}
	}
}

func (s *Service) unlock(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.names[name])
	delete(s.names, name)
}

func (s *Service) use(id int64, delta int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.accounts == nil {
		s.accounts = make(map[int64]int)
	}
	s.accounts[id] += delta
	if s.accounts[id] == 0 {
		delete(s.accounts, id)
	}
}

// Deploy reads every affected zone before writing any challenge.
// The caller must defer Cleanup until all authorizations finish.
func (s *Service) Deploy(ctx context.Context, accountID int64, items []Challenge) (*Batch, error) {
	b, err := s.plan(ctx, accountID, items)
	if err != nil {
		return nil, err
	}
	for i, g := range b.groups {
		if err := s.lock(ctx, g.name); err != nil {
			for _, locked := range b.groups[:i] {
				s.unlock(locked.name)
			}
			return nil, err
		}
	}
	if err := b.write(ctx); err != nil {
		b.Cleanup()
		return nil, err
	}
	return b, nil
}

func (b *Batch) write(ctx context.Context) error {
	s := b.service
	connect := s.connect
	if connect == nil {
		connect = Account.Connect
	}
	s.use(b.accountID, 1)
	defer s.use(b.accountID, -1)
	var a Account
	var raw string
	if err := s.DB.QueryRowContext(ctx, "SELECT provider,credentials FROM dns_accounts WHERE id=?", b.accountID).Scan(&a.Provider, &raw); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(raw), &a.Credentials); err != nil {
		return err
	}
	p, err := connect(a)
	if err != nil {
		return err
	}
	b.provider = p
	for _, g := range b.groups {
		if err := g.read(ctx, p); err != nil {
			return err
		}
	}
	for _, g := range b.groups {
		if err := g.write(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

func (g *group) read(ctx context.Context, provider Provider) error {
	records, err := provider.GetRecords(ctx, g.zone)
	if err != nil {
		return err
	}
	relative := libdns.RelativeName(g.name, g.zone)
	present := map[string]bool{}
	for _, record := range records {
		rr := record.RR()
		if rr.Type == "TXT" && strings.EqualFold(rr.Name, relative) {
			g.existing = append(g.existing, record)
			present[rr.Data] = true
		}
	}
	for _, value := range g.values {
		if !present[value] {
			g.missing = append(g.missing, libdns.TXT{Name: relative, Text: value})
		}
	}
	return nil
}

func (g *group) write(ctx context.Context, provider Provider) error {
	if len(g.missing) == 0 {
		return nil
	}
	setter, ok := provider.(libdns.RecordSetter)
	if ok && supportsRecordSets(provider) {
		records, err := setter.SetRecords(ctx, g.zone, slices.Concat(g.existing, g.missing))
		if err == nil {
			g.added = g.missing
			return nil
		}
		for _, record := range records {
			rr := record.RR()
			if slices.ContainsFunc(g.missing, func(m libdns.Record) bool { return m.RR().Data == rr.Data }) {
				g.added = append(g.added, record)
			}
		}
		if !errors.Is(err, errors.ErrUnsupported) || len(g.added) > 0 {
			return err
		}
	}
	for _, missing := range g.missing {
		records, err := provider.AppendRecords(ctx, g.zone, []libdns.Record{missing})
		// Keep provider-assigned IDs for value-specific deletion.
		if len(records) > 0 {
			g.added = append(g.added, records...)
		} else if err == nil {
			g.added = append(g.added, missing)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Cleanup removes only confirmed additions and releases the ordered name locks.
func (b *Batch) Cleanup() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, g := range b.groups {
		if len(g.added) > 0 {
			b.service.use(b.accountID, 1)
			_, err := b.provider.DeleteRecords(ctx, g.zone, g.added)
			b.service.use(b.accountID, -1)
			if err != nil {
				slog.Warn("DNS cleanup failed", "zone", g.zone, "name", g.name)
			}
		}
		b.service.unlock(g.name)
	}
}
