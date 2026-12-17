package api_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"acmux/internal/server/api"
	"acmux/internal/server/artifact"
	"acmux/internal/server/dns"
	"acmux/internal/server/store"
)

type previewResponse struct {
	store.CertificatePreview

	AddedDomains []string `json:"added_domains"`
}

func certificateRequest(t *testing.T, server *api.Server, method, path string, payload any, status int) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+server.Config.APIToken)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, req)
	if response.Code != status {
		t.Fatalf("%s %s = %d, want %d, body = %s", method, path, response.Code, status, response.Body)
	}
	return response
}

func readPreview(t *testing.T, response *httptest.ResponseRecorder) previewResponse {
	t.Helper()
	var preview previewResponse
	if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	return preview
}

func TestPreviewCreateNormalizesWithoutWritingAndMatchesCreate(t *testing.T) {
	server, _ := newTestServer(t)
	dnsID, accounts := seedAccounts(t, server.DB, "alpha", "beta")
	input := map[string]any{
		"domains":        []string{"*.Z.example.org.", "*.a.example.org", "z.example.org"},
		"dns_account_id": dnsID, "ca_account_ids": accounts, "storage_ids": []int64{1},
	}
	draft := map[string]any{"cert": input}

	preview := readPreview(t, certificateRequest(t, server, http.MethodPost, "/v1/certs/preview", draft, http.StatusOK))
	var rows int
	if err := server.DB.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM certs)
 +(SELECT count(*) FROM issuers)+(SELECT count(*) FROM jobs)`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("configuration/issuer/task row count after preview = %d, %v, want 0", rows, err)
	}
	if preview.Cert.Name != "z.example.org" || !slices.Equal(preview.AddedDomains, []string{"a.example.org"}) {
		t.Fatalf("preview name/added domains = %q/%v, want z.example.org/[a.example.org]", preview.Cert.Name, preview.AddedDomains)
	}
	for _, change := range preview.Changes {
		if change.Instance != "add" || change.IssuerID != nil || change.Issue != "queue" ||
			change.Publish != "after_issue" || !slices.Equal(change.StorageIDs, []int64{1}) {
			t.Fatalf("preview change = %+v, want a new CA with issue scheduled for edge", change)
		}
	}
	var saved struct {
		store.Certificate

		Issuers []struct {
			CA      string  `json:"ca"`
			TaskIDs []int64 `json:"task_ids"`
		} `json:"issuers"`
	}
	response := certificateRequest(t, server, http.MethodPost, "/v1/certs", input, http.StatusCreated)
	if err := json.Unmarshal(response.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Name != preview.Cert.Name || !slices.Equal(saved.Domains, preview.Cert.Domains) ||
		len(saved.Issuers) != 2 || len(preview.Changes) != len(saved.Issuers) {
		t.Fatalf("created certificate = %+v, preview = %+v", saved, preview)
	}
	for i, issuer := range saved.Issuers {
		if issuer.CA != preview.Changes[i].CA || len(issuer.TaskIDs) != 1 {
			t.Fatalf("created issuer = %+v, preview change = %+v", issuer, preview.Changes[i])
		}
	}
	certificateRequest(t, server, http.MethodPost, "/v1/certs/preview", draft, http.StatusConflict)
	certificateRequest(t, server, http.MethodPost, "/v1/certs", input, http.StatusConflict)
}

func TestReplaceRevalidatesPreviewWhenClaimWinsAndAllowsStandaloneClose(t *testing.T) {
	server, _ := newTestServer(t)
	server.DNS = new(dns.Service)
	dnsID, accounts := seedAccounts(t, server.DB, "alpha")
	id, _ := createTestCertificate(t, server.DB, "site", dnsID, accounts, nil, true)
	input := store.Certificate{Name: "site", Domains: []string{"example.org"}, DNSAccountID: dnsID,
		CAAccountIDs: accounts, KeyType: "EC256", Enabled: false}
	target := fmt.Sprintf("/v1/certs/%d", id)
	draft := map[string]any{"cert_id": id, "cert": input}
	preview := readPreview(t, certificateRequest(t, server, http.MethodPost, "/v1/certs/preview", draft, http.StatusOK))
	if change := preview.Changes[0]; change.Issue != "manual" || !slices.Equal(change.CancelledTasks, []string{"issue"}) {
		t.Fatalf("preview = %+v, want cancellation of unclaimed issue", change)
	}
	if _, err := server.DB.ExecContext(t.Context(), `UPDATE jobs SET status='running',phase='finalizing',attempts=1,next_run_at=NULL,
 work='{"order":{"url":"https://ca.example/order"}}' WHERE kind='issue'`); err != nil {
		t.Fatal(err)
	}

	certificateRequest(t, server, http.MethodPut, target, input, http.StatusConflict)
	var enabled bool
	var keyType string
	if err := server.DB.QueryRowContext(t.Context(), "SELECT enabled,key_type FROM certs WHERE id=?", id).Scan(&enabled, &keyType); err != nil || !enabled || keyType != "EC384" {
		t.Fatalf("enabled/key after conflict = %t/%q, %v, want true/EC384", enabled, keyType, err)
	}
	input.KeyType = "EC384"
	draft["cert"] = input
	preview = readPreview(t, certificateRequest(t, server, http.MethodPost, "/v1/certs/preview", draft, http.StatusOK))
	if change := preview.Changes[0]; change.Publish != "after_issue" || !slices.Equal(change.ContinuingTasks, []string{"issue"}) {
		t.Fatalf("close preview = %+v, want the running issue to continue and publish", change)
	}
	certificateRequest(t, server, http.MethodPut, target, input, http.StatusOK)
	var preserved bool
	if err := server.DB.QueryRowContext(t.Context(), `SELECT NOT c.enabled AND j.status='running' AND j.phase='finalizing'
 AND j.attempts=1 AND json_extract(j.work,'$.order.url')='https://ca.example/order'
 FROM certs c JOIN issuers i ON i.cert_id=c.id JOIN jobs j ON j.issuer_id=i.id WHERE c.id=? AND j.kind='issue'`, id).
		Scan(&preserved); err != nil || !preserved {
		t.Fatalf("standalone close preserved claimed order = %t, %v", preserved, err)
	}
}

func TestPreviewAndReplaceDisabledRenameRequiresManualPublish(t *testing.T) {
	server, cfg := newTestServer(t)
	server.DNS = new(dns.Service)
	dnsID, accounts := seedAccounts(t, server.DB, "alpha")
	id, issuers := createTestCertificate(t, server.DB, "site", dnsID, accounts, []int64{1}, false)
	giveIssuerCertificate(t, server.DB, issuers[0])
	if err := (artifact.Pair{Name: "site", CA: "alpha", Chain: "chain", Key: "key"}).Local(cfg.LocalStorage); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(cfg.LocalStorage, "alpha", "site", "fullchain.pem")
	if _, err := server.DB.ExecContext(t.Context(), `UPDATE jobs SET status='succeeded',
 results='{"1":{"status":"succeeded","not_before":100,"not_after":200,"encryption":"age"}}' WHERE kind='publish'`); err != nil {
		t.Fatal(err)
	}
	input := store.Certificate{Name: "renamed", Domains: []string{"example.org"}, DNSAccountID: dnsID,
		CAAccountIDs: accounts, KeyType: "EC384", StorageIDs: []int64{1, 2}}

	response := certificateRequest(t, server, http.MethodPost, "/v1/certs/preview", map[string]any{"cert_id": id, "cert": input}, http.StatusOK)
	preview := readPreview(t, response)
	if change := preview.Changes[0]; change.Publish != "manual" || change.RemoveLocalName != "site" || change.WriteLocalName != "renamed" ||
		!slices.Equal(change.StorageIDs, []int64{1, 2}) {
		t.Fatalf("rename preview = %+v, want old path removed and both new targets manual", change)
	}
	if data, err := os.ReadFile(local); err != nil || string(data) != "chain" {
		t.Fatalf("old file after preview = %q, %v, want chain", data, err)
	}
	var existing bool
	if err := server.DB.QueryRowContext(t.Context(), `SELECT name='site' AND json_extract(j.results,'$."1".status')='succeeded'
 FROM certs c JOIN issuers i ON i.cert_id=c.id JOIN jobs j ON j.issuer_id=i.id WHERE c.id=? AND j.kind='publish'`, id).
		Scan(&existing); err != nil || !existing {
		t.Fatalf("old name and publish result after preview = %t, %v", existing, err)
	}

	certificateRequest(t, server, http.MethodPut, fmt.Sprintf("/v1/certs/%d", id), input, http.StatusOK)
	if _, err := os.Stat(local); !os.IsNotExist(err) {
		t.Fatalf("old file after rename = %v, want file removed", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.LocalStorage, "alpha", "renamed", "fullchain.pem")); !os.IsNotExist(err) {
		t.Fatalf("renamed file on disabled certificate = %v, want file missing before manual publication", err)
	}
	var idle bool
	if err := server.DB.QueryRowContext(t.Context(), `SELECT status='idle' AND work IS NULL AND results='{}'
 FROM jobs WHERE kind='publish'`).Scan(&idle); err != nil || !idle {
		t.Fatalf("new path starts without work or old-path history = %t, %v", idle, err)
	}
}

func TestReplaceEnabledRenameWritesLocalWithoutCreatingUploadWork(t *testing.T) {
	server, cfg := newTestServer(t)
	server.DNS = new(dns.Service)
	dnsID, accounts := seedAccounts(t, server.DB, "alpha")
	id, issuers := createTestCertificate(t, server.DB, "site", dnsID, accounts, nil, true)
	giveIssuerCertificate(t, server.DB, issuers[0])
	if _, err := server.DB.ExecContext(t.Context(), "UPDATE jobs SET status='succeeded',next_run_at=NULL WHERE kind='issue'"); err != nil {
		t.Fatal(err)
	}
	if err := (artifact.Pair{Name: "site", CA: "alpha", Chain: "chain", Key: "key"}).Local(cfg.LocalStorage); err != nil {
		t.Fatal(err)
	}
	input := store.Certificate{Name: "renamed", Domains: []string{"example.org"}, DNSAccountID: dnsID,
		CAAccountIDs: accounts, KeyType: "EC384", Enabled: true}

	certificateRequest(t, server, http.MethodPut, fmt.Sprintf("/v1/certs/%d", id), input, http.StatusOK)

	if _, err := os.Stat(filepath.Join(cfg.LocalStorage, "alpha", "site", "fullchain.pem")); !os.IsNotExist(err) {
		t.Fatalf("old path after rename = %v, want removal", err)
	}
	for file, want := range map[string]string{"fullchain.pem": "chain", "private.key": "key"} {
		data, err := os.ReadFile(filepath.Join(cfg.LocalStorage, "alpha", "renamed", file))
		if err != nil || string(data) != want {
			t.Errorf("renamed %s = %q, %v, want %q", file, data, err, want)
		}
	}
	var status string
	var work *string
	if err := server.DB.QueryRowContext(t.Context(), "SELECT status,work FROM jobs WHERE issuer_id=? AND kind='publish'",
		issuers[0]).Scan(&status, &work); err != nil {
		t.Fatal(err)
	}
	if status != "idle" || work != nil {
		t.Fatalf("upload job after rename = %q/%v, want idle without work", status, work)
	}
}
