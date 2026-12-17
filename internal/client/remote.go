package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"acmux/internal/protocol"
)

var transport = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type remoteError struct {
	status int
	retry  time.Time
}

func (e *remoteError) Error() string { return fmt.Sprintf("order request failed (HTTP %d)", e.status) }

type orderError struct {
	code  string
	retry time.Time
}

func (e *orderError) Error() string { return "order failed: " + e.code }

func (s *session) request(ctx context.Context, method, path string, body any) ([]byte, time.Time, error) {
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return nil, time.Time{}, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, s.cfg.Server.Endpoint+"/v1/ip/orders"+path, bytes.NewReader(data))
	if err != nil {
		return nil, time.Time{}, err
	}
	req.Header.Set("Authorization", "Bearer "+s.cfg.Server.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := transport.Do(req)
	if err != nil {
		return nil, time.Time{}, &remoteError{}
	}
	defer resp.Body.Close()
	retry := protocol.RetryAfter(resp.Header.Get("Retry-After"), time.Now())
	if resp.StatusCode/100 != 2 {
		return nil, retry, &remoteError{status: resp.StatusCode, retry: retry}
	}
	data, err = io.ReadAll(resp.Body)
	if err != nil {
		return nil, retry, &remoteError{retry: retry}
	}
	return data, retry, nil
}

func (s *session) release(ctx context.Context) error {
	_, _, err := s.request(ctx, http.MethodDelete, "/"+s.id, nil)
	var remote *remoteError
	if errors.As(err, &remote) && remote.status == 404 {
		return nil
	}
	return err
}

func (s *session) releaseReceived(ctx context.Context) {
	// A lost receipt is covered by the remote expiry. Local installation must
	// remain possible after the service goes offline.
	if err := s.release(ctx); err != nil {
		slog.Warn("order release deferred to expiry", "name", s.Name)
	}
}

func (s *session) finish(ctx context.Context) error {
	s.releaseReceived(ctx)
	s.state.Released = true
	if err := s.save(); err != nil {
		return err
	}
	return s.install(ctx)
}

func (s *session) step(ctx context.Context) (time.Duration, error) {
	path := "/" + s.id
	if s.state.Received {
		return 0, s.finish(ctx)
	}
	var data []byte
	var err error
	var retry time.Time
	if !s.state.Submitted {
		csr, err := os.ReadFile(filepath.Join(s.pending, "request.pem"))
		if err != nil {
			return 0, err
		}
		req := protocol.Request{ID: s.id, Account: s.state.Account, CSR: string(csr)}
		if _, _, err := s.request(ctx, http.MethodPost, "", req); err != nil {
			var remote *remoteError
			if errors.As(err, &remote) && remote.status == 400 {
				return 0, errors.Join(err, os.RemoveAll(s.pending))
			}
			return 0, err
		}
		s.state.Submitted = true
		return s.cfg.Poll, s.save()
	}
	data, retry, err = s.request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return 0, err
	}
	var order protocol.Order
	if json.Unmarshal(data, &order) != nil || order.ID != s.id {
		return 0, errors.New("invalid order response")
	}
	switch order.Status {
	case protocol.AwaitingChallenge:
		ready, err := s.prepare(ctx, order.Challenges)
		if err != nil {
			cleanup := s.clean(ctx)
			release := s.release(ctx)
			if cleanup == nil && release == nil {
				return 0, errors.Join(err, os.RemoveAll(s.pending))
			}
			return 0, errors.Join(err, cleanup, release)
		}
		_, _, err = s.request(ctx, http.MethodPost, path+"/ready", ready)
		var remote *remoteError
		if errors.As(err, &remote) && remote.status == 409 {
			return s.cfg.Poll, nil
		}
		if err != nil {
			return 0, err
		}
	case protocol.Finalizing, protocol.Succeeded, protocol.Failed:
		if err := s.clean(ctx); err != nil {
			return 0, err
		}
		if order.Status == protocol.Failed {
			if err := s.release(ctx); err != nil {
				return 0, err
			}
			code := "ca_error"
			if order.ErrorCode != nil {
				code = *order.ErrorCode
			}
			if code == "unsupported_challenge" || code == "rejected" {
				return 0, errors.Join(errors.New("CA rejected IP request"), os.RemoveAll(s.pending))
			}
			return 0, &orderError{code: code, retry: retry}
		}
		if order.Status == protocol.Succeeded {
			chain, _, err := s.request(ctx, http.MethodGet, path+"/certificate", nil)
			if err != nil {
				return 0, err
			}
			if err := write(filepath.Join(s.pending, chainFile), chain, 0600); err != nil {
				return 0, err
			}
			if _, err := s.verify(s.pending); err != nil {
				return 0, err
			}
			s.state.Received = true
			if err := s.save(); err != nil {
				return 0, err
			}
			return 0, s.finish(ctx)
		}
	case protocol.Ordering, protocol.Validating:
	default:
		return 0, errors.New("unknown order state")
	}
	return s.cfg.Poll, nil
}

func (s *session) resume(ctx context.Context) error {
	delays := []time.Duration{10 * time.Second, 15 * time.Second, 25 * time.Second}
	wait := time.Until(s.state.Next)
	for {
		if wait > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
		pause, err := s.step(ctx)
		if err == nil {
			if pause == 0 {
				return nil
			}
			wait = pause
			continue
		}
		var remote *remoteError
		var order *orderError
		var retry time.Time
		var restart bool
		switch {
		case errors.As(err, &order):
			retry, restart = order.retry, true
		case errors.As(err, &remote):
			if remote.status != 0 && remote.status < 500 && remote.status != 429 && remote.status != 404 && remote.status != 408 {
				return err
			}
			retry, restart = remote.retry, remote.status == 404
		default:
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if s.state.Retries >= len(delays) {
			s.state.Retries = 0
			s.state.Next = retry
			return errors.Join(err, s.save())
		}
		next := time.Now().Add(delays[s.state.Retries])
		if retry.After(next) {
			next = retry
		}
		retries := s.state.Retries + 1
		if restart && !s.state.Received {
			if err := s.clean(ctx); err != nil {
				return err
			}
			if err := os.RemoveAll(s.pending); err != nil {
				return err
			}
			if err := s.start(); err != nil {
				return err
			}
		}
		s.state.Retries = retries
		s.state.Next = next
		if err := s.save(); err != nil {
			return err
		}
		wait = time.Until(next)
	}
}
