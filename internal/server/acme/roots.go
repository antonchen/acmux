package acme

import (
	"crypto/x509"
	_ "embed"
)

const letsEncryptStaging = "https://acme-staging-v02.api.letsencrypt.org/directory"
const googleStaging = "https://dv.acme-v02.test-api.pki.goog/directory"

// The official staging roots are only used to verify issued staging certificates.
// https://letsencrypt.org/docs/staging-environment/#root-cas
//
//go:embed letsencrypt-staging-roots.pem
var letsEncryptStagingPEM []byte

//go:embed google-staging-roots.pem
var googleStagingPEM []byte

// Test GTS Root R1 is served separately from Google's published test root bundle.
// https://i.pki.goog/test/testr1.crt
//
//go:embed google-staging-root-r1.pem
var googleStagingR1PEM []byte

func rootsForDirectory(directory string) *x509.CertPool {
	roots := x509.NewCertPool()
	switch directory {
	case letsEncryptStaging:
		roots.AppendCertsFromPEM(letsEncryptStagingPEM)
	case googleStaging:
		roots.AppendCertsFromPEM(googleStagingPEM)
		roots.AppendCertsFromPEM(googleStagingR1PEM)
	default:
		return nil
	}
	return roots
}
