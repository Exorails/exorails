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

func fakeAPI(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var authSeen []string
	mux := http.NewServeMux()
	mux.HandleFunc("/openapi.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{
		  "openapi":"3.0.0",
		  "servers":[{"url":"` + serverURL(r) + `"}],
		  "paths":{
		    "/users/{id}":{"get":{"operationId":"getUser","summary":"Fetch a user","parameters":[{"name":"id","in":"path","required":true,"schema":{"type":"string"}},{"name":"verbose","in":"query","schema":{"type":"boolean"}}]}},
		    "/users":{"post":{"operationId":"createUser","summary":"Create a user","requestBody":{"content":{"application/json":{}}}}}
		  }
		}`))
	})
	mux.HandleFunc("/users/", func(w http.ResponseWriter, r *http.Request) {
		authSeen = append(authSeen, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"` + strings.TrimPrefix(r.URL.Path, "/users/") + `","verbose":"` + r.URL.Query().Get("verbose") + `"}`))
	})
	mux.HandleFunc("/users", func(w http.ResponseWriter, r *http.Request) {
		authSeen = append(authSeen, r.Header.Get("Authorization"))
		body, _ := readAll(r)
		w.WriteHeader(201)
		w.Write([]byte(`{"created":` + body + `}`))
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts, &authSeen
}

func serverURL(r *http.Request) string { return "http://" + r.Host }
func readAll(r *http.Request) (string, error) {
	b := make([]byte, r.ContentLength)
	r.Body.Read(b)
	return string(b), nil
}

func TestHTTPConnectorWithSpec(t *testing.T) {
	srv, auth := fakeAPI(t)
	g := &netguard.Guard{AllowPrivate: true}
	c, _ := Get("http")
	ctx := context.Background()

	cfg, err := c.Validate(Config{"specUrl": srv.URL + "/openapi.json", "authScheme": "bearer", "readOnly": true})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := c.Open(ctx, g, cfg, []byte("tok123"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer sess.Close()
	// Facts carry the operations so Tools() reproduces them without a fetch.
	merged := Config{}
	for k, v := range cfg {
		merged[k] = v
	}
	round, _ := json.Marshal(sess.Facts())
	var factMap map[string]any
	_ = json.Unmarshal(round, &factMap)
	for k, v := range factMap {
		merged[k] = v
	}
	names := map[string]bool{}
	for _, tl := range c.Tools(merged) {
		names[tl.Name] = true
	}
	if !names["getUser"] {
		t.Fatalf("expected getUser tool, got %v", names)
	}
	if names["createUser"] {
		t.Fatalf("read-only must hide the POST operation: %v", names)
	}

	r, err := sess.Call(ctx, "getUser", json.RawMessage(`{"id":"42","verbose":"true"}`))
	if err != nil || r.IsError || !strings.Contains(r.Text, `"id":"42"`) || !strings.Contains(r.Text, `"verbose":"true"`) {
		t.Fatalf("getUser: %v %+v", err, r)
	}
	if len(*auth) == 0 || (*auth)[len(*auth)-1] != "Bearer tok123" {
		t.Fatalf("bearer token not injected: %v", *auth)
	}
	// A write operation is not exposed and cannot be called in read-only.
	if _, err := sess.Call(ctx, "createUser", json.RawMessage(`{}`)); err != ErrUnknownTool {
		t.Fatalf("createUser must be unknown in read-only: %v", err)
	}

	// Writes exposed when read-only is off.
	rw, _ := c.Validate(Config{"specUrl": srv.URL + "/openapi.json", "authScheme": "bearer", "readOnly": false})
	sess2, err := c.Open(ctx, g, rw, []byte("tok123"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess2.Close()
	if r, _ := sess2.Call(ctx, "createUser", json.RawMessage(`{"body":{"name":"Mara"}}`)); r.IsError || !strings.Contains(r.Text, `"name":"Mara"`) {
		t.Fatalf("createUser: %+v", r)
	}
}

func TestHTTPConnectorGeneric(t *testing.T) {
	srv, _ := fakeAPI(t)
	g := &netguard.Guard{AllowPrivate: true}
	c, _ := Get("http")
	ctx := context.Background()
	cfg, err := c.Validate(Config{"baseUrl": srv.URL, "authScheme": "none", "readOnly": true})
	if err != nil {
		t.Fatal(err)
	}
	tools := c.Tools(cfg)
	if len(tools) != 1 || tools[0].Name != "request" {
		t.Fatalf("no-spec connector exposes one request tool, got %+v", tools)
	}
	sess, err := c.Open(ctx, g, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if r, _ := sess.Call(ctx, "request", json.RawMessage(`{"method":"GET","path":"/users/7"}`)); r.IsError || !strings.Contains(r.Text, `"id":"7"`) {
		t.Fatalf("generic get: %+v", r)
	}
	if r, _ := sess.Call(ctx, "request", json.RawMessage(`{"method":"POST","path":"/users"}`)); !r.IsError || !strings.Contains(r.Text, "read-only") {
		t.Fatalf("write method must be refused in read-only: %+v", r)
	}
	if _, err := c.Validate(Config{"authScheme": "bearer"}); err == nil {
		t.Fatal("a base URL or a spec is required")
	}
}

func TestParseOpenAPIYAML(t *testing.T) {
	yaml := `
openapi: 3.0.0
servers:
  - url: https://api.example.com
paths:
  /ping:
    get:
      operationId: ping
      summary: Health check
`
	doc, err := parseOpenAPI([]byte(yaml))
	if err != nil {
		t.Fatal(err)
	}
	ops := doc.operations(true)
	if len(ops) != 1 || ops[0].Name != "ping" || ops[0].Method != "GET" {
		t.Fatalf("yaml ops: %+v", ops)
	}
}
