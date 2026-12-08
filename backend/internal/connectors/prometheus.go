package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
)

func init() { register(prometheusConnector{}) }

// prometheusConnector queries the Prometheus HTTP API (also works with
// Thanos, Cortex, Mimir, VictoriaMetrics and Grafana Cloud endpoints).
type prometheusConnector struct{}

func (prometheusConnector) Spec() Spec {
	return Spec{
		Type: "prometheus", Name: "Prometheus", SecretKind: "credentials", SecretOptional: true,
		Description: "Query metrics, series and alerts on your Prometheus (or a compatible endpoint: Thanos, Mimir, VictoriaMetrics, Grafana Cloud). Read-only by nature.",
		SecretLabel: "Credentials", SecretHint: `user:password, a bearer token, or empty`,
		Fields: []Field{
			{Key: "baseUrl", Label: "Prometheus URL", Type: "text", Placeholder: "https://prometheus.example.com", Required: true, Hint: "The root; /api/v1 is added."},
			{Key: "maxSeries", Label: "Series limit", Type: "number", Default: 200, Hint: "Series returned per query (max 2000)."},
		},
		Docs: "/docs/connectors#prometheus",
	}
}

func (prometheusConnector) Validate(cfg Config) (Config, error) {
	base := strings.TrimRight(cfg.str("baseUrl", ""), "/")
	if base == "" {
		return nil, errors.New("baseUrl is required")
	}
	if !hasHTTPScheme(base) {
		return nil, errors.New("baseUrl must be an https URL")
	}
	base = strings.TrimSuffix(base, "/api/v1")
	return Config{"baseUrl": base, "maxSeries": cfg.integer("maxSeries", 200, 1, 2000), "readOnly": true}, nil
}

func (prometheusConnector) Tools(cfg Config) []model.ToolSnapshot {
	return []model.ToolSnapshot{
		tool("query", "Instant query", "Evaluate a PromQL expression now (or at `time`, RFC3339 or unix).", `{"type":"object","properties":{"promql":{"type":"string"},"time":{"type":"string"}},"required":["promql"]}`, true, false),
		tool("query_range", "Range query", "Evaluate a PromQL expression over a range. `start`/`end` RFC3339 or unix, `step` like 60s.", `{"type":"object","properties":{"promql":{"type":"string"},"start":{"type":"string"},"end":{"type":"string"},"step":{"type":"string"}},"required":["promql","start","end"]}`, true, false),
		tool("series", "Find series", "Series matching label selectors, e.g. up{job=\"api\"}.", `{"type":"object","properties":{"match":{"type":"array","items":{"type":"string"}},"start":{"type":"string"},"end":{"type":"string"}},"required":["match"]}`, true, false),
		tool("labels", "Label names or values", "Label names, or the values of one label when `label` is given.", `{"type":"object","properties":{"label":{"type":"string"},"match":{"type":"string"}}}`, true, false),
		tool("alerts", "Active alerts", "Firing and pending alerts.", `{"type":"object","properties":{}}`, true, false),
		tool("targets", "Scrape targets", "Targets with health and last scrape.", `{"type":"object","properties":{"state":{"type":"string","description":"active or dropped"}}}`, true, false),
	}
}

type promSession struct {
	h   *httpBase
	cfg Config
}

func (prometheusConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	h, err := newHTTPBase(g, cfg.str("baseUrl", ""), 30*time.Second)
	if err != nil {
		return nil, err
	}
	if cred := strings.TrimSpace(string(secret)); cred != "" {
		if i := strings.Index(cred, ":"); i > 0 && !strings.HasPrefix(cred, "ey") {
			h.header["Authorization"] = "Basic " + basicToken(cred[:i], cred[i+1:])
		} else {
			h.header["Authorization"] = "Bearer " + cred
		}
	}
	s := &promSession{h: h, cfg: cfg}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.Ping(pctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *promSession) Facts() map[string]any { return map[string]any{} }
func (s *promSession) Ping(ctx context.Context) error {
	var out struct {
		Status string `json:"status"`
	}
	if err := s.h.getJSON(ctx, "/api/v1/query", url.Values{"query": {"1"}}, &out); err != nil {
		return err
	}
	if out.Status != "success" {
		return errors.New("unexpected answer from the Prometheus API")
	}
	return nil
}
func (s *promSession) Close() error { return nil }

func (s *promSession) api(ctx context.Context, path string, q url.Values) (*Result, error) {
	var out struct {
		Status    string          `json:"status"`
		Data      json.RawMessage `json:"data"`
		ErrorType string          `json:"errorType"`
		Error     string          `json:"error"`
		Warnings  []string        `json:"warnings"`
	}
	// Errors come back as 4xx/5xx with the same envelope; decode it first so
	// the agent sees the errorType and message rather than a bare status.
	st, data, err := s.h.do(ctx, "GET", path, q, nil, nil)
	if err != nil {
		return errResult("%v", err), nil
	}
	if json.Unmarshal(data, &out) != nil || out.Status == "" {
		if st >= 300 {
			return errResult("%v", httpErr(st, data)), nil
		}
		return errResult("unexpected answer from the Prometheus API"), nil
	}
	if out.Status != "success" {
		return errResult("%s: %s", out.ErrorType, out.Error), nil
	}
	text := pretty(out.Data)
	if len(out.Warnings) > 0 {
		text = "warnings: " + strings.Join(out.Warnings, "; ") + "\n" + text
	}
	return &Result{Text: text}, nil
}

func (s *promSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	limit := fmt.Sprint(s.cfg.integer("maxSeries", 200, 1, 2000))
	switch name {
	case "query":
		expr := strings.TrimSpace(a.str("promql"))
		if expr == "" {
			return errResult("promql is required"), nil
		}
		q := url.Values{"query": {expr}, "limit": {limit}}
		if t := a.str("time"); t != "" {
			q.Set("time", t)
		}
		return s.api(ctx, "/api/v1/query", q)
	case "query_range":
		expr := strings.TrimSpace(a.str("promql"))
		if expr == "" || a.str("start") == "" || a.str("end") == "" {
			return errResult("promql, start and end are required"), nil
		}
		step := a.str("step")
		if step == "" {
			step = "60s"
		}
		return s.api(ctx, "/api/v1/query_range", url.Values{"query": {expr}, "start": {a.str("start")}, "end": {a.str("end")}, "step": {step}, "limit": {limit}})
	case "series":
		matches := a.strings("match")
		if len(matches) == 0 {
			return errResult("match is required"), nil
		}
		q := url.Values{"match[]": matches, "limit": {limit}}
		if v := a.str("start"); v != "" {
			q.Set("start", v)
		}
		if v := a.str("end"); v != "" {
			q.Set("end", v)
		}
		return s.api(ctx, "/api/v1/series", q)
	case "labels":
		q := url.Values{"limit": {limit}}
		if m := a.str("match"); m != "" {
			q.Set("match[]", m)
		}
		if l := strings.TrimSpace(a.str("label")); l != "" {
			return s.api(ctx, "/api/v1/label/"+url.PathEscape(l)+"/values", q)
		}
		return s.api(ctx, "/api/v1/labels", q)
	case "alerts":
		return s.api(ctx, "/api/v1/alerts", nil)
	case "targets":
		q := url.Values{}
		if st := a.str("state"); st != "" {
			q.Set("state", st)
		}
		return s.api(ctx, "/api/v1/targets", q)
	}
	return nil, ErrUnknownTool
}
