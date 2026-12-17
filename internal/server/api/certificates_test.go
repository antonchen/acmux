package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"acmux/internal/server/artifact"
)

func TestCreateAndReadMultiCACertificate(t *testing.T) {
	server, _ := newTestServer(t)
	dnsID, caIDs := seedAccounts(t, server.DB, "alpha", "beta")
	body, err := json.Marshal(struct {
		Domains      []string `json:"domains"`
		DNSAccountID int64    `json:"dns_account_id"`
		CAAccountIDs []int64  `json:"ca_account_ids"`
		StorageIDs   []int64  `json:"storage_ids"`
	}{
		Domains:      []string{"*.DEV.example.org.", "*.a.example.org", "dev.example.org"},
		DNSAccountID: dnsID,
		CAAccountIDs: caIDs,
		StorageIDs:   []int64{1},
	})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/certs", bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+server.Config.APIToken)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("POST /v1/certs status = %d, want %d, body = %s", response.Code, http.StatusCreated, response.Body)
	}
	var created struct {
		ID         int64    `json:"id"`
		Name       string   `json:"name"`
		Domains    []string `json:"domains"`
		StorageIDs []int64  `json:"storage_ids"`
		Issuers    []struct {
			IssuerID int64   `json:"issuer_id"`
			CA       string  `json:"ca"`
			TaskIDs  []int64 `json:"task_ids"`
		} `json:"issuers"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	wantDomains := []string{"*.a.example.org", "*.dev.example.org", "a.example.org", "dev.example.org"}
	if created.Name != "dev.example.org" || !slices.Equal(created.Domains, wantDomains) {
		t.Fatalf("created name/domains = %q/%q, want %q/%q", created.Name, created.Domains, "dev.example.org", wantDomains)
	}
	if !slices.Equal(created.StorageIDs, []int64{1}) {
		t.Fatalf("created storage_ids = %v, want [1]", created.StorageIDs)
	}
	if len(created.Issuers) != 2 || created.Issuers[0].CA != "alpha" || created.Issuers[1].CA != "beta" {
		t.Fatalf("created issuers = %#v, want alpha and beta", created.Issuers)
	}
	for _, issuer := range created.Issuers {
		if len(issuer.TaskIDs) != 1 || issuer.TaskIDs[0] <= 0 {
			t.Fatalf("issuer %d task_ids = %v, want one scheduled issue task", issuer.IssuerID, issuer.TaskIDs)
		}
		giveIssuerCertificate(t, server.DB, issuer.IssuerID)
	}
	if _, err := server.DB.ExecContext(t.Context(), "UPDATE issuers SET not_after=300 WHERE id=?", created.Issuers[0].IssuerID); err != nil {
		t.Fatal(err)
	}

	query := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/certs/dev.example.org?ca=beta", nil)
	query.Header.Set("Authorization", "Bearer "+server.Config.ClientToken)
	result := httptest.NewRecorder()
	server.Handler().ServeHTTP(result, query)
	if result.Code != http.StatusOK || result.Body.String() != "100 200\n" {
		t.Fatalf("client query response = %d %q, want 200 %q", result.Code, result.Body.String(), "100 200\n")
	}

	management := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/certs/dev.example.org", nil)
	management.Header.Set("Authorization", "Bearer "+server.Config.APIToken)
	detail := httptest.NewRecorder()
	server.Handler().ServeHTTP(detail, management)
	if detail.Code != http.StatusOK {
		t.Fatalf("management detail status = %d, want %d, body = %s", detail.Code, http.StatusOK, detail.Body)
	}
	var managed struct {
		Issuers []struct {
			Issue struct {
				Status string `json:"status"`
			} `json:"issue"`
			Publish struct {
				Status string `json:"status"`
			} `json:"publish"`
		} `json:"issuers"`
	}
	if err := json.Unmarshal(detail.Body.Bytes(), &managed); err != nil {
		t.Fatal(err)
	}
	if len(managed.Issuers) != 2 {
		t.Fatalf("management detail returned %d issuers, want 2", len(managed.Issuers))
	}
	for _, issuer := range managed.Issuers {
		if issuer.Issue.Status != "queued" || issuer.Publish.Status != "idle" {
			t.Errorf("issue/publish statuses = %q/%q, want queued/idle", issuer.Issue.Status, issuer.Publish.Status)
		}
	}
}

func TestCreateRejectsInvalidDomainSets(t *testing.T) {
	cases := []struct {
		name    string
		domains []string
	}{
		{name: "cross registrable domains", domains: []string{"a.example.org", "b.other.org"}},
		{name: "public suffix only", domains: []string{"co.uk"}},
		{name: "IP address", domains: []string{"192.0.2.1"}},
		{name: "wildcard is not leftmost", domains: []string{"a.*.example.org"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newTestServer(t)
			requestBody, err := json.Marshal(struct {
				Domains      []string `json:"domains"`
				DNSAccountID int64    `json:"dns_account_id"`
				CAAccountIDs []int64  `json:"ca_account_ids"`
			}{
				Domains:      tc.domains,
				DNSAccountID: 1,
				CAAccountIDs: []int64{1},
			})
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/certs", bytes.NewReader(requestBody))
			request.Header.Set("Authorization", "Bearer "+server.Config.APIToken)
			response := httptest.NewRecorder()
			server.Handler().ServeHTTP(response, request)
			if response.Code != http.StatusBadRequest {
				t.Fatalf("POST /v1/certs status = %d, want %d, body = %s", response.Code, http.StatusBadRequest, response.Body)
			}
			var count int
			if err := server.DB.QueryRowContext(t.Context(), "SELECT count(*) FROM certs").Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 0 {
				t.Fatalf("invalid input created %d certificate configs, want 0", count)
			}
		})
	}
}

func TestClientCertificateQueryRequiresOneKnownCAWithCertificate(t *testing.T) {
	server, _ := newTestServer(t)
	dnsID, caIDs := seedAccounts(t, server.DB, "alpha", "beta")
	_, issuerIDs := createTestCertificate(t, server.DB, "example.org", dnsID, caIDs, nil, false)
	giveIssuerCertificate(t, server.DB, issuerIDs[0])
	cases := []struct {
		name string
		path string
		want int
	}{
		{name: "missing CA", path: "/v1/certs/example.org", want: http.StatusBadRequest},
		{name: "repeated CA", path: "/v1/certs/example.org?ca=alpha&ca=beta", want: http.StatusBadRequest},
		{name: "unknown CA", path: "/v1/certs/example.org?ca=unknown", want: http.StatusNotFound},
		{name: "issuer has no certificate", path: "/v1/certs/example.org?ca=beta", want: http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tc.path, nil)
			request.Header.Set("Authorization", "Bearer "+server.Config.ClientToken)
			response := httptest.NewRecorder()
			server.Handler().ServeHTTP(response, request)
			if response.Code != tc.want {
				t.Fatalf("GET %s status = %d, want %d", tc.path, response.Code, tc.want)
			}
		})
	}
}

func TestCertificateListFiltersByAnyIssuerWithoutDuplicatingConfig(t *testing.T) {
	server, _ := newTestServer(t)
	dnsID, caIDs := seedAccounts(t, server.DB, "alpha", "beta", "gamma")
	firstCertID, firstIssuers := createTestCertificate(t, server.DB, "first.example.org", dnsID, caIDs[:2], nil, false)
	secondCertID, _ := createTestCertificate(t, server.DB, "second.example.org", dnsID, caIDs[2:], nil, false)
	if _, err := server.DB.ExecContext(t.Context(), `UPDATE issuers SET fullchain_pem='chain',private_key_pem='key',not_before=100,not_after=300 WHERE id=?`, firstIssuers[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := server.DB.ExecContext(t.Context(), `UPDATE jobs SET status='failed' WHERE issuer_id IN (?,?) AND kind='issue'`, firstIssuers[0], firstIssuers[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := server.DB.ExecContext(t.Context(), `UPDATE issuers SET fullchain_pem='chain',private_key_pem='key',not_before=100,not_after=200 WHERE cert_id=?`, secondCertID); err != nil {
		t.Fatal(err)
	}
	if _, err := server.DB.ExecContext(t.Context(), `UPDATE jobs SET status='failed' WHERE issuer_id IN (SELECT id FROM issuers WHERE cert_id=?) AND kind='issue'`, secondCertID); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/certs?status=failed", nil)
	request.Header.Set("Authorization", "Bearer "+server.Config.APIToken)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("GET /v1/certs?status=failed status = %d, want %d, body = %s", response.Code, http.StatusOK, response.Body)
	}
	var result struct {
		Items []struct {
			ID int64 `json:"id"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Total != 2 || len(result.Items) != 2 {
		t.Fatalf("failed-status list total/items = %d/%d, want 2/2 despite multiple matching issuers", result.Total, len(result.Items))
	}
	if result.Items[0].ID != secondCertID || result.Items[1].ID != firstCertID {
		t.Fatalf("failed-status certificate order = %d,%d, want expiry order %d,%d", result.Items[0].ID, result.Items[1].ID, secondCertID, firstCertID)
	}
}

func TestClientTokenCannotChangeCertificateConfiguration(t *testing.T) {
	server, _ := newTestServer(t)
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/certs", nil)
	request.Header.Set("Authorization", "Bearer "+server.Config.ClientToken)
	response := httptest.NewRecorder()

	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusForbidden {
		t.Fatalf("client POST /v1/certs status = %d, want %d", response.Code, http.StatusForbidden)
	}
}

func TestDeleteCertificateRemovesEachLocalCAExportAndCascadesTasks(t *testing.T) {
	server, cfg := newTestServer(t)
	dnsID, caIDs := seedAccounts(t, server.DB, "alpha", "beta")
	certID, issuerIDs := createTestCertificate(t, server.DB, "example.org", dnsID, caIDs, nil, false)
	for i, ca := range []string{"alpha", "beta"} {
		if err := (artifact.Pair{Name: "example.org", CA: ca, Chain: ca + " chain", Key: ca + " key"}).Local(cfg.LocalStorage); err != nil {
			t.Fatal(err)
		}
		if _, err := server.DB.ExecContext(t.Context(), `UPDATE issuers SET fullchain_pem=?,private_key_pem=?,not_before=100,not_after=200 WHERE id=?`, ca+" chain", ca+" key", issuerIDs[i]); err != nil {
			t.Fatal(err)
		}
	}
	request := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/v1/certs/"+strconv.FormatInt(certID, 10), nil)
	request.Header.Set("Authorization", "Bearer "+server.Config.APIToken)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("DELETE /v1/certs/{cert_id} status = %d, want %d, body = %s", response.Code, http.StatusNoContent, response.Body)
	}
	var configs, issuers, jobs int
	if err := server.DB.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM certs),(SELECT count(*) FROM issuers),(SELECT count(*) FROM jobs)`).
		Scan(&configs, &issuers, &jobs); err != nil {
		t.Fatal(err)
	}
	if configs != 0 || issuers != 0 || jobs != 0 {
		t.Fatalf("rows after delete = certs:%d issuers:%d jobs:%d, want all zero", configs, issuers, jobs)
	}
	for _, ca := range []string{"alpha", "beta"} {
		for _, name := range []string{"fullchain.pem", "private.key"} {
			if _, err := os.Stat(filepath.Join(cfg.LocalStorage, ca, "example.org", name)); !os.IsNotExist(err) {
				t.Fatalf("deleted certificate file %s/%s stat error = %v, want not-exist", ca, name, err)
			}
		}
	}
}

func TestDeleteCertificateRejectsActiveIssuerAndPreservesRows(t *testing.T) {
	server, _ := newTestServer(t)
	dnsID, caIDs := seedAccounts(t, server.DB, "alpha")
	certID, issuerIDs := createTestCertificate(t, server.DB, "example.org", dnsID, caIDs, nil, false)
	if _, err := server.DB.ExecContext(t.Context(), `UPDATE jobs SET status='running' WHERE issuer_id=? AND kind='issue'`, issuerIDs[0]); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/v1/certs/"+strconv.FormatInt(certID, 10), nil)
	request.Header.Set("Authorization", "Bearer "+server.Config.APIToken)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusConflict {
		t.Fatalf("DELETE /v1/certs/{cert_id} status = %d, want %d", response.Code, http.StatusConflict)
	}
	var configs, issuers, jobs int
	if err := server.DB.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM certs),(SELECT count(*) FROM issuers),(SELECT count(*) FROM jobs)`).
		Scan(&configs, &issuers, &jobs); err != nil {
		t.Fatal(err)
	}
	if configs != 1 || issuers != 1 || jobs != 2 {
		t.Fatalf("rows after rejected delete = certs:%d issuers:%d jobs:%d, want 1/1/2", configs, issuers, jobs)
	}
}
