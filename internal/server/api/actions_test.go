package api_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestIssueRequestResumesOrdersAndHonorsUpstreamRetryAfter(t *testing.T) {
	const order = `{"order":{"url":"https://ca.example/order/1","csr":"Y3Ny","private_key_pem":"key"}}`
	cases := []struct {
		status  string
		enabled bool
		limited bool
		resume  bool
	}{
		{status: "running", enabled: true, resume: true},
		{status: "queued", enabled: true, resume: true},
		{status: "retry_wait", enabled: true, limited: true, resume: true},
		{status: "idle", limited: true, resume: true},
		{status: "succeeded"},
		{status: "failed", limited: true},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			server, _ := newTestServer(t)
			dnsID, caIDs := seedAccounts(t, server.DB, "alpha", "beta")
			_, issuerIDs := createTestCertificate(t, server.DB, "example.org", dnsID, caIDs, nil, tc.enabled)
			var taskID, siblingID int64
			if err := server.DB.QueryRowContext(t.Context(), `SELECT
 (SELECT id FROM jobs WHERE issuer_id=? AND kind='issue'),
 (SELECT id FROM jobs WHERE issuer_id=? AND kind='issue')`, issuerIDs[0], issuerIDs[1]).Scan(&taskID, &siblingID); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			upstream := now.Add(time.Hour).Unix()
			localDue := now.Add(2 * time.Hour).Unix()
			detail := `{"code":"timeout"}`
			if tc.limited {
				detail = fmt.Sprintf(`{"code":"rate_limited","retry_after_at":%d}`, upstream)
			}
			_, err := server.DB.ExecContext(t.Context(), `UPDATE jobs SET attempts=4,status=?1,next_run_at=?2,
 phase='validating',work=?3,last_error=?4 WHERE id=?5;
 UPDATE jobs SET attempts=7 WHERE id=?6`, tc.status, localDue, order, detail, taskID, siblingID)
			if err != nil {
				t.Fatal(err)
			}

			body := fmt.Sprintf(`{"items":[{"issuer_id":%d,"name":"example.org","ca":"alpha"}]}`, issuerIDs[0])
			for range 2 {
				response := certificateRequest(t, server, http.MethodPost, "/v1/issuers/issue", json.RawMessage(body), http.StatusAccepted)
				var accepted struct {
					Items []struct {
						JobID int64 `json:"job_id"`
					} `json:"items"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &accepted); err != nil {
					t.Fatal(err)
				}
				if len(accepted.Items) != 1 || accepted.Items[0].JobID != taskID {
					t.Fatalf("expected existing job %d, got %+v", taskID, accepted.Items)
				}
			}

			var status, phase string
			var attempts, siblingAttempts int
			var nextRun int64
			var work, lastError sql.NullString
			if err := server.DB.QueryRowContext(t.Context(), `SELECT status,phase,attempts,next_run_at,work,last_error,
 (SELECT attempts FROM jobs WHERE id=?) FROM jobs WHERE id=?`, siblingID, taskID).
				Scan(&status, &phase, &attempts, &nextRun, &work, &lastError, &siblingAttempts); err != nil {
				t.Fatal(err)
			}
			if siblingAttempts != 7 {
				t.Fatalf("sibling attempts = %d, want 7", siblingAttempts)
			}
			if tc.status == "running" {
				if status != "running" || attempts != 4 || nextRun != localDue || phase != "validating" || work.String != order || lastError.String != detail {
					t.Fatalf("running job changed: %s/%s, attempts %d, due %d, work %v, error %v", status, phase, attempts, nextRun, work, lastError)
				}
				return
			}
			if status != "queued" || attempts != 0 {
				t.Fatalf("task %s has %d attempts, want queued with zero attempts", status, attempts)
			}
			if tc.resume && (phase != "validating" || work.String != order) || !tc.resume && (phase != "ordering" || work.Valid) {
				t.Fatalf("queued task phase/work = %s/%v, resume = %t", phase, work, tc.resume)
			}
			if tc.limited {
				if nextRun != upstream || lastError.String != detail {
					t.Fatalf("limited task due/error = %d/%v, want %d/%s", nextRun, lastError, upstream, detail)
				}
			} else if nextRun < now.Unix() || nextRun > time.Now().Unix() || lastError.Valid {
				t.Fatalf("unlimited task due/error = %d/%v, want immediate execution and no error", nextRun, lastError)
			}
		})
	}
}

func TestBatchIssueSelectsDistinctMatchingIssuers(t *testing.T) {
	server, _ := newTestServer(t)
	dns, cas := seedAccounts(t, server.DB, "alpha", "beta")
	_, a := createTestCertificate(t, server.DB, "a.example.org", dns, cas, nil, false)
	_, b := createTestCertificate(t, server.DB, "b.example.org", dns, cas, nil, false)
	if _, err := server.DB.ExecContext(t.Context(), `UPDATE jobs SET status='running' WHERE issuer_id=? AND kind='issue'`, a[1]); err != nil {
		t.Fatal(err)
	}

	body := fmt.Sprintf(`{"items":[
 {"issuer_id":%[1]d,"name":"b.example.org","ca":"alpha"},
 {"issuer_id":%[2]d,"name":"a.example.org","ca":"beta"},
 {"issuer_id":%[1]d,"name":"b.example.org","ca":"alpha"},
 {"issuer_id":%[3]d,"name":"a.example.org","ca":"alpha"},
 {"issuer_id":%[4]d,"name":"old.example.org","ca":"beta"}]}`, b[0], a[1], a[0], b[1])
	response := certificateRequest(t, server, http.MethodPost, "/v1/issuers/issue", json.RawMessage(body), http.StatusAccepted)

	var result struct {
		Items []struct {
			ID     int64  `json:"issuer_id"`
			Status string `json:"status"`
			JobID  *int64 `json:"job_id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	ids := []int64{b[0], a[1], a[0], b[1]}
	if len(result.Items) != len(ids) {
		t.Fatalf("unexpected batch: %+v", result.Items)
	}
	for i, status := range []string{"queued", "running", "queued", "not_found"} {
		item := result.Items[i]
		if item.ID != ids[i] || item.Status != status || (item.JobID == nil) != (status == "not_found") {
			t.Fatalf("item %d: %+v", i, item)
		}
	}
	var count int
	if err := server.DB.QueryRowContext(t.Context(), `SELECT count(*) FROM jobs WHERE kind='issue' AND status='queued' AND issuer_id IN (?,?)`, a[0], b[0]).Scan(&count); err != nil || count != 2 {
		t.Fatalf("queued %d: %v", count, err)
	}
	var status string
	if err := server.DB.QueryRowContext(t.Context(), `SELECT status FROM jobs WHERE kind='issue' AND issuer_id=?`, b[1]).Scan(&status); err != nil || status != "idle" {
		t.Fatalf("stale target: %q, %v", status, err)
	}
}

func TestBatchIssueRejectsConflictingTargetsBeforeQueueing(t *testing.T) {
	server, _ := newTestServer(t)
	dns, cas := seedAccounts(t, server.DB, "alpha")
	_, ids := createTestCertificate(t, server.DB, "example.org", dns, cas, nil, false)

	body := fmt.Sprintf(`{"items":[{"issuer_id":%[1]d,"name":"example.org","ca":"alpha"},{"issuer_id":%[1]d,"name":"example.org","ca":"beta"}]}`, ids[0])
	certificateRequest(t, server, http.MethodPost, "/v1/issuers/issue", json.RawMessage(body), http.StatusBadRequest)

	var status string
	if err := server.DB.QueryRowContext(t.Context(), `SELECT status FROM jobs WHERE kind='issue' AND issuer_id=?`, ids[0]).Scan(&status); err != nil || status != "idle" {
		t.Fatalf("invalid batch: %q, %v", status, err)
	}
}

func TestBatchPublishSelectsTargetsAndReportsSkippedIssuers(t *testing.T) {
	server, _ := newTestServer(t)
	dnsID, caIDs := seedAccounts(t, server.DB, "alpha", "beta", "gamma", "delta")
	_, edgeIssuerIDs := createTestCertificate(t, server.DB, "edge.example.org", dnsID, caIDs[:2], []int64{1}, false)
	_, noStorageIssuerIDs := createTestCertificate(t, server.DB, "local.example.org", dnsID, caIDs[2:3], nil, false)
	_, noCertificateIssuerIDs := createTestCertificate(t, server.DB, "pending.example.org", dnsID, caIDs[3:], []int64{1}, false)
	for _, issuerID := range edgeIssuerIDs {
		giveIssuerCertificate(t, server.DB, issuerID)
	}
	giveIssuerCertificate(t, server.DB, noStorageIssuerIDs[0])
	var busyJobID int64
	if err := server.DB.QueryRowContext(t.Context(), "SELECT id FROM jobs WHERE issuer_id=? AND kind='publish'", edgeIssuerIDs[0]).Scan(&busyJobID); err != nil {
		t.Fatal(err)
	}
	if _, err := server.DB.ExecContext(t.Context(), "UPDATE jobs SET status='running' WHERE id=?", busyJobID); err != nil {
		t.Fatal(err)
	}
	if _, err := server.DB.ExecContext(t.Context(), `UPDATE jobs SET results='{
 "1":{"status":"failed","last_error":{"code":"upload_failed"},"not_before":100,"not_after":200,"encryption":"age"}
 }' WHERE issuer_id=? AND kind='publish'`, edgeIssuerIDs[1]); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/issuers/publish", bytes.NewBufferString(`{"all":true,"storage_id":1}`))
	request.Header.Set("Authorization", "Bearer "+server.Config.APIToken)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/issuers/publish status = %d, want %d, body = %s", response.Code, http.StatusAccepted, response.Body)
	}
	var batch struct {
		Items []struct {
			IssuerID int64  `json:"issuer_id"`
			Status   string `json:"status"`
			JobID    *int64 `json:"job_id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &batch); err != nil {
		t.Fatal(err)
	}
	want := map[int64]string{
		edgeIssuerIDs[0]:          "busy",
		edgeIssuerIDs[1]:          "queued",
		noStorageIssuerIDs[0]:     "storage_not_configured",
		noCertificateIssuerIDs[0]: "no_certificate",
	}
	if len(batch.Items) != len(want) {
		t.Fatalf("batch returned %d items, want %d", len(batch.Items), len(want))
	}
	for _, item := range batch.Items {
		if got := want[item.IssuerID]; got == "" || item.Status != got {
			t.Fatalf("batch item issuer/status = %d/%q, want status %q", item.IssuerID, item.Status, got)
		}
		delete(want, item.IssuerID)
		if item.Status == "queued" && item.JobID == nil {
			t.Fatalf("queued issuer %d has no job_id", item.IssuerID)
		}
		if item.Status != "queued" && item.JobID != nil {
			t.Fatalf("skipped issuer %d has job_id %d", item.IssuerID, *item.JobID)
		}
	}
	if len(want) != 0 {
		t.Fatalf("batch omitted issuers with statuses %v", want)
	}
	var status, work, edgeStatus, encryption string
	var before, after int64
	var lastError sql.NullString
	if err := server.DB.QueryRowContext(t.Context(), `SELECT status,work,json_extract(results,'$."1".status'),
 json_extract(results,'$."1".not_before'),json_extract(results,'$."1".not_after'),
 json_extract(results,'$."1".encryption'),json_extract(results,'$."1".last_error')
 FROM jobs WHERE issuer_id=? AND kind='publish'`, edgeIssuerIDs[1]).Scan(&status, &work, &edgeStatus, &before, &after, &encryption, &lastError); err != nil {
		t.Fatal(err)
	}
	if status != "queued" || work != `{"pending_s3":[1]}` {
		t.Fatalf("selected-storage publication state = %q/%s, want edge-only queued work", status, work)
	}
	if edgeStatus != "pending" || before != 100 || after != 200 || encryption != "age" || lastError.Valid {
		t.Fatalf("edge status, last success and error = %s, %d/%d/%s, %v", edgeStatus, before, after, encryption, lastError)
	}
	var activeIssueJobs int
	if err := server.DB.QueryRowContext(t.Context(), "SELECT count(*) FROM jobs WHERE kind='issue' AND status<>'idle'").Scan(&activeIssueJobs); err != nil {
		t.Fatal(err)
	}
	if activeIssueJobs != 0 {
		t.Fatalf("batch publish left %d active issue tasks, want 0", activeIssueJobs)
	}

	duplicateRequest := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/issuers/publish",
		bytes.NewBufferString(fmt.Sprintf(`{"items":[{"issuer_id":%[1]d,"storage_id":1},{"issuer_id":%[1]d,"storage_id":1}]}`, edgeIssuerIDs[1])))
	duplicateRequest.Header.Set("Authorization", "Bearer "+server.Config.APIToken)
	duplicateResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(duplicateResponse, duplicateRequest)
	if duplicateResponse.Code != http.StatusAccepted {
		t.Fatalf("duplicate-ID batch status = %d, want %d", duplicateResponse.Code, http.StatusAccepted)
	}
	var deduplicated struct {
		Items []struct {
			IssuerID int64  `json:"issuer_id"`
			Status   string `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(duplicateResponse.Body.Bytes(), &deduplicated); err != nil {
		t.Fatal(err)
	}
	if len(deduplicated.Items) != 1 || deduplicated.Items[0].IssuerID != edgeIssuerIDs[1] || deduplicated.Items[0].Status != "busy" {
		t.Fatalf("duplicate-ID batch items = %#v, want one busy result", deduplicated.Items)
	}
}

func TestBatchPublishGroupsOnlySelectedTargets(t *testing.T) {
	server, cfg := newTestServer(t)
	dns, cas := seedAccounts(t, server.DB, "alpha", "beta")
	_, ids := createTestCertificate(t, server.DB, "example.org", dns, cas, []int64{1, 2}, false)
	for _, id := range ids {
		giveIssuerCertificate(t, server.DB, id)
	}
	if _, err := server.DB.ExecContext(t.Context(), `UPDATE jobs SET results='{"1":{"status":"succeeded"}}' WHERE issuer_id=? AND kind='publish'`, ids[1]); err != nil {
		t.Fatal(err)
	}

	body := fmt.Sprintf(`{"items":[{"issuer_id":%[1]d,"storage_id":0},
 {"issuer_id":%[1]d,"storage_id":1},{"issuer_id":%[2]d,"storage_id":2},
 {"issuer_id":%[1]d,"storage_id":2},{"issuer_id":%[1]d,"storage_id":3}]}`, ids[0], ids[1])
	response := certificateRequest(t, server, http.MethodPost, "/v1/issuers/publish", json.RawMessage(body), http.StatusAccepted)

	var batch struct {
		Items []struct {
			ID      int64  `json:"issuer_id"`
			Storage *int64 `json:"storage_id"`
			Job     int64  `json:"job_id"`
			Status  string `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &batch); err != nil {
		t.Fatal(err)
	}
	items := batch.Items
	if len(items) != 5 || items[1].Job == 0 || items[1].Job != items[3].Job || items[2].Job == items[1].Job {
		t.Fatalf("unexpected jobs: %+v", items)
	}
	for i, want := range []struct {
		id, storage int64
		status      string
	}{
		{ids[0], 0, "local_written"}, {ids[0], 1, "queued"}, {ids[1], 2, "queued"}, {ids[0], 2, "queued"}, {ids[0], 3, "storage_not_configured"},
	} {
		item := items[i]
		if item.ID != want.id || item.Storage == nil || *item.Storage != want.storage || item.Status != want.status {
			t.Fatalf("item %d: %+v, want %+v", i, item, want)
		}
	}
	for i, want := range []string{"[1,2]", "[2]"} {
		var pending, first string
		err := server.DB.QueryRowContext(t.Context(), `SELECT json_extract(work,'$.pending_s3'),json_extract(results,'$.1.status') FROM jobs WHERE id=? AND issuer_id=?`, items[i+1].Job, ids[i]).Scan(&pending, &first)
		if err != nil || pending != want || i == 1 && first != "succeeded" {
			t.Fatalf("issuer %d: pending=%s first=%s err=%v", ids[i], pending, first, err)
		}
	}
	if _, err := os.Stat(filepath.Join(cfg.LocalStorage, "alpha", "example.org", "fullchain.pem")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cfg.LocalStorage, "beta")); !os.IsNotExist(err) {
		t.Fatalf("unexpected local export: %v", err)
	}
}

func TestBatchPublishRejectsMissingOrConflictingScope(t *testing.T) {
	for _, body := range []string{`{}`, `{"all":false}`, `{"items":[]}`, `{"items":[{"issuer_id":1}],"all":true}`,
		`{"items":[{"issuer_id":1,"storage_id":-1}]}`, `{"items":[{"issuer_id":1,"storage_id":null}]}`,
		`{"items":[{"issuer_id":1},{"issuer_id":2,"storage_id":0}]}`, `{"all":true,"storage_id":null}`,
		`{"items":[{"issuer_id":1,"storage":2}]}`, `{"items":[{"issuer_id":1}],"storage_id":2}`} {
		t.Run(body, func(t *testing.T) {
			server, _ := newTestServer(t)
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/issuers/publish", strings.NewReader(body))
			request.Header.Set("Authorization", "Bearer "+server.Config.APIToken)
			response := httptest.NewRecorder()
			server.Handler().ServeHTTP(response, request)
			if response.Code != http.StatusBadRequest {
				t.Fatalf("POST /v1/issuers/publish with %s returned %d, want %d", body, response.Code, http.StatusBadRequest)
			}
		})
	}
}

func TestPublishRejectsNegativeStorageID(t *testing.T) {
	server, _ := newTestServer(t)
	certificateRequest(t, server, http.MethodPost, "/v1/issuers/1/publish",
		map[string]int64{"storage_id": -1}, http.StatusBadRequest)
}

func TestLocalPublishLeavesRemoteStorageUntouched(t *testing.T) {
	server, cfg := newTestServer(t)
	dnsID, caIDs := seedAccounts(t, server.DB, "alpha")
	_, issuers := createTestCertificate(t, server.DB, "example.org", dnsID, caIDs, []int64{1}, false)
	issuer := issuers[0]
	giveIssuerCertificate(t, server.DB, issuer)
	const work = `{"pending_s3":[1]}`
	const results = `{"1":{"status":"failed","not_after":200}}`
	if _, err := server.DB.ExecContext(t.Context(), `UPDATE jobs SET status='retry_wait',attempts=2,
 work=?,results=? WHERE issuer_id=? AND kind='publish'`, work, results, issuer); err != nil {
		t.Fatal(err)
	}

	path := "/v1/issuers/" + strconv.FormatInt(issuer, 10) + "/publish"
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(`{"storage_id":0}`))
	request.Header.Set("Authorization", "Bearer "+server.Config.APIToken)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusNoContent {
		t.Fatalf("POST %s status = %d, want %d", path, response.Code, http.StatusNoContent)
	}
	data, err := os.ReadFile(filepath.Join(cfg.LocalStorage, "alpha", "example.org", "fullchain.pem"))
	if err != nil || string(data) != "chain" {
		t.Fatalf("local chain = %q, %v, want chain", data, err)
	}
	var status, gotWork, gotResults string
	var attempts int
	err = server.DB.QueryRowContext(t.Context(), `SELECT status,attempts,work,results
 FROM jobs WHERE issuer_id=? AND kind='publish'`, issuer).Scan(&status, &attempts, &gotWork, &gotResults)
	if err != nil {
		t.Fatal(err)
	}
	if status != "retry_wait" || attempts != 2 || gotWork != work || gotResults != results {
		t.Fatalf("upload job after local write = %q/%d/%s/%s, want unchanged retry", status, attempts, gotWork, gotResults)
	}
}

func TestLocalPublishBatchAllSelectsIssuedCertificates(t *testing.T) {
	server, _ := newTestServer(t)
	dnsID, caIDs := seedAccounts(t, server.DB, "alpha", "beta")
	_, issuers := createTestCertificate(t, server.DB, "local.example.org", dnsID, caIDs, nil, false)
	giveIssuerCertificate(t, server.DB, issuers[0])

	response := certificateRequest(t, server, http.MethodPost, "/v1/issuers/publish",
		map[string]any{"all": true, "storage_id": 0}, http.StatusAccepted)
	var batch struct {
		Items []struct {
			IssuerID int64  `json:"issuer_id"`
			Status   string `json:"status"`
			JobID    *int64 `json:"job_id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &batch); err != nil {
		t.Fatal(err)
	}
	if len(batch.Items) != 1 || batch.Items[0].IssuerID != issuers[0] ||
		batch.Items[0].Status != "local_written" || batch.Items[0].JobID != nil {
		t.Fatalf("batch items = %+v, want one local write for issuer %d", batch.Items, issuers[0])
	}
}

func TestFullPublishKeepsQueuedJobWhenLocalWriteFails(t *testing.T) {
	server, cfg := newTestServer(t)
	dnsID, caIDs := seedAccounts(t, server.DB, "alpha")
	_, issuers := createTestCertificate(t, server.DB, "example.org", dnsID, caIDs, []int64{1}, false)
	issuerID := issuers[0]
	giveIssuerCertificate(t, server.DB, issuerID)
	// A regular file at the CA directory path makes the local write fail.
	if err := os.WriteFile(filepath.Join(cfg.LocalStorage, "alpha"), nil, 0600); err != nil {
		t.Fatal(err)
	}

	path := fmt.Sprintf("/v1/issuers/%d/publish", issuerID)
	response := certificateRequest(t, server, http.MethodPost, path, struct{}{}, http.StatusAccepted)

	var result struct {
		JobID       int64  `json:"job_id"`
		LocalStatus string `json:"local_status"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.JobID == 0 || result.LocalStatus != "local_failed" {
		t.Fatalf("full publication response = %+v, want queued job and local_failed", result)
	}
	var status, work string
	if err := server.DB.QueryRowContext(t.Context(), "SELECT status,work FROM jobs WHERE id=?", result.JobID).
		Scan(&status, &work); err != nil {
		t.Fatal(err)
	}
	if status != "queued" || work != `{"pending_s3":[1]}` {
		t.Fatalf("upload job = %s/%s, want queued for target 1", status, work)
	}
}
