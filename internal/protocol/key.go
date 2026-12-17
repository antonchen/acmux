package protocol

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
)

// NewRequest generates a site key and CSR together for one issuance round.
func NewRequest(kind string, template *x509.CertificateRequest) (string, []byte, error) {
	var key crypto.Signer
	var err error
	switch kind {
	case "EC384":
		key, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	case "EC256":
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case "RSA2048":
		key, err = rsa.GenerateKey(rand.Reader, 2048)
	case "RSA4096":
		key, err = rsa.GenerateKey(rand.Reader, 4096)
	default:
		return "", nil, errors.New("unsupported key type")
	}
	if err != nil {
		return "", nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", nil, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, template, key)
	if err != nil {
		return "", nil, err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), csr, nil
}
