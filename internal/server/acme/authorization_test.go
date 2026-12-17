package acme

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	upstream "golang.org/x/crypto/acme"
)

func authorizationClient(t *testing.T, handler http.HandlerFunc) (*upstream.Client, *httptest.Server) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Replay-Nonce", rand.Text())
		if r.URL.Path == "/directory" {
			writeResponse(t, w, fmt.Sprintf(`{"newOrder":"http://%s/order"}`, r.Host))
			return
		}
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	c := client(server.URL+"/directory", key)
	c.KID = upstream.KeyID(server.URL + "/account")
	return c, server
}

func writeResponse(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	if _, err := fmt.Fprint(w, body); err != nil {
		t.Error(err)
	}
}

func TestResumedDNSAuthorizationHonorsFirstRetryAfter(t *testing.T) {
	var received bool
	c, server := authorizationClient(t, func(w http.ResponseWriter, r *http.Request) {
		if received {
			writeResponse(t, w, `{"status":"valid"}`)
			return
		}
		received = true
		w.Header().Set("Retry-After", "60")
		writeResponse(t, w, `{"status":"pending","challenges":[{"type":"dns-01","status":"processing"}]}`)
	})
	urls := []string{server.URL + "/resumed"}
	authorizations := DNSAuthorizations(c, urls)
	pending, err := authorizations.Challenges(t.Context())
	if err != nil || len(pending) != 0 {
		t.Fatalf("resumed challenges = %d, error = %v", len(pending), err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 2500*time.Millisecond)
	defer cancel()
	if err := authorizations.Wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait error = %v", err)
	}
}

func TestDNSAuthorizationsRespectIndependentRetryTimes(t *testing.T) {
	var submissions int
	first := make(map[string]time.Time)
	var completed []string
	c, server := authorizationClient(t, func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch path {
		case "/challenge":
			submissions++
			writeResponse(t, w, `{"status":"processing"}`)
		case "/slow", "/fast":
			if first[path].IsZero() {
				first[path] = time.Now()
				if path == "/slow" {
					w.Header().Set("Retry-After", "4")
				}
				writeResponse(t, w, `{"status":"pending","challenges":[{"type":"dns-01","status":"processing","error":{"type":"dns"}}]}`)
				return
			}
			if elapsed := time.Since(first[path]); elapsed < 2*time.Second || path == "/slow" && elapsed < 4*time.Second {
				t.Errorf("early poll of %s after %v", path, elapsed)
			}
			completed = append(completed, path)
			writeResponse(t, w, `{"status":"valid"}`)
		default:
			http.NotFound(w, r)
		}
	})
	challenge := &upstream.Challenge{URI: server.URL + "/challenge", Type: "dns-01"}

	if err := Confirm(t.Context(), c, []Pending{{Challenge: challenge}}); err != nil {
		t.Fatal(err)
	}
	authorizations := DNSAuthorizations(c, []string{server.URL + "/slow", server.URL + "/fast"})
	if err := authorizations.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	server.Close()

	if submissions != 1 || len(completed) != 2 || completed[0] != "/fast" {
		t.Fatalf("submissions = %d, completion order = %v", submissions, completed)
	}
}
