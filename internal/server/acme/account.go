// Package acme handles account registration and individual CA operations.
package acme

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	upstream "golang.org/x/crypto/acme"
)

// Binding contains external account binding credentials used during registration.
type Binding struct {
	KID     string `json:"kid"`
	HMACKey string `json:"hmac_key"`
}

// ErrBinding indicates missing or malformed binding material.
var ErrBinding = errors.New("invalid external account binding")

// SSLComECCDirectory returns the alternate directory for the built-in SSL.com CA.
func SSLComECCDirectory(alias, primary string) string {
	if alias == "sslcom" && primary == "https://acme.ssl.com/sslcom-dv-rsa" {
		return "https://acme.ssl.com/sslcom-dv-ecc"
	}
	return ""
}

// EABMode reports how registration obtains external account binding for alias.
func EABMode(alias string) string {
	switch alias {
	case "actalis", "google", "google_test", "sslcom":
		return "required"
	case "zerossl":
		return "auto"
	default:
		return "optional"
	}
}

// Account is the signing identity stored after registration.
type Account struct {
	URL        string
	PrivateKey string
}

type retryAfterKey struct{}

type authorizationTransport struct{ http.RoundTripper }

func (t authorizationTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := t.RoundTripper.RoundTrip(req)
	// GetAuthorization discards the response headers. Keep the hint request-local.
	if hint, ok := req.Context().Value(retryAfterKey{}).(*string); ok && err == nil && req.Method == http.MethodPost && res.StatusCode == http.StatusOK {
		*hint = res.Header.Get("Retry-After")
	}
	return res, err
}

func client(directory string, key crypto.Signer) *upstream.Client {
	return &upstream.Client{DirectoryURL: directory, Key: key, HTTPClient: &http.Client{
		Timeout: 30 * time.Second, Transport: authorizationTransport{http.DefaultTransport},
	},
		RetryBackoff: func(n int, _ *http.Request, res *http.Response) time.Duration {
			// A stale nonce can be retried without consuming a business attempt.
			if res != nil && res.StatusCode == 400 && n == 1 {
				return time.Millisecond
			}
			return 0
		}}
}

// Client restores a registered account without registering it again.
func (a Account) Client(directory string) (*upstream.Client, error) {
	block, _ := pem.Decode([]byte(a.PrivateKey))
	if block == nil {
		return nil, errors.New("missing account key")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return nil, errors.New("unsupported account key")
	}
	c := client(directory, signer)
	c.KID = upstream.KeyID(a.URL)
	return c, nil
}

// Register creates a fresh account key and never persists the binding.
func Register(ctx context.Context, alias, directory, email string, b *Binding) (Account, error) {
	if b == nil {
		switch EABMode(alias) {
		case "required":
			return Account{}, ErrBinding
		case "auto":
			var err error
			b, err = zeroSSL(ctx, email)
			if err != nil {
				return Account{}, err
			}
		}
	}
	account := &upstream.Account{Contact: []string{"mailto:" + email}}
	if b != nil {
		raw, err := base64.RawURLEncoding.Strict().DecodeString(b.HMACKey)
		if err != nil || len(raw) == 0 || strings.TrimSpace(b.KID) == "" || strings.ContainsAny(b.HMACKey, "\r\n") {
			return Account{}, ErrBinding
		}
		account.ExternalAccountBinding = &upstream.ExternalAccountBinding{KID: b.KID, Key: raw}
	}
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return Account{}, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return Account{}, err
	}
	registered, err := client(directory, key).Register(ctx, account, upstream.AcceptTOS)
	if err != nil {
		return Account{}, err
	}
	if registered.URI == "" {
		return Account{}, errors.New("registration missing account URL")
	}
	return Account{URL: registered.URI, PrivateKey: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))}, nil
}

func zeroSSL(ctx context.Context, email string) (*Binding, error) {
	form := url.Values{"email": {email}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.zerossl.com/acme/eab-credentials-email", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var data struct {
		Success bool   `json:"success"`
		KID     string `json:"eab_kid"`
		Key     string `json:"eab_hmac_key"`
	}
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&data) != nil || !data.Success || data.KID == "" || data.Key == "" {
		return nil, errors.New("ZeroSSL binding request failed")
	}
	return &Binding{KID: data.KID, HMACKey: data.Key}, nil
}
