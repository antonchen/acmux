package webhook

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"acmux/internal/server/config"
)

func TestWebhookRendersOnlyConfiguredFields(t *testing.T) {
	t.Setenv("ACMUX_API_TOKEN", rand.Text())
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	const input = `webhook:
  url: https://example.org/alerts
  body:
    chat_id: "00123"
    items: [{text: '{{.Name}}: {{.Event}}'}, 42, false, null, ""]
`
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path, dir)
	if err != nil {
		t.Fatal(err)
	}

	requests := make(chan map[string]any, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&body) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests <- body
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	cfg.Webhook.URL = server.URL
	client, err := New(cfg.Webhook)
	if err != nil {
		t.Fatal(err)
	}
	client.httpClient.Transport = server.Client().Transport

	a := Alert{Name: "a\"b\nc", Event: "expired"}
	if err := client.Send(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	close(requests)
	got := <-requests
	want := map[string]any{
		"chat_id": "00123",
		"items":   []any{map[string]any{"text": a.Name + ": expired"}, float64(42), false, nil, ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("payload = %#v, want %#v", got, want)
	}
}
