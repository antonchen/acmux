package client

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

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
