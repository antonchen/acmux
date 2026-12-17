package api_test

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"acmux/internal/server/api"
	"acmux/internal/server/config"
	"acmux/internal/server/dns"
)

func readResponse(t *testing.T, handler http.Handler, token, path string, wantStatus int) []byte {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != wantStatus {
		t.Fatalf("GET %s status = %d, want %d; body = %s", path, response.Code, wantStatus, response.Body)
	}
	return response.Body.Bytes()
}

func readJSON[T any](t *testing.T, handler http.Handler, token, path string) T {
	t.Helper()
	var result T
	if err := json.Unmarshal(readResponse(t, handler, token, path, http.StatusOK), &result); err != nil {
		t.Fatalf("decode GET %s: %v", path, err)
	}
	return result
}

type readPage[T any] struct {
	Items    []T `json:"items"`
	Total    int `json:"total"`
	Page     int `json:"page"`
	PageSize int `json:"page_size"`
}

func TestCertificateOverviewAndFiltersAgree(t *testing.T) {
	server, cfg := newTestServer(t)
	cfg.Renewal.BeforeDays, cfg.Renewal.ForceDays = 30, 7
	dnsID, caIDs := seedAccounts(t, server.DB, "alpha", "beta")
	certID, issuerIDs := createTestCertificate(t, server.DB, "site", dnsID, caIDs, []int64{1}, false)
	otherID, otherIssuers := createTestCertificate(t, server.DB, "other", dnsID, caIDs, nil, true)
	createTestCertificate(t, server.DB, "unused", dnsID, caIDs[:1], nil, false)
	now := time.Now().UTC()
	expires := now.Add(12 * time.Hour).Unix()
	for _, validity := range []struct {
		issuerID   int64
		start, end time.Time
	}{
		{issuerID: issuerIDs[0], start: now.AddDate(0, 0, -10), end: time.Unix(expires, 0)},
		{issuerID: issuerIDs[1], start: now.AddDate(0, 0, -30), end: now.AddDate(0, 0, 100)},
		{issuerID: otherIssuers[0], start: now.AddDate(0, 0, -10), end: now.Add(-12 * time.Hour)},
		{issuerID: otherIssuers[1], start: now.Add(12 * time.Hour), end: now.AddDate(0, 0, 2)},
	} {
		if _, err := server.DB.ExecContext(t.Context(), `UPDATE issuers SET fullchain_pem='chain',private_key_pem='key',
 not_before=?,not_after=? WHERE id=?`, validity.start.Unix(), validity.end.Unix(), validity.issuerID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := server.DB.ExecContext(t.Context(), `UPDATE jobs SET status='failed' WHERE issuer_id=? AND kind='issue'`, issuerIDs[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := server.DB.ExecContext(t.Context(), `UPDATE jobs SET results=CASE issuer_id
 WHEN ? THEN '{"1":{"status":"failed"}}'
 WHEN ? THEN '{"1":{"status":"failed"}}'
 ELSE '{"2":{"status":"failed"}}' END WHERE kind='publish' AND issuer_id IN (?,?,?)`,
		issuerIDs[0], issuerIDs[1], issuerIDs[0], issuerIDs[1], otherIssuers[0]); err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()

	counts := readJSON[map[string]int](t, handler, cfg.APIToken, "/v1/overview")
	if want := (map[string]int{"total": 3, "expiring": 1, "issue_failed": 1, "publish_error": 1}); !maps.Equal(counts, want) {
		t.Fatalf("overview = %v, want %v", counts, want)
	}
	type item struct {
		ID      int64   `json:"id"`
		Issuers []any   `json:"issuers"`
		Matched []int64 `json:"matched_issuer_ids"`
	}
	for _, tc := range []struct {
		category string
		matched  []int64
	}{
		{category: "expiring", matched: issuerIDs[:1]},
		{category: "issue_failed", matched: issuerIDs[1:]},
		{category: "publish_error", matched: issuerIDs},
	} {
		path := "/v1/certs?attention=" + tc.category
		result := readJSON[readPage[item]](t, handler, cfg.APIToken, path)
		if result.Total != counts[tc.category] || len(result.Items) != 1 {
			t.Fatalf("%s total/items = %d/%d, want %d/1", path, result.Total, len(result.Items), counts[tc.category])
		}
		got := result.Items[0]
		if got.ID != certID || len(got.Issuers) != 2 || !slices.Equal(got.Matched, tc.matched) {
			t.Errorf("%s id/issuers/matched = %d/%d/%v, want %d/2/%v", path, got.ID, len(got.Issuers), got.Matched, certID, tc.matched)
		}
	}
	for _, path := range []string{
		"/v1/certs?attention=expiring&status=failed",
		"/v1/certs?ca=beta&enabled=false&attention=expiring",
		fmt.Sprintf("/v1/certs?expires_to=%d&name=site", expires),
		fmt.Sprintf("/v1/certs?expires_from=%d&expires_to=%d", expires, expires),
	} {
		result := readJSON[readPage[item]](t, handler, cfg.APIToken, path)
		if result.Total != 0 || result.Items == nil || len(result.Items) != 0 {
			t.Errorf("%s returned %+v, want zero total and empty items array", path, result)
		}
	}
	rangePath := fmt.Sprintf("/v1/certs?ca=alpha&expires_from=%d&expires_to=%d", expires, expires+1)
	ranged := readJSON[readPage[item]](t, handler, cfg.APIToken, rangePath)
	if ranged.Total != 1 || len(ranged.Items) != 1 || !slices.Equal(ranged.Items[0].Matched, issuerIDs[:1]) {
		t.Errorf("%s returned %+v, want site and its alpha issuer", rangePath, ranged)
	}
	for index, want := range []int64{otherID, certID} {
		path := fmt.Sprintf("/v1/certs?page=%d&page_size=1", index+1)
		page := readJSON[readPage[item]](t, handler, cfg.APIToken, path)
		if page.Total != 3 || page.Page != index+1 || page.PageSize != 1 || len(page.Items) != 1 ||
			page.Items[0].ID != want || page.Items[0].Matched != nil {
			t.Errorf("%s returned %+v, want total 3 and only certificate %d without matched IDs", path, page, want)
		}
	}
}

func TestPublishListPaginatesLocalAndAssociatedStorage(t *testing.T) {
	server, cfg := newTestServer(t)
	dnsID, caIDs := seedAccounts(t, server.DB, "alpha")
	certID, issuerIDs := createTestCertificate(t, server.DB, "site", dnsID, caIDs, []int64{1, 2}, false)
	createTestCertificate(t, server.DB, "unissued", dnsID, caIDs, nil, true)
	giveIssuerCertificate(t, server.DB, issuerIDs[0])
	if _, err := server.DB.ExecContext(t.Context(), "UPDATE storages SET name='renamed' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	_, err := server.DB.ExecContext(t.Context(), `UPDATE jobs SET results='{
 "1":{"status":"failed","not_before":100,"not_after":200,"encryption":"age"},
 "3":{"status":"failed"}}' WHERE issuer_id=? AND kind='publish'`, issuerIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()
	type item struct {
		CertID     int64  `json:"cert_id"`
		IssuerID   int64  `json:"issuer_id"`
		Name       string `json:"name"`
		StorageID  int64  `json:"storage_id"`
		Storage    string `json:"storage_name"`
		Status     string `json:"status"`
		NotAfter   int64  `json:"not_after"`
		Encryption string `json:"encryption"`
	}
	local := item{CertID: certID, IssuerID: issuerIDs[0], Name: "site", Storage: "local", NotAfter: 200}
	remote := item{certID, issuerIDs[0], "site", 1, "renamed", "failed", 200, "age"}
	idle := item{certID, issuerIDs[0], "site", 2, "backup", "idle", 0, ""}
	for _, tc := range []struct {
		query string
		want  item
	}{
		{query: "storage_id=0", want: local},
		{query: "storage_id=1", want: remote},
		{query: "storage_id=2&status=idle", want: idle},
		{query: "status=failed", want: remote},
	} {
		path := "/v1/publish?" + tc.query
		result := readJSON[readPage[item]](t, handler, cfg.APIToken, path)
		if result.Total != 1 || len(result.Items) != 1 || result.Items[0] != tc.want {
			t.Errorf("%s returned %+v, want only %+v", path, result, tc.want)
		}
	}
	for index, want := range []item{local, idle, remote} {
		path := fmt.Sprintf("/v1/publish?page_size=1&page=%d", index+1)
		result := readJSON[readPage[item]](t, handler, cfg.APIToken, path)
		if result.Total != 3 || result.Page != index+1 || result.PageSize != 1 || !slices.Equal(result.Items, []item{want}) {
			t.Errorf("%s returned %+v, want total 3 and only %+v", path, result, want)
		}
	}
	empty := readJSON[readPage[item]](t, handler, cfg.APIToken, "/v1/publish?storage_id=0&status=failed")
	if empty.Total != 0 || empty.Items == nil || len(empty.Items) != 0 {
		t.Errorf("local with upload status filter = %+v, want zero total and empty items array", empty)
	}
}

func TestJobListReturnsCurrentTasksInIDOrder(t *testing.T) {
	server, cfg := newTestServer(t)
	dnsID, caIDs := seedAccounts(t, server.DB, "alpha", "beta")
	_, issuerIDs := createTestCertificate(t, server.DB, "site", dnsID, caIDs, nil, false)
	_, err := server.DB.ExecContext(t.Context(), `UPDATE jobs
 SET status=CASE WHEN issuer_id=? AND kind='issue' THEN 'failed' ELSE 'queued' END,
 last_error=json_object('code','example')`, issuerIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()
	path := "/v1/jobs?kind=issue&status=failed&status=queued&status=queued&page_size=1"
	var ids []int64
	for page := range 2 {
		result := readJSON[readPage[map[string]json.RawMessage]](t, handler, cfg.APIToken, path+"&page="+strconv.Itoa(page+1))
		if result.Total != 2 || len(result.Items) != 1 {
			t.Fatalf("jobs page %d total/items = %d/%d, want 2/1", page+1, result.Total, len(result.Items))
		}
		item := result.Items[0]
		var id int64
		if err := json.Unmarshal(item["id"], &id); err != nil {
			t.Fatalf("decode job ID: %v", err)
		}
		ids = append(ids, id)
		detail := readJSON[map[string]json.RawMessage](t, handler, cfg.APIToken, fmt.Sprintf("/v1/jobs/%d", id))
		if !maps.EqualFunc(item, detail, func(a, b json.RawMessage) bool { return string(a) == string(b) }) {
			t.Errorf("job %v list entry = %v, want details %s", id, item, detail)
		}
	}
	if ids[0] >= ids[1] {
		t.Errorf("jobs order = %v, want ascending IDs", ids)
	}
	type job struct {
		ID       int64  `json:"id"`
		IssuerID int64  `json:"issuer_id"`
		Status   string `json:"status"`
	}
	query := fmt.Sprintf("/v1/jobs?kind=issue&issuer_id=%d&status=queued&status=failed", issuerIDs[0])
	result := readJSON[readPage[job]](t, handler, cfg.APIToken, query)
	if result.Total != 1 || len(result.Items) != 1 || result.Items[0].IssuerID != issuerIDs[0] || result.Items[0].Status != "failed" {
		t.Errorf("%s returned %+v, want one failed task for issuer %d", query, result, issuerIDs[0])
	}
}

func TestReadAccountListsUsePublicFieldsAndCountConfigurations(t *testing.T) {
	server, cfg := newTestServer(t)
	dnsID, caIDs := seedAccounts(t, server.DB, "alpha", "beta", "gamma")
	createTestCertificate(t, server.DB, "multi", dnsID, caIDs[:2], nil, false)
	createTestCertificate(t, server.DB, "single", dnsID, caIDs[:1], nil, true)
	handler := server.Handler()
	for _, tc := range []struct {
		path   string
		counts []int
		fields []string
	}{
		{path: "/v1/ca-accounts", counts: []int{2, 1, 0}, fields: []string{"account_url", "cert_count", "directory", "email", "id", "name"}},
		{path: "/v1/dns-accounts", counts: []int{2}, fields: []string{"cert_count", "id", "name", "provider"}},
	} {
		result := readJSON[readPage[map[string]any]](t, handler, cfg.APIToken, tc.path)
		if result.Total != len(tc.counts) || len(result.Items) != len(tc.counts) {
			t.Fatalf("%s total/items = %d/%d, want %d/%d", tc.path, result.Total, len(result.Items), len(tc.counts), len(tc.counts))
		}
		for index, item := range result.Items {
			keys := slices.Sorted(maps.Keys(item))
			if !slices.Equal(keys, tc.fields) || item["cert_count"] != float64(tc.counts[index]) {
				t.Errorf("%s item %d fields/count = %v/%v, want %v/%d", tc.path, index, keys, item["cert_count"], tc.fields, tc.counts[index])
			}
		}
	}
}

func TestDNSAccountDetailReturnsOnlyNonSecretCredentials(t *testing.T) {
	server, cfg := newTestServer(t)
	dnsID, _ := seedAccounts(t, server.DB)
	if _, err := server.DB.ExecContext(t.Context(), `UPDATE dns_accounts
 SET provider='tencentcloud',credentials=json_object('access_key','old-id','secret',?) WHERE id=?`, rand.Text(), dnsID); err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()
	path := fmt.Sprintf("/v1/dns-accounts/%d", dnsID)
	type detail struct{ Credentials map[string]string }
	result := readJSON[detail](t, handler, cfg.APIToken, path)
	if !maps.Equal(result.Credentials, map[string]string{"access_key": "old-id"}) {
		t.Fatal("DNS account detail should return only the key ID")
	}
}

func TestReadFormMetadata(t *testing.T) {
	server, cfg := newTestServer(t)
	cfg.Directories = map[string]string{"actalis": "https://ca.example/actalis", "google": "https://ca.example/google", "google_test": "https://ca.example/test",
		"sslcom": "https://ca.example/sslcom", "zerossl": "https://ca.example/zerossl", "custom": "https://ca.example/custom"}
	handler := server.Handler()
	type directory struct {
		Name    string `json:"name"`
		EABMode string `json:"eab_mode"`
	}
	directories := readJSON[struct{ Items []directory }](t, handler, cfg.APIToken, "/v1/directories")
	want := []directory{{"actalis", "required"}, {"custom", "optional"}, {"google", "required"}, {"google_test", "required"}, {"sslcom", "required"}, {"zerossl", "auto"}}
	if !slices.Equal(directories.Items, want) {
		t.Errorf("directory EAB modes = %v, want %v", directories.Items, want)
	}

	providers := readJSON[struct{ Items []dns.ProviderInfo }](t, handler, cfg.APIToken, "/v1/dns-providers")
	var names []string
	var tencent []dns.CredentialField
	for _, provider := range providers.Items {
		names = append(names, provider.Name)
		if provider.Name == "tencentcloud" {
			tencent = provider.Fields
		}
		account := dns.Account{Name: "test", Provider: provider.Name, Credentials: make(map[string]string)}
		for _, field := range provider.Fields {
			account.Credentials[field.Key] = "example"
		}
		if !account.Valid() {
			t.Errorf("%s rejected the published credential fields", provider.Name)
		}
		if _, err := account.Connect(); err != nil {
			t.Errorf("connect %s with the published fields: %v", provider.Name, err)
		}
	}
	wantNames := []string{"aliyun", "cloudflare", "digitalocean", "linode", "namecheap", "namedotcom", "namesilo", "ovh", "route53", "tencentcloud", "vultr"}
	if !slices.Equal(names, wantNames) {
		t.Errorf("provider names = %v, want %v", names, wantNames)
	}
	if want := ([]dns.CredentialField{{Key: "access_key"}, {Key: "secret", Secret: true}}); !slices.Equal(tencent, want) {
		t.Errorf("tencentcloud fields = %v, want %v", tencent, want)
	}
}

func TestSystemInfoExposesOperationalSettings(t *testing.T) {
	cfg := &config.Config{APIToken: "test-admin", Webhook: config.Webhook{URL: "https://example.org/private"}}
	cfg.Archive.Password = "test-archive"
	cfg.Scheduler.DailyInterval = time.Hour
	cfg.Scheduler.RetryJitter = 1500 * time.Millisecond
	cfg.Scheduler.MaxAttempts = 3
	cfg.Scheduler.PerCAConcurrency = 2
	cfg.Renewal.BeforeDays, cfg.Renewal.ForceDays = 30, 7
	server := &api.Server{Config: cfg, StartedAt: time.Now().Add(-5 * time.Minute)}
	handler := server.Handler()

	info := readJSON[map[string]json.RawMessage](t, handler, cfg.APIToken, "/v1/system")
	if want := []string{"renewal", "scheduler", "uptime_seconds", "version"}; !slices.Equal(slices.Sorted(maps.Keys(info)), want) {
		t.Fatalf("system fields = %v, want %v", slices.Sorted(maps.Keys(info)), want)
	}
	if got := string(info["version"]); got != `"v0.1.1"` {
		t.Errorf("default version = %s, want v0.1.1", got)
	}
	var uptime int
	if err := json.Unmarshal(info["uptime_seconds"], &uptime); err != nil || uptime < 300 || uptime > 305 {
		t.Errorf("uptime seconds = %s, want 300–305", info["uptime_seconds"])
	}
	for key, want := range map[string]map[string]float64{
		"scheduler": {"daily_interval_seconds": 3600, "retry_jitter_seconds": 1.5, "max_attempts": 3, "per_ca_concurrency": 2},
		"renewal":   {"before_days": 30, "force_days": 7},
	} {
		var got map[string]float64
		if err := json.Unmarshal(info[key], &got); err != nil || !maps.Equal(got, want) {
			t.Errorf("system %s = %s, want %v", key, info[key], want)
		}
	}

	server.Version = "1.2.3"
	versioned := readJSON[struct{ Version string }](t, handler, cfg.APIToken, "/v1/system")
	if versioned.Version != server.Version {
		t.Errorf("system version = %q, want %q", versioned.Version, server.Version)
	}
}

func TestManagementReadRoutesRejectInvalidRequests(t *testing.T) {
	server, cfg := newTestServer(t)
	handler := server.Handler()
	for _, path := range []string{"/v1/overview", "/v1/jobs", "/v1/dns-providers", "/v1/system", "/v1/publish"} {
		readResponse(t, handler, "", path, http.StatusUnauthorized)
		readResponse(t, handler, cfg.ClientToken, path, http.StatusForbidden)
	}
	for _, path := range []string{
		"/v1/certs?page=0", "/v1/certs?page_size=101", "/v1/certs?enabled=maybe",
		"/v1/certs?ca=", "/v1/certs?status=unknown", "/v1/certs?attention=unknown",
		"/v1/certs?expires_from=invalid", "/v1/certs?expires_from=200&expires_to=100",
		"/v1/jobs?kind=renew", "/v1/jobs?status=queued&status=unknown", "/v1/jobs?issuer_id=0",
		"/v1/publish?status=queued", "/v1/publish?storage_id=", "/v1/publish?storage_id=-1",
	} {
		readResponse(t, handler, cfg.APIToken, path, http.StatusBadRequest)
	}
}
