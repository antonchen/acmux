package acme

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	upstream "golang.org/x/crypto/acme"
)

// PermanentRejection distinguishes CA rejections from timeouts and rate limits.
func PermanentRejection(status int) bool {
	return status >= 400 && status < 500 && status != http.StatusRequestTimeout && status != http.StatusTooManyRequests
}

// OpenOrder resumes an existing order or requests one under the selected CA profile.
func OpenOrder(ctx context.Context, c *upstream.Client, uri, profile string, ids []upstream.AuthzID) (*upstream.Order, error) {
	if uri != "" {
		return c.GetOrder(ctx, uri)
	}
	var opts []upstream.OrderOption
	if profile != "" {
		opts = append(opts, upstream.WithOrderIssuanceProfile(upstream.ProfileName(profile)))
	}
	return c.AuthorizeOrder(ctx, ids, opts...)
}

// Result contains the verified chain and its actual validity interval.
type Result struct {
	Chain     string
	NotBefore int64
	NotAfter  int64
	P256CA    bool
}

// Finish only submits the original CSR when the CA reports a ready order.
// The caller supplies a context bounded by the persisted stage deadline.
func Finish(ctx context.Context, c *upstream.Client, uri string, csr *x509.CertificateRequest) (Result, error) {
	roots := rootsForDirectory(c.DirectoryURL)
	for {
		order, err := c.GetOrder(ctx, uri)
		if err != nil {
			return Result{}, err
		}
		var chain [][]byte
		var certURL string
		switch order.Status {
		case upstream.StatusValid:
			certURL = order.CertURL
			chain, err = c.FetchCert(ctx, certURL, true)
		case upstream.StatusReady:
			chain, certURL, err = c.CreateCertFromOrder(ctx, order, csr.Raw, true)
		case upstream.StatusPending, upstream.StatusProcessing:
			select {
			case <-ctx.Done():
				return Result{}, ctx.Err()
			case <-time.After(2 * time.Second):
				continue
			}
		default:
			return Result{}, errors.New("invalid CA order")
		}
		if err != nil {
			return Result{}, err
		}
		result, err := verify(chain, csr, roots)
		if err != nil || !result.P256CA {
			return result, err
		}
		alternatives, err := c.ListCertAlternates(ctx, certURL)
		if err != nil {
			return result, nil
		}
		for _, link := range alternatives {
			alt, err := c.FetchCert(ctx, link, true)
			if err != nil {
				continue
			}
			if candidate, err := verify(alt, csr, roots); err == nil && !candidate.P256CA {
				return candidate, nil
			}
		}
		return result, nil
	}
}

func verify(chain [][]byte, csr *x509.CertificateRequest, roots *x509.CertPool) (Result, error) {
	if len(chain) == 0 {
		return Result{}, errors.New("empty certificate chain")
	}
	var leaf *x509.Certificate
	intermediates := x509.NewCertPool()
	var data []byte
	for i, der := range chain {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return Result{}, err
		}
		if i == 0 {
			leaf = cert
		} else {
			intermediates.AddCert(cert)
		}
		data = append(data, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}
	if !matches(leaf, csr) {
		return Result{}, errors.New("certificate identifier or key mismatch")
	}
	paths, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates})
	if err != nil {
		return Result{}, err
	}
	result := Result{Chain: string(data), NotBefore: leaf.NotBefore.Unix(), NotAfter: leaf.NotAfter.Unix(), P256CA: true}
	for _, path := range paths {
		if !hasP256(path[1:]) {
			result.P256CA = false
			break
		}
	}
	return result, nil
}

func hasP256(path []*x509.Certificate) bool {
	for _, cert := range path {
		if key, ok := cert.PublicKey.(*ecdsa.PublicKey); ok && key.Curve == elliptic.P256() {
			return true
		}
	}
	return false
}

func matches(leaf *x509.Certificate, csr *x509.CertificateRequest) bool {
	if !bytes.Equal(leaf.RawSubjectPublicKeyInfo, csr.RawSubjectPublicKeyInfo) || len(leaf.EmailAddresses) > 0 || len(leaf.URIs) > 0 {
		return false
	}
	names := func(dns []string, ips []net.IP) []string {
		values := make([]string, 0, len(dns)+len(ips))
		for _, v := range dns {
			values = append(values, "dns:"+strings.ToLower(v))
		}
		for _, v := range ips {
			values = append(values, "ip:"+v.String())
		}
		slices.Sort(values)
		return values
	}
	return slices.Equal(names(leaf.DNSNames, leaf.IPAddresses), names(csr.DNSNames, csr.IPAddresses))
}
