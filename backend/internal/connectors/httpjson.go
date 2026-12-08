package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// httpBase is the shared plumbing of the HTTP/JSON connectors (ClickHouse,
// Elasticsearch, Kubernetes, Prometheus, GraphQL): a guarded client, a base
// URL and an authorization header applied to every request.
type httpBase struct {
	client *http.Client
	g      Dialer
	base   string
	header map[string]string // e.g. Authorization: Bearer …
	// limit bounds an answer read by do; 0 means MaxOutput.
	limit int64
}

func newHTTPBase(g Dialer, base string, timeout time.Duration) (*httpBase, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return nil, errors.New("a base URL is required")
	}
	if !hasHTTPScheme(base) {
		return nil, errors.New("the URL must start with https://")
	}
	if _, err := g.ValidateURL(base); err != nil {
		return nil, err
	}
	return &httpBase{client: guardedClient(g, timeout), g: g, base: base, header: map[string]string{}}, nil
}

// guardedClient is an HTTP client on the dialer. A redirect the dialer
// refuses is marked, so that a caller can tell it from a network failure.
func guardedClient(g Dialer, timeout time.Duration) *http.Client {
	return &http.Client{Transport: g.Transport(), Timeout: timeout, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if err := g.CheckRedirect(req, via); err != nil {
			return &refusedRedirect{err}
		}
		return nil
	}}
}

type refusedRedirect struct{ err error }

func (r *refusedRedirect) Error() string { return "redirect refused: " + r.err.Error() }
func (r *refusedRedirect) Unwrap() error { return r.err }

// basicFromURL moves user:password out of a URL into a Basic header.
func (h *httpBase) basicFromURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	if u.User != nil {
		pw, _ := u.User.Password()
		h.header["Authorization"] = "Basic " + basicToken(u.User.Username(), pw)
		u.User = nil
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// do sends a request with the base headers and returns status and body
// (bounded by limit). Transport errors never carry the URL.
func (h *httpBase) do(ctx context.Context, method, path string, q url.Values, body []byte, extra map[string]string) (int, []byte, error) {
	full := h.base + path
	if len(q) > 0 {
		sep := "?"
		if strings.Contains(full, "?") {
			sep = "&"
		}
		full += sep + q.Encode()
	}
	if _, err := h.g.ValidateURL(full); err != nil {
		return 0, nil, err
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, full, rd)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", "Exorails-Connector/1")
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range h.header {
		req.Header.Set(k, v)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	res, err := h.client.Do(req)
	if err != nil {
		return 0, nil, errors.New("the server could not be reached")
	}
	defer res.Body.Close()
	limit := h.limit
	if limit <= 0 {
		limit = MaxOutput
	}
	data, _ := io.ReadAll(io.LimitReader(res.Body, limit))
	return res.StatusCode, data, nil
}

// fetch is do for documents: it reads up to max bytes (max ≤ 0: the
// connector's limit) and says whether there was more. target is a path
// relative to the base URL, or an absolute URL (a Graph nextLink or
// deltaLink, a download): either way it goes through the dialer's
// ValidateURL, and the base headers, which carry the credential, go only to
// the base URL's own scheme and host. Errors never carry the URL; a
// non-2xx status is returned as is, for the caller to classify.
func (h *httpBase) fetch(ctx context.Context, method, target string, q url.Values, body []byte, max int64, extra map[string]string) (status int, data []byte, hdr http.Header, truncated bool, err error) {
	return h.fetchWith(ctx, method, target, q, body, max, extra, h.header)
}

// fetchWith is fetch with the credential headers given per request (the
// document client resolves its bearer on each one).
func (h *httpBase) fetchWith(ctx context.Context, method, target string, q url.Values, body []byte, max int64, extra, auth map[string]string) (int, []byte, http.Header, bool, error) {
	tu, err := url.Parse(target)
	if err != nil {
		return 0, nil, nil, false, &ProviderError{Kind: ErrKindInvalid, Msg: "the address was refused"}
	}
	absolute := tu.IsAbs()
	full := target
	if !absolute {
		full = h.base + target
	}
	if len(q) > 0 {
		sep := "?"
		if strings.Contains(full, "?") {
			sep = "&"
		}
		full += sep + q.Encode()
	}
	u, err := h.g.ValidateURL(full)
	if err != nil {
		return 0, nil, nil, false, &ProviderError{Kind: ErrKindInvalid, Msg: "the address was refused"}
	}
	if max <= 0 {
		max = h.limit
		if max <= 0 {
			max = MaxOutput
		}
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return 0, nil, nil, false, &ProviderError{Kind: ErrKindInvalid, Msg: "the request could not be built"}
	}
	req.Header.Set("User-Agent", "Exorails-Connector/1")
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if !absolute || sameOrigin(u, h.base) {
		for k, v := range auth {
			req.Header.Set(k, v)
		}
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	res, err := h.client.Do(req)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return 0, nil, nil, false, cerr
		}
		var rr *refusedRedirect
		if errors.As(err, &rr) || errors.Is(err, netguard.ErrBlocked) {
			return 0, nil, nil, false, &ProviderError{Kind: ErrKindInvalid, Msg: "the address was refused"}
		}
		return 0, nil, nil, false, &ProviderError{Kind: ErrKindTransient, Msg: "the server could not be reached"}
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return 0, nil, nil, false, cerr
		}
		return 0, nil, nil, false, &ProviderError{Status: res.StatusCode, Kind: ErrKindTransient, Msg: "the answer was cut off"}
	}
	truncated := int64(len(data)) > max
	if truncated {
		data = data[:max]
	}
	return res.StatusCode, data, res.Header, truncated, nil
}

// sameOrigin reports whether u has the scheme and host of the base URL.
func sameOrigin(u *url.URL, base string) bool {
	b, err := url.Parse(base)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Scheme, b.Scheme) && strings.EqualFold(u.Host, b.Host)
}

// getJSON decodes a JSON GET into out; non-2xx is an error carrying the body's message.
func (h *httpBase) getJSON(ctx context.Context, path string, q url.Values, out any) error {
	st, data, err := h.do(ctx, http.MethodGet, path, q, nil, nil)
	if err != nil {
		return err
	}
	if st >= 300 {
		return httpErr(st, data)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

// pretty renders JSON bytes indented and bounded.
func pretty(data []byte) string {
	var v any
	if json.Unmarshal(data, &v) != nil {
		return clipOutput(string(data))
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return clipOutput(string(data))
	}
	return clipOutput(string(b))
}

func basicToken(user, pw string) string {
	return b64(user + ":" + pw)
}
