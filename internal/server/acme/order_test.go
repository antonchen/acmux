package acme_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	upstream "golang.org/x/crypto/acme"

	"acmux/internal/server/acme"
)

func TestFinishRejectsCertificateThatDoesNotMatchRequest(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const domain = "example.org"
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: []string{domain}}, key)
	if err != nil {
		t.Fatal(err)
	}
	csr, err := x509.ParseCertificateRequest(der)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, tc := range []struct {
		name   string
		domain string
		key    *ecdsa.PrivateKey
		match  bool
	}{
		{name: "matching certificate reaches trust verification", domain: domain, key: key, match: true},
		{name: "wrong public key", domain: domain, key: otherKey},
		{name: "wrong DNS name", domain: "other.example.org", key: key},
	} {
		t.Run(tc.name, func(t *testing.T) {
			leaf := &x509.Certificate{
				SerialNumber: big.NewInt(1),
				DNSNames:     []string{tc.domain},
				NotBefore:    now.Add(-time.Hour),
				NotAfter:     now.Add(time.Hour),
			}
			cert, certErr := x509.CreateCertificate(rand.Reader, leaf, leaf, &tc.key.PublicKey, tc.key)
			if certErr != nil {
				t.Fatal(certErr)
			}
			mux := http.NewServeMux()
			mux.HandleFunc("GET /directory", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Replay-Nonce", rand.Text())
				writeACMEResponse(t, w, map[string]string{"newOrder": "https://" + r.Host + "/new-order"})
			})
			mux.HandleFunc("POST /order", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Replay-Nonce", rand.Text())
				writeACMEResponse(t, w, map[string]string{"status": "valid", "certificate": "https://" + r.Host + "/certificate"})
			})
			mux.HandleFunc("POST /certificate", func(w http.ResponseWriter, _ *http.Request) {
				if encodeErr := pem.Encode(w, &pem.Block{Type: "CERTIFICATE", Bytes: cert}); encodeErr != nil {
					t.Error(encodeErr)
				}
			})
			server := httptest.NewTLSServer(mux)
			t.Cleanup(server.Close)
			client := &upstream.Client{
				Key:          key,
				KID:          upstream.KeyID(server.URL + "/account"),
				DirectoryURL: server.URL + "/directory",
				HTTPClient:   server.Client(),
			}

			got, finishErr := acme.Finish(t.Context(), client, server.URL+"/order", csr)

			if finishErr == nil || got != (acme.Result{}) {
				t.Fatalf("Finish returned a certificate result or no error, want rejection: %v", finishErr)
			}
			// The matching self-signed control reaches the trust check. A mismatch
			// must be rejected before reaching that check.
			if _, untrusted := errors.AsType[x509.UnknownAuthorityError](finishErr); untrusted != tc.match {
				t.Errorf("Finish error = %v, reached trust check = %t, want %t", finishErr, untrusted, tc.match)
			}
		})
	}
}

func writeACMEResponse(t *testing.T, w http.ResponseWriter, body map[string]string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(body); err != nil {
		t.Error(err)
	}
}
