package client

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestExhaustedOrderPreservesRateLimit(t *testing.T) {
	retry := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Retry-After", retry.Format(http.TimeFormat))
		if _, err := io.WriteString(w, `{"request_id":"test","status":"failed","error_code":"rate_limited"}`); err != nil {
			t.Errorf("write order response: %v", err)
		}
	}))
	defer server.Close()
	s := session{cfg: &Config{}, id: "test", pending: t.TempDir(), state: progress{Submitted: true, Retries: 3}}
	s.cfg.Server.Endpoint = server.URL

	err := s.resume(t.Context())

	var order *orderError
	if !errors.As(err, &order) || order.code != "rate_limited" || !s.state.Next.Equal(retry) {
		t.Fatalf("order failure = %v, next = %v", err, s.state.Next)
	}
}
