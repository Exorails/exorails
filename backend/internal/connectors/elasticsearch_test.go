package connectors

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// fakeElastic emulates the subset of the Elasticsearch REST API the
// connector uses; it accepts Basic elastic:pw or ApiKey abc.
func fakeElastic(t *testing.T, docs map[string]string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	authorized := func(r *http.Request) bool {
		if u, p, ok := r.BasicAuth(); ok {
			return u == "elastic" && p == "pw"
		}
		return r.Header.Get("Authorization") == "ApiKey abc"
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r) {
			w.WriteHeader(401)
			w.Write([]byte(`{"error":{"type":"security_exception","reason":"unable to authenticate user"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case p == "/":
			w.Write([]byte(`{"name":"node-1","version":{"number":"8.15.0"}}`))
		case p == "/_cluster/health":
			w.Write([]byte(`{"cluster_name":"c1","status":"green","number_of_nodes":3}`))
		case strings.HasPrefix(p, "/_cat/indices"):
			w.Write([]byte(`[{"index":"products","health":"green","status":"open","docs.count":"2","store.size":"12kb"}]`))
		case p == "/products/_search" && r.Method == "POST":
			body, _ := io.ReadAll(r.Body)
			w.Write([]byte(`{"hits":{"total":{"value":2},"hits":[{"_id":"1","_source":{"name":"widget"}}]},"echo":` + string(body) + `}`))
		case p == "/products/_count" && r.Method == "POST":
			w.Write([]byte(`{"count":2}`))
		case p == "/products/_mapping":
			w.Write([]byte(`{"products":{"mappings":{"properties":{"name":{"type":"text"}}}}}`))
		case strings.HasPrefix(p, "/products/_doc"):
			id := strings.TrimPrefix(p, "/products/_doc/")
			switch r.Method {
			case "GET":
				if v, ok := docs[id]; ok {
					w.Write([]byte(`{"_id":"` + id + `","found":true,"_source":` + v + `}`))
				} else {
					w.WriteHeader(404)
					w.Write([]byte(`{"_id":"` + id + `","found":false}`))
				}
			case "PUT", "POST":
				body, _ := io.ReadAll(r.Body)
				if id == "" || id == "_doc" {
					id = "auto"
				}
				docs[id] = string(body)
				w.WriteHeader(201)
				w.Write([]byte(`{"_id":"` + id + `","result":"created"}`))
			case "DELETE":
				delete(docs, id)
				w.Write([]byte(`{"_id":"` + id + `","result":"deleted"}`))
			}
		default:
			w.WriteHeader(404)
			w.Write([]byte(`{"error":"no handler"}`))
		}
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func TestElasticsearchConnector(t *testing.T) {
	docs := map[string]string{"1": `{"name":"widget"}`}
	srv := fakeElastic(t, docs)
	g := &netguard.Guard{AllowPrivate: true}
	c, _ := Get("elasticsearch")
	ctx := context.Background()
	withAuth := strings.Replace(srv.URL, "http://", "http://elastic:pw@", 1)

	cfg, _ := c.Validate(Config{"readOnly": true, "maxHits": 10})
	names := toolNames(c.Tools(cfg))
	if names["index_document"] || names["delete_document"] {
		t.Fatalf("read-only hides writes: %v", names)
	}
	sess, err := c.Open(ctx, g, cfg, []byte(withAuth))
	if err != nil {
		t.Fatalf("open with basic auth in URL: %v", err)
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
	if r := call("search", `{"index":"products","query":{"match":{"name":"widget"}},"size":5,"fields":["name"]}`); r.IsError || !strings.Contains(r.Text, `"widget"`) || !strings.Contains(r.Text, `"size": 5`) {
		t.Fatalf("search: %+v", r)
	}
	if r := call("count", `{"index":"products"}`); r.IsError || !strings.Contains(r.Text, `"count": 2`) {
		t.Fatalf("count: %+v", r)
	}
	if r := call("get", `{"index":"products","id":"1"}`); r.IsError || !strings.Contains(r.Text, "widget") {
		t.Fatalf("get: %+v", r)
	}
	if r := call("get", `{"index":"products","id":"missing"}`); !r.IsError || !strings.Contains(r.Text, "not found") {
		t.Fatalf("missing doc: %+v", r)
	}
	if r := call("indices", `{}`); r.IsError || !strings.Contains(r.Text, "products") || !strings.Contains(r.Text, "green") {
		t.Fatalf("indices: %+v", r)
	}
	if r := call("mapping", `{"index":"products"}`); r.IsError || !strings.Contains(r.Text, `"type": "text"`) {
		t.Fatalf("mapping: %+v", r)
	}
	if r := call("cluster_health", `{}`); r.IsError || !strings.Contains(r.Text, `"status": "green"`) {
		t.Fatalf("cluster_health: %+v", r)
	}
	if r := call("search", `{"index":"_internal"}`); !r.IsError {
		t.Fatalf("system index names must be refused: %+v", r)
	}
	if r := call("delete_document", `{"index":"products","id":"1"}`); !r.IsError || !strings.Contains(r.Text, "read-only") {
		t.Fatalf("delete refused in read-only: %+v", r)
	}

	// ApiKey JSON form, writable.
	rw, _ := c.Validate(Config{"readOnly": false})
	sess2, err := c.Open(ctx, g, rw, []byte(`{"url":"`+srv.URL+`","apiKey":"abc"}`))
	if err != nil {
		t.Fatalf("open with api key: %v", err)
	}
	defer sess2.Close()
	if r, _ := sess2.Call(ctx, "index_document", json.RawMessage(`{"index":"products","id":"2","document":{"name":"gadget"}}`)); r.IsError || !strings.Contains(r.Text, "created") {
		t.Fatalf("index_document: %+v", r)
	}
	if docs["2"] == "" {
		t.Fatal("document not indexed")
	}
	if r, _ := sess2.Call(ctx, "delete_document", json.RawMessage(`{"index":"products","id":"2"}`)); r.IsError {
		t.Fatalf("delete_document: %+v", r)
	}
	if _, ok := docs["2"]; ok {
		t.Fatal("document not deleted")
	}

	// Wrong credentials → auth error without the URL.
	if _, err := c.Open(ctx, g, cfg, []byte(strings.Replace(srv.URL, "http://", "http://elastic:nope@", 1))); err == nil || !strings.Contains(err.Error(), "authentication failed") || strings.Contains(err.Error(), "://") {
		t.Fatalf("expected sanitized auth failure, got %v", err)
	}
}
