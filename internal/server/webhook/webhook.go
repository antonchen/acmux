// Package webhook renders and delivers certificate alerts.
package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"text/template"
	"time"

	"acmux/internal/server/config"
)

// Alert supplies both the default JSON payload and the webhook template fields.
type Alert struct {
	Event     string `json:"event"`
	Name      string `json:"name"`
	CA        string `json:"ca"`
	IssuerID  int64  `json:"issuer_id"`
	JobID     int64  `json:"job_id"`
	ErrorCode string `json:"error_code"`
	After     *int64 `json:"not_after"`
}

// Client sends alerts to one endpoint. Its zero value disables delivery.
type Client struct {
	url        string
	httpClient http.Client
	body       any
}

// New compiles the validated configuration before the scheduler starts.
func New(cfg config.Webhook) (*Client, error) {
	w := &Client{url: cfg.URL, httpClient: http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	if cfg.Body == nil {
		return w, nil
	}
	compiled, err := transformBody(cfg.Body, func(s string) (any, error) {
		if !strings.Contains(s, "{{") {
			return s, nil
		}
		return template.New("webhook.body").Parse(s)
	})
	if err != nil {
		return nil, errors.New("invalid template in webhook.body")
	}
	w.body = compiled
	if _, err := w.payload(Alert{}); err != nil {
		return nil, errors.New("cannot render webhook.body with alert fields")
	}
	return w, nil
}

// Send posts a JSON alert without following redirects or exposing the endpoint in errors.
func (w *Client) Send(ctx context.Context, a Alert) error {
	if w == nil || w.url == "" {
		return nil
	}
	data, err := w.payload(a)
	if err != nil {
		return errors.New("render webhook payload")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.url, bytes.NewReader(data))
	if err != nil {
		return errors.New("create webhook request")
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := w.httpClient.Do(req)
	if err != nil {
		return errors.New("send webhook request")
	}
	res.Body.Close()
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("webhook returned HTTP %d", res.StatusCode)
	}
	return nil
}

func (w *Client) payload(a Alert) ([]byte, error) {
	if w.body == nil {
		return json.Marshal(a)
	}
	body, err := transformBody(w.body, func(t *template.Template) (any, error) {
		var out strings.Builder
		err := t.Execute(&out, a)
		return out.String(), err
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(body)
}

func transformBody[T string | *template.Template](value any, transform func(T) (any, error)) (any, error) {
	switch v := value.(type) {
	case T:
		return transform(v)
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			result, err := transformBody(item, transform)
			if err != nil {
				return nil, err
			}
			out[key] = result
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			result, err := transformBody(item, transform)
			if err != nil {
				return nil, err
			}
			out[i] = result
		}
		return out, nil
	default:
		return v, nil
	}
}
