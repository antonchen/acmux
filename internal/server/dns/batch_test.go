package dns

import (
	"context"
	"net"
	"path/filepath"
	"slices"
	"testing"

	"github.com/libdns/libdns"
	wire "github.com/miekg/dns"

	"acmux/internal/server/store"
)

func TestCleanupPreservesExistingChallengeValues(t *testing.T) {
	db, openErr := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if openErr != nil {
		t.Fatal(openErr)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := db.ExecContext(t.Context(), "INSERT INTO dns_accounts VALUES (1,'dns','route53','{}')"); err != nil {
		t.Fatal(err)
	}
	provider := &challengeRecords{records: []libdns.Record{
		libdns.TXT{Name: "_acme-challenge", Text: "existing"},
	}}
	service := &Service{
		DB:        db,
		Resolvers: []string{challengeResolver(t)},
		connect:   func(Account) (Provider, error) { return provider, nil },
	}

	batch, err := service.Deploy(t.Context(), 1, []Challenge{
		{Domain: "example.org", Value: "existing"},
		{Domain: "*.example.org", Value: "new"},
	})
	if err != nil {
		t.Fatal(err)
	}
	deployed := provider.values()
	batch.Cleanup()

	if want := []string{"existing", "new"}; !slices.Equal(deployed, want) {
		t.Errorf("TXT values after Deploy = %q, want %q", deployed, want)
	}
	if got, want := provider.values(), []string{"existing"}; !slices.Equal(got, want) {
		t.Errorf("TXT values after Cleanup = %q, want %q", got, want)
	}
}

func challengeResolver(t *testing.T) string {
	t.Helper()
	var listen net.ListenConfig
	conn, err := listen.ListenPacket(t.Context(), "udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := conn.LocalAddr().String()
	started := make(chan struct{})
	done := make(chan error, 1)
	server := &wire.Server{
		PacketConn:        conn,
		NotifyStartedFunc: func() { close(started) },
		Handler: wire.HandlerFunc(func(w wire.ResponseWriter, req *wire.Msg) {
			msg := new(wire.Msg).SetReply(req)
			if q := req.Question[0]; q.Name == "example.org." && q.Qtype == wire.TypeSOA {
				msg.Answer = []wire.RR{&wire.SOA{
					Hdr:  wire.RR_Header{Name: q.Name, Rrtype: wire.TypeSOA, Class: wire.ClassINET},
					Ns:   "ns.example.org.",
					Mbox: "hostmaster.example.org.",
				}}
			}
			if writeErr := w.WriteMsg(msg); writeErr != nil {
				t.Error(writeErr)
			}
		}),
	}
	go func() { done <- server.ActivateAndServe() }()
	select {
	case <-started:
	case startErr := <-done:
		t.Fatal(startErr)
	}
	t.Cleanup(func() {
		if stopErr := server.Shutdown(); stopErr != nil {
			t.Error(stopErr)
		}
		if serveErr := <-done; serveErr != nil {
			t.Error(serveErr)
		}
	})
	return addr
}

type challengeRecords struct {
	records []libdns.Record
}

func (p *challengeRecords) GetRecords(context.Context, string) ([]libdns.Record, error) {
	return slices.Clone(p.records), nil
}

func (p *challengeRecords) AppendRecords(_ context.Context, _ string, records []libdns.Record) ([]libdns.Record, error) {
	p.records = append(p.records, records...)
	return records, nil
}

func (p *challengeRecords) SetRecords(_ context.Context, _ string, records []libdns.Record) ([]libdns.Record, error) {
	p.records = slices.Clone(records)
	return records, nil
}

func (p *challengeRecords) DeleteRecords(_ context.Context, _ string, records []libdns.Record) ([]libdns.Record, error) {
	p.records = slices.DeleteFunc(p.records, func(record libdns.Record) bool {
		return slices.ContainsFunc(records, func(other libdns.Record) bool { return other.RR() == record.RR() })
	})
	return records, nil
}

func (p *challengeRecords) values() []string {
	values := make([]string, 0, len(p.records))
	for _, record := range p.records {
		values = append(values, record.RR().Data)
	}
	slices.Sort(values)
	return values
}
