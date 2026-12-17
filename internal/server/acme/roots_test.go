package acme

import (
	"crypto/x509"
	"testing"
)

func TestStagingRootsApplyOnlyToOfficialStagingDirectory(t *testing.T) {
	for _, tc := range []struct {
		directory string
		bundles   [][]byte
	}{
		{letsEncryptStaging, [][]byte{letsEncryptStagingPEM}},
		{googleStaging, [][]byte{googleStagingPEM, googleStagingR1PEM}},
		{"https://acme-v02.api.letsencrypt.org/directory", nil},
		{"https://dv.acme-v02.api.pki.goog/directory", nil},
		{"https://ca.example/directory", nil},
	} {
		got := rootsForDirectory(tc.directory)
		if tc.bundles == nil {
			if got != nil {
				t.Errorf("expected system roots for %s", tc.directory)
			}
			continue
		}
		want := x509.NewCertPool()
		for _, bundle := range tc.bundles {
			if !want.AppendCertsFromPEM(bundle) {
				t.Fatalf("no staging roots parsed for %s", tc.directory)
			}
		}
		if !want.Equal(got) {
			t.Errorf("unexpected staging roots for %s", tc.directory)
		}
	}
}
