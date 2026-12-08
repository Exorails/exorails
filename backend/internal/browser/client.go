package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/browserd"
)

// WorkerError represents an error returned by browserd with its machine code.
type WorkerError struct {
	Status int
	Code   string
	Msg    string
}

func (e *WorkerError) Error() string {
	if e.Msg != "" {
		return e.Msg
	}
	return fmt.Sprintf("browser worker HTTP %d (%s)", e.Status, e.Code)
}

// Client talks to a dedicated browserd worker over its internal control API.
type Client struct {
	BaseURL string
	Secret  string
	HTTP    *http.Client
}

func NewClient(baseURL, secret string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Secret:  secret,
		HTTP:    &http.Client{Timeout: 45 * time.Second},
	}
}

func (c *Client) do(ctx context.Context, method, path string, reqBody, dst any) error {
	if c.BaseURL == "" {
		return errors.New("browser worker is not configured")
	}
	var body io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+c.Secret)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var we struct {
			Code  string `json:"code"`
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &we)
		if we.Error == "" {
			we.Error = strings.TrimSpace(string(raw))
		}
		return &WorkerError{Status: resp.StatusCode, Code: we.Code, Msg: we.Error}
	}
	if dst != nil && len(raw) > 0 {
		return json.Unmarshal(raw, dst)
	}
	return nil
}

func (c *Client) Health(ctx context.Context) (ok bool, sessions int, err error) {
	var out struct {
		OK       bool `json:"ok"`
		Sessions int  `json:"sessions"`
	}
	if err := c.do(ctx, http.MethodGet, "/internal/health", nil, &out); err != nil {
		return false, 0, err
	}
	return out.OK, out.Sessions, nil
}

func (c *Client) ListSessions(ctx context.Context) ([]browserd.SessionInfo, error) {
	var out struct {
		Sessions []browserd.SessionInfo `json:"sessions"`
	}
	if err := c.do(ctx, http.MethodGet, "/internal/sessions", nil, &out); err != nil {
		return nil, err
	}
	return out.Sessions, nil
}

func (c *Client) Wake(ctx context.Context, profileID, storageKey string, dek []byte, pol browserd.DomainPolicy, label string) (browserd.SessionInfo, error) {
	var out browserd.SessionInfo
	err := c.do(ctx, http.MethodPost, "/internal/sessions/"+url.PathEscape(profileID)+"/wake", map[string]any{
		"storageKey": storageKey,
		"dekBase64":  base64.StdEncoding.EncodeToString(dek),
		"policy":     pol,
		"label":      label,
	}, &out)
	return out, err
}

func (c *Client) Exec(ctx context.Context, profileID string, req browserd.ExecRequest) (browserd.ExecResult, error) {
	var out browserd.ExecResult
	err := c.do(ctx, http.MethodPost, "/internal/sessions/"+url.PathEscape(profileID)+"/exec", req, &out)
	return out, err
}

func (c *Client) UpdatePolicy(ctx context.Context, profileID string, pol browserd.DomainPolicy) error {
	return c.do(ctx, http.MethodPost, "/internal/sessions/"+url.PathEscape(profileID)+"/policy", pol, nil)
}

func (c *Client) Hibernate(ctx context.Context, profileID string) (browserd.HibernateResult, error) {
	var out browserd.HibernateResult
	err := c.do(ctx, http.MethodPost, "/internal/sessions/"+url.PathEscape(profileID)+"/hibernate", nil, &out)
	return out, err
}

func (c *Client) Reset(ctx context.Context, profileID, storageKey string) error {
	q := ""
	if storageKey != "" {
		q = "?storageKey=" + url.QueryEscape(storageKey)
	}
	return c.do(ctx, http.MethodDelete, "/internal/sessions/"+url.PathEscape(profileID)+q, nil, nil)
}
