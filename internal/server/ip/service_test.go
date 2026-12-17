package ip_test

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"path/filepath"
	"testing"

	"acmux/internal/protocol"
	"acmux/internal/server/ip"
	"acmux/internal/server/store"
	"acmux/internal/server/workflow"
)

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
