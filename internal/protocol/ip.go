package protocol

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"encoding/asn1"
	"net/netip"
)

// KeyType returns the configured spelling of a supported public key.
func KeyType(public any) string {
	switch k := public.(type) {
	case *ecdsa.PublicKey:
		switch k.Curve {
		case elliptic.P384():
			return "EC384"
		case elliptic.P256():
			return "EC256"
		}
	case *rsa.PublicKey:
		switch k.N.BitLen() {
		case 2048:
			return "RSA2048"
		case 4096:
			return "RSA4096"
		}
	}
	return ""
}

var special = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("3fff::/20"),
	netip.MustParsePrefix("2001:2::/48"),
}

// PublicIP excludes private, shared, test and documentation addresses.
func PublicIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.Zone() != "" {
		return false
	}
	for _, prefix := range special {
		if prefix.Contains(addr) {
			return false
		}
	}
	return addr.Is4() || addr.As16()[0]>>5 == 1
}

// IPOnly checks the raw SAN because x509 ignores unsupported GeneralName tags.
func IPOnly(csr *x509.CertificateRequest) bool {
	if len(csr.IPAddresses) == 0 || csr.Subject.CommonName != "" {
		return false
	}
	for _, ext := range csr.Extensions {
		if !ext.Id.Equal(asn1.ObjectIdentifier{2, 5, 29, 17}) {
			continue
		}
		var names []asn1.RawValue
		rest, err := asn1.Unmarshal(ext.Value, &names)
		if err != nil || len(rest) != 0 || len(names) != len(csr.IPAddresses) {
			return false
		}
		for _, n := range names {
			if n.Class != asn1.ClassContextSpecific || n.Tag != 7 {
				return false
			}
		}
		return true
	}
	return false
}
