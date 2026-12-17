package api_test

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"acmux/internal/server/api"
	"acmux/internal/server/config"
)

func TestCreateStorageDefaultsR2Region(t *testing.T) {
	cfg := &config.Config{APIToken: rand.Text()}
	cfg.Archive.Encryption, cfg.Archive.Password = "openssl", rand.Text()
	server := &api.Server{DB: openTestDB(t), Config: cfg}
	call := storageRequests(t, server.Handler(), cfg.APIToken)
	draft := map[string]any{
		"type": "r2", "name": "r2", "endpoint": "https://account.eu.r2.cloudflarestorage.com",
		"bucket": "certs", "access_key_id": rand.Text(), "secret_access_key": rand.Text(),
	}

	body := call("POST", "/v1/storages", draft, http.StatusCreated)

	var result struct {
		Region    string
		Effective struct{ Region string }
	}
	if err := json.Unmarshal([]byte(body), &result); err != nil || result.Region != "" || result.Effective.Region != "auto" {
		t.Fatalf("created R2 region = %q, error = %v, want auto", result.Effective.Region, err)
	}
	draft["region"] = "us-east-2"
	call("POST", "/v1/storages", draft, http.StatusBadRequest)
}

func TestStorageCredentialsRemainWriteOnly(t *testing.T) {
	db := openTestDB(t)
	cfg := &config.Config{APIToken: rand.Text(), ClientToken: rand.Text()}
	cfg.Archive.Encryption = "openssl"
	server := &api.Server{DB: db, Config: cfg}
	call := storageRequests(t, server.Handler(), cfg.APIToken)
	oldSecret, newSecret := rand.Text(), rand.Text()
	draft := map[string]any{
		"type": "s3", "name": "  edge  ", "region": "us-east-1",
		"bucket": "certs", "prefix": "/archive/", "access_key_id": "edge-key",
		"secret_access_key": oldSecret, "force_path_style": true,
	}

	cfg.LocalStorage = t.TempDir()
	initial := call("GET", "/v1/storages", nil, http.StatusOK)
	local := call("GET", "/v1/storages/0", nil, http.StatusOK)
	var target struct {
		ID         *int64 `json:"id"`
		Type, Path string
		Required   bool
		ReadOnly   bool `json:"read_only"`
	}
	if err := json.Unmarshal([]byte(local), &target); err != nil || target.ID == nil || *target.ID != 0 ||
		target.Type != "local" || target.Path != cfg.LocalStorage || !target.Required || !target.ReadOnly ||
		!strings.Contains(initial, `"items":[`+strings.TrimSpace(local)+`]`) || !strings.Contains(initial, `"archive_ready":false`) {
		t.Fatalf("initial storage list = %s, local = %s", initial, local)
	}
	call("POST", "/v1/storages", draft, http.StatusConflict)
	cfg.Archive.Password = rand.Text()
	created := call("POST", "/v1/storages", draft, http.StatusCreated)
	call("POST", "/v1/storages", draft, http.StatusConflict)
	id := storageID(t, created)
	resource := "/v1/storages/" + strconv.FormatInt(id, 10)
	draft["name"] = "renamed"
	draft["endpoint"] = ""
	delete(draft, "secret_access_key")
	updated := call("PUT", resource, draft, http.StatusOK)

	var stored string
	readSecret := func(want string) {
		t.Helper()
		if err := db.QueryRowContext(t.Context(), "SELECT secret_access_key FROM storages WHERE id=?", id).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		if stored != want {
			t.Error("stored secret did not match the expected credential")
		}
	}
	readSecret(oldSecret)

	draft["endpoint"] = "https://new.example.org"
	call("PUT", resource, draft, http.StatusBadRequest)
	draft["endpoint"] = ""
	draft["access_key_id"] = "new-key"
	call("PUT", resource, draft, http.StatusBadRequest)
	draft["secret_access_key"] = nil
	call("PUT", resource, draft, http.StatusBadRequest)
	draft["secret_access_key"] = ""
	call("PUT", resource, draft, http.StatusBadRequest)
	draft["secret_access_key"] = newSecret
	rotated := call("PUT", resource, draft, http.StatusOK)
	readSecret(newSecret)

	list := call("GET", "/v1/storages", nil, http.StatusOK)
	detail := call("GET", resource, nil, http.StatusOK)
	for _, body := range []string{created, updated, rotated, list, detail} {
		if strings.Contains(body, "secret_access_key") || strings.Contains(body, oldSecret) || strings.Contains(body, newSecret) {
			t.Error("storage response exposed a secret credential")
		}
	}
	if !strings.Contains(created, `"endpoint":""`) || !strings.Contains(created, `"name":"edge"`) || !strings.Contains(created, `"prefix":"archive"`) ||
		!strings.Contains(list, `"archive_ready":true`) || !strings.Contains(detail, `"access_key_id":"new-key"`) {
		t.Error("public responses omitted the default endpoint, normalized settings, archive readiness, or the access key ID")
	}
	storageRequests(t, server.Handler(), cfg.ClientToken)("GET", resource, nil, http.StatusForbidden)
}

func TestStorageUpdateAndDeleteRespectReferences(t *testing.T) {
	db := openTestDB(t)
	cfg := &config.Config{APIToken: rand.Text()}
	cfg.Archive.Encryption, cfg.Archive.Password = "openssl", rand.Text()
	call := storageRequests(t, (&api.Server{DB: db, Config: cfg}).Handler(), cfg.APIToken)
	draft := map[string]any{
		"type": "s3", "name": "edge", "endpoint": "https://s3.example.org", "region": "us-east-1",
		"bucket": "certs", "access_key_id": "edge-key", "secret_access_key": rand.Text(),
	}
	id := storageID(t, call("POST", "/v1/storages", draft, http.StatusCreated))
	idText := strconv.FormatInt(id, 10)
	resource := "/v1/storages/" + idText
	dnsID, caIDs := seedAccounts(t, db, "alpha")
	certID, issuerIDs := createTestCertificate(t, db, "site", dnsID, caIDs, []int64{id}, false)
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `UPDATE jobs SET status='queued',
 work=json_object('pending_s3',json_array(?)),results=json_object(?,json_object('status','succeeded'))
 WHERE issuer_id=? AND kind='publish'`, id, idText, issuerIDs[0]); err != nil {
		t.Fatal(err)
	}

	draft["name"] = "renamed"
	body := call("PUT", resource, draft, http.StatusOK)
	var renamed struct {
		Name      string `json:"name"`
		CertCount int    `json:"cert_count"`
	}
	if err := json.Unmarshal([]byte(body), &renamed); err != nil || renamed.Name != "renamed" || renamed.CertCount != 1 {
		t.Fatalf("rename response has wrong name or certificate count: %v", err)
	}
	draft["bucket"] = "new-bucket"
	call("PUT", resource, draft, http.StatusConflict)
	draft["bucket"] = "certs"
	draft["type"] = "minio"
	call("PUT", resource, draft, http.StatusConflict)
	call("DELETE", resource, nil, http.StatusConflict)
	if _, err := db.ExecContext(ctx, `UPDATE certs SET storage_ids='[]' WHERE id=?`, certID); err != nil {
		t.Fatal(err)
	}
	call("DELETE", resource, nil, http.StatusConflict)
	if _, err := db.ExecContext(ctx, `UPDATE jobs SET work='{"pending_s3":[]}',status='succeeded'
 WHERE issuer_id=? AND kind='publish'`, issuerIDs[0]); err != nil {
		t.Fatal(err)
	}
	call("PUT", resource, draft, http.StatusOK)
	call("DELETE", resource, nil, http.StatusNoContent)
	call("GET", resource, nil, http.StatusNotFound)
	if recreated := storageID(t, call("POST", "/v1/storages", draft, http.StatusCreated)); recreated == id {
		t.Error("recreated destination reused the deleted ID")
	}
}

func TestStorageWriteProbeOnlyPutsFixedObject(t *testing.T) {
	// Go caches the system trust roots for the process.
	const subprocess = "ACMUX_TEST_STORAGE_SUBPROCESS"
	if os.Getenv(subprocess) == "" {
		executable, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestStorageWriteProbeOnlyPutsFixedObject$")
		cmd.Env = append(os.Environ(), subprocess+"=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("verify storage probe with local TLS trust: %v\n%s", err, output)
		}
		return
	}
	db := openTestDB(t)
	cfg := &config.Config{APIToken: rand.Text()}
	cfg.Archive.Encryption, cfg.Archive.Password = "openssl", rand.Text()
	call := storageRequests(t, (&api.Server{DB: db, Config: cfg}).Handler(), cfg.APIToken)
	secret := rand.Text()
	var puts atomic.Int32
	s3 := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/certs/archive/.acmux/write-test" {
			t.Errorf("probe sent %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || len(body) == 0 || bytes.Contains(body, []byte(secret)) {
			t.Error("probe body was empty, unreadable, or contained a credential")
		}
		if puts.Add(1) == 3 {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusServiceUnavailable)
			if _, err := io.WriteString(w, "<Error><Code>ServiceUnavailable</Code><Message>"+secret+"</Message></Error>"); err != nil {
				t.Error(err)
			}
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(s3.Close)
	cert := filepath.Join(t.TempDir(), "s3.pem")
	if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s3.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", cert)
	draft := map[string]any{
		"type": "s3", "name": "edge", "endpoint": s3.URL, "region": "us-east-1",
		"bucket": "certs", "prefix": "/archive/", "access_key_id": "edge-key",
		"secret_access_key": secret, "force_path_style": true,
	}

	draftResult := call("POST", "/v1/storages/test", draft, http.StatusOK)
	id := storageID(t, call("POST", "/v1/storages", draft, http.StatusCreated))
	testPath := "/v1/storages/" + strconv.FormatInt(id, 10) + "/test"
	savedResult := call("POST", testPath, map[string]any{}, http.StatusOK)
	draft["name"] = "discarded"
	errorResult := call("POST", testPath, draft, http.StatusBadGateway)

	for _, result := range []string{draftResult, savedResult} {
		var probe struct {
			OK        bool   `json:"ok"`
			ObjectKey string `json:"object_key"`
		}
		if err := json.Unmarshal([]byte(result), &probe); err != nil || !probe.OK || probe.ObjectKey != "archive/.acmux/write-test" {
			t.Fatalf("probe response had the wrong outcome or object key: %v", err)
		}
	}
	if strings.Contains(errorResult, secret) || !strings.Contains(errorResult, `"storage_write_failed"`) {
		t.Error("probe failure exposed remote details or returned the wrong error code")
	}
	var storages, jobs int
	var name string
	err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM storages),
 (SELECT count(*) FROM jobs), (SELECT name FROM storages WHERE id=?)`, id).Scan(&storages, &jobs, &name)
	if err != nil || storages != 1 || jobs != 0 || name != "edge" || puts.Load() != 3 {
		t.Errorf("probe changed persistent state or made extra PUT requests: %v", err)
	}
}

func storageRequests(t *testing.T, handler http.Handler, token string) func(string, string, any, int) string {
	t.Helper()
	return func(method, path string, payload any, want int) string {
		t.Helper()
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s status = %d, want %d", method, path, res.Code, want)
		}
		return res.Body.String()
	}
}

func storageID(t *testing.T, body string) int64 {
	t.Helper()
	var item struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &item); err != nil || item.ID <= 0 {
		t.Fatalf("response has no storage ID: %v", err)
	}
	return item.ID
}
