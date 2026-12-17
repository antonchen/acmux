package ip_test

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"acmux/internal/protocol"
	"acmux/internal/server/config"
	"acmux/internal/server/ip"
	"acmux/internal/server/store"
	"acmux/internal/server/workflow"
)

func TestOrderTimeoutPreservesRetryAfter(t *testing.T) {
	retry := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	ca := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", retry.Format(http.TimeFormat))
		w.WriteHeader(http.StatusRequestTimeout)
	}))
	defer ca.Close()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Errorf("close test database: %v", closeErr)
		}
	})
	key, der, err := protocol.NewRequest("EC256", &x509.CertificateRequest{IPAddresses: []net.IP{net.ParseIP("1.1.1.1")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO ca_accounts VALUES(1,'ca',json_object('alias','ca','url',?),'a@example.org',?,?)`, ca.URL, ca.URL+"/account", key); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{IPOrderTimeout: time.Minute}
	cfg.Scheduler.PerCAConcurrency = 1
	s := ip.New(t.Context(), workflow.New(db, cfg, nil))
	defer s.Close()

	csr := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})
	if _, err := s.Start(t.Context(), protocol.Request{ID: "test", Account: "ca", CSR: string(csr)}); err != nil {
		t.Fatal(err)
	}

	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("order did not finish")
		case <-tick.C:
			order, _, at, err := s.Snapshot("test")
			if err != nil {
				t.Fatal(err)
			}
			if order.Status == protocol.Ordering {
				continue
			}
			if order.Status != protocol.Failed || order.ErrorCode == nil {
				t.Fatalf("order = %+v, want failure with error code", order)
			}
			if *order.ErrorCode != "ca_error" || !at.Equal(retry) {
				t.Fatalf("error = %s, retry = %v, want ca_error at %v", *order.ErrorCode, at, retry)
			}
			return
		}
	}
}

func TestStartRejectsOrdersOutsidePublicIPScope(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
	service := ip.New(t.Context(), workflow.New(db, nil, nil))
	t.Cleanup(service.Close)

	for _, tc := range []struct {
		name string
		csr  x509.CertificateRequest
		want error
	}{
		{
			name: "non-public IP",
			csr:  x509.CertificateRequest{IPAddresses: []net.IP{net.ParseIP("10.0.0.1")}},
			want: ip.ErrInvalid,
		},
		{
			name: "DNS SAN alongside public IP",
			csr: x509.CertificateRequest{
				IPAddresses: []net.IP{net.ParseIP("1.1.1.1")},
				DNSNames:    []string{"example.org"},
			},
			want: ip.ErrInvalid,
		},
		{
			name: "public IP proceeds to account lookup",
			csr:  x509.CertificateRequest{IPAddresses: []net.IP{net.ParseIP("1.1.1.1")}},
			want: ip.ErrUnknown,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, der, err := protocol.NewRequest("EC256", &tc.csr)
			if err != nil {
				t.Fatal(err)
			}
			csr := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})

			_, err = service.Start(t.Context(), protocol.Request{ID: "request", Account: "ca", CSR: string(csr)})

			if !errors.Is(err, tc.want) {
				t.Fatalf("Start(%s) error = %v, want %v", tc.name, err, tc.want)
			}
		})
	}
}
