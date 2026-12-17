package artifact_test

import (
	"os"
	"path/filepath"
	"testing"

	"acmux/internal/server/artifact"
)

func TestLocalExportsKeepCAChainsSeparateAndRemoveOnlySelectedIssuer(t *testing.T) {
	root := t.TempDir()
	alpha := artifact.Pair{Name: "example.org", CA: "alpha", Chain: "alpha chain", Key: "alpha key"}
	beta := artifact.Pair{Name: "example.org", CA: "beta", Chain: "beta chain", Key: "beta key"}
	for _, pair := range []artifact.Pair{alpha, beta} {
		if err := pair.Local(root); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		ca    string
		chain string
		key   string
	}{{ca: "alpha", chain: "alpha chain", key: "alpha key"}, {ca: "beta", chain: "beta chain", key: "beta key"}} {
		for filename, want := range map[string]string{"fullchain.pem": tc.chain, "private.key": tc.key} {
			filePath := filepath.Join(root, tc.ca, "example.org", filename)
			got, err := os.ReadFile(filePath)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != want {
				t.Fatalf("%s %s content = %q, want %q", tc.ca, filename, got, want)
			}
			if filename == "private.key" {
				info, err := os.Stat(filePath)
				if err != nil {
					t.Fatal(err)
				}
				if got := info.Mode().Perm(); got != 0600 {
					t.Fatalf("%s private key mode = %#o, want %#o", tc.ca, got, 0600)
				}
			}
		}
	}
	if err := artifact.RemoveLocal(root, "alpha", "example.org"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "alpha", "example.org", "fullchain.pem")); !os.IsNotExist(err) {
		t.Fatalf("removed alpha chain stat error = %v, want not-exist", err)
	}
	if _, err := os.Stat(filepath.Join(root, "beta", "example.org", "fullchain.pem")); err != nil {
		t.Fatalf("beta chain after removing alpha: %v", err)
	}
}
