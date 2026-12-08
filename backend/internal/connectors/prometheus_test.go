package connectors

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

func fakePrometheus(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var auth []string
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, data string) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"success","data":` + data + `}`))
	}
	mux.HandleFunc("/api/v1/query", func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		q := r.URL.Query().Get("query")
		if q == "bad(" {
			w.WriteHeader(400)
			w.Write([]byte(`{"status":"error","errorType":"bad_data","error":"parse error: unclosed left parenthesis"}`))
			return
		}
		ok(w, `{"resultType":"vector","result":[{"metric":{"__name__":"up","job":"api"},"value":[1700000000,"1"]}]}`)
	})
	mux.HandleFunc("/api/v1/query_range", func(w http.ResponseWriter, r *http.Request) {
		ok(w, `{"resultType":"matrix","result":[{"metric":{"job":"api"},"values":[[1700000000,"1"],[1700000060,"1"]]}],"step":"`+r.URL.Query().Get("step")+`"}`)
	})
	mux.HandleFunc("/api/v1/series", func(w http.ResponseWriter, r *http.Request) {
		ok(w, `[{"__name__":"up","job":"api","matches":`+jsonList(r.URL.Query()["match[]"])+`}]`)
	})
	mux.HandleFunc("/api/v1/labels", func(w http.ResponseWriter, r *http.Request) { ok(w, `["__name__","job"]`) })
	mux.HandleFunc("/api/v1/label/job/values", func(w http.ResponseWriter, r *http.Request) { ok(w, `["api","web"]`) })
	mux.HandleFunc("/api/v1/alerts", func(w http.ResponseWriter, r *http.Request) {
		ok(w, `{"alerts":[{"labels":{"alertname":"HighErrorRate"},"state":"firing"}]}`)
	})
	mux.HandleFunc("/api/v1/targets", func(w http.ResponseWriter, r *http.Request) {
		ok(w, `{"activeTargets":[{"health":"up","scrapeUrl":"http://10.0.0.1:9100/metrics"}],"state":"`+r.URL.Query().Get("state")+`"}`)
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts, &auth
}

func jsonList(v []string) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestPrometheusConnector(t *testing.T) {
	srv, auth := fakePrometheus(t)
	g := &netguard.Guard{AllowPrivate: true}
	c, _ := Get("prometheus")
	ctx := context.Background()

	if _, err := c.Validate(Config{}); err == nil {
		t.Fatal("baseUrl is required")
	}
	cfg, err := c.Validate(Config{"baseUrl": srv.URL + "/api/v1", "maxSeries": 10})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.str("baseUrl", "") != srv.URL {
		t.Fatalf("/api/v1 suffix must be stripped: %v", cfg["baseUrl"])
	}
	// No credential is fine (SecretOptional).
	sess, err := c.Open(ctx, g, cfg, nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer sess.Close()
	call := func(tool, args string) *Result {
		t.Helper()
		r, err := sess.Call(ctx, tool, json.RawMessage(args))
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		return r
	}
	if r := call("query", `{"promql":"up"}`); r.IsError || !strings.Contains(r.Text, `"__name__": "up"`) {
		t.Fatalf("query: %+v", r)
	}
	if r := call("query", `{"promql":"bad("}`); !r.IsError || !strings.Contains(r.Text, "bad_data") {
		t.Fatalf("error envelope: %+v", r)
	}
	if r := call("query_range", `{"promql":"up","start":"2026-01-01T00:00:00Z","end":"2026-01-01T01:00:00Z","step":"30s"}`); r.IsError || !strings.Contains(r.Text, `"step": "30s"`) || !strings.Contains(r.Text, "matrix") {
		t.Fatalf("query_range: %+v", r)
	}
	if r := call("query_range", `{"promql":"up"}`); !r.IsError {
		t.Fatalf("query_range needs start/end: %+v", r)
	}
	if r := call("series", `{"match":["up{job=\"api\"}"]}`); r.IsError || !strings.Contains(r.Text, `up{job=\"api\"}`) {
		t.Fatalf("series: %+v", r)
	}
	if r := call("labels", `{}`); r.IsError || !strings.Contains(r.Text, "__name__") {
		t.Fatalf("labels: %+v", r)
	}
	if r := call("labels", `{"label":"job"}`); r.IsError || !strings.Contains(r.Text, `"web"`) {
		t.Fatalf("label values: %+v", r)
	}
	if r := call("alerts", `{}`); r.IsError || !strings.Contains(r.Text, "HighErrorRate") {
		t.Fatalf("alerts: %+v", r)
	}
	if r := call("targets", `{"state":"active"}`); r.IsError || !strings.Contains(r.Text, `"state": "active"`) {
		t.Fatalf("targets: %+v", r)
	}

	// Credential detection: user:password → Basic, token → Bearer.
	if _, err := c.Open(ctx, g, cfg, []byte("prom:secret")); err != nil {
		t.Fatal(err)
	}
	if last := (*auth)[len(*auth)-1]; !strings.HasPrefix(last, "Basic ") {
		t.Fatalf("user:password must become Basic, got %q", last)
	}
	if _, err := c.Open(ctx, g, cfg, []byte("eyJhbGciOiJIUzI1NiJ9.abc:def")); err != nil {
		t.Fatal(err)
	}
	if last := (*auth)[len(*auth)-1]; last != "Bearer eyJhbGciOiJIUzI1NiJ9.abc:def" {
		t.Fatalf("a JWT with a colon must stay Bearer, got %q", last)
	}
	if _, err := c.Open(ctx, g, cfg, []byte("glc_token123")); err != nil {
		t.Fatal(err)
	}
	if last := (*auth)[len(*auth)-1]; last != "Bearer glc_token123" {
		t.Fatalf("token must become Bearer, got %q", last)
	}
}
