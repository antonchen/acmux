package client

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"acmux/internal/protocol"
)

func TestSyncReplacesExpiredPendingCertificate(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-2 * time.Hour), NotAfter: time.Now().Add(-time.Hour)}
	leaf.IPAddresses = []net.IP{net.ParseIP("1.1.1.1")}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	priv, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pending := filepath.Join(dir, ".pending", "old")
	if err := os.MkdirAll(pending, 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		chainFile:    pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		keyFile:      pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: priv}),
		"state.json": []byte(`{"Received":true,"Released":true}`),
	} {
		if err := os.WriteFile(filepath.Join(pending, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	requests := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req protocol.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		requests <- req.ID
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	cfg := Config{Timeout: time.Second, Certificates: []certificate{{Name: "site", Dir: dir, KeyType: "EC256", IPs: []netip.Addr{netip.MustParseAddr("1.1.1.1")}}}}
	cfg.Server.Endpoint = srv.URL

	runErr := cfg.Run(t.Context(), "sync", "site")

	select {
	case id := <-requests:
		if id == "" || id == "old" {
			t.Fatalf("new request ID = %q", id)
		}
	default:
		t.Fatalf("no replacement request: %v", runErr)
	}
}

func TestRunRestoresPreviousPairAfterInterruptedInstall(t *testing.T) {
	dir := t.TempDir()
	pending := filepath.Join(dir, ".pending", "request")
	if err := os.MkdirAll(pending, 0700); err != nil {
		t.Fatal(err)
	}
	state, marshalErr := json.Marshal(map[string]any{
		"Previous": map[string]bool{chainFile: true, keyFile: true},
		"Next":     time.Now().Add(time.Hour),
	})
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	for name, contents := range map[string]string{
		chainFile:                           "new chain",
		keyFile:                             "new key",
		".pending/request/state.json":       string(state),
		".pending/request/old-" + chainFile: "previous chain",
		".pending/request/old-" + keyFile:   "previous key",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &Config{Timeout: time.Minute, Certificates: []certificate{{Name: "site", Dir: dir}}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // Recovery should finish before the canceled order retry starts.

	err := cfg.Run(ctx, "sync", "site")

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want context.Canceled after recovery", err)
	}
	for file, want := range map[string]string{chainFile: "previous chain", keyFile: "previous key"} {
		got, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("restored %s = %q, want %q", file, got, want)
		}
	}
}
