package connectors

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// fakeS3 emulates the few S3 operations the connector uses and checks that
// requests are SigV4-signed.
func fakeS3(t *testing.T, store map[string]string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=AKIATEST/") || r.Header.Get("X-Amz-Content-Sha256") == "" {
			w.WriteHeader(403)
			w.Write([]byte(`<Error><Code>SignatureDoesNotMatch</Code><Message>bad</Message></Error>`))
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		switch {
		case r.URL.Path == "/" && r.URL.Query().Get("list-type") == "":
			w.Write([]byte(`<ListAllMyBucketsResult><Buckets><Bucket><Name>logs</Name><CreationDate>2026-01-01T00:00:00Z</CreationDate></Bucket></Buckets></ListAllMyBucketsResult>`))
		case r.URL.Path == "/data" && r.URL.Query().Get("list-type") == "2":
			w.Write([]byte(`<ListBucketResult><Contents><Key>notes.txt</Key><Size>12</Size><LastModified>2026-01-02T00:00:00Z</LastModified></Contents><IsTruncated>false</IsTruncated></ListBucketResult>`))
		case strings.HasPrefix(r.URL.Path, "/data/"):
			key := strings.TrimPrefix(r.URL.Path, "/data/")
			switch r.Method {
			case "GET":
				v, ok := store[key]
				if !ok {
					w.WriteHeader(404)
					w.Write([]byte(`<Error><Code>NoSuchKey</Code></Error>`))
					return
				}
				w.Header().Set("Content-Type", "text/plain")
				w.Write([]byte(v))
			case "HEAD":
				if _, ok := store[key]; !ok {
					w.WriteHeader(404)
					return
				}
				w.Header().Set("Content-Length", "12")
				w.Header().Set("Content-Type", "text/plain")
			case "PUT":
				buf := make([]byte, r.ContentLength)
				r.Body.Read(buf)
				store[key] = string(buf)
				w.WriteHeader(200)
			case "DELETE":
				delete(store, key)
				w.WriteHeader(204)
			}
		default:
			w.WriteHeader(404)
		}
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func TestS3Connector(t *testing.T) {
	store := map[string]string{"notes.txt": "hello world!"}
	srv := fakeS3(t, store)
	g := &netguard.Guard{AllowPrivate: true}
	c, _ := Get("s3")
	ctx := context.Background()

	cfg, err := c.Validate(Config{"endpoint": srv.URL, "region": "us-east-1", "bucket": "data", "readOnly": true})
	if err != nil {
		t.Fatal(err)
	}
	// Read-only hides put/delete.
	for _, tl := range c.Tools(cfg) {
		if tl.Name == "put_object" || tl.Name == "delete_object" {
			t.Fatalf("read-only exposes writes: %s", tl.Name)
		}
	}
	sess, err := c.Open(ctx, g, cfg, []byte("AKIATEST:secretkey"))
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
	if r := call("list_buckets", `{}`); r.IsError || !strings.Contains(r.Text, "logs") {
		t.Fatalf("list_buckets: %+v", r)
	}
	if r := call("list_objects", `{}`); r.IsError || !strings.Contains(r.Text, "notes.txt") {
		t.Fatalf("list_objects: %+v", r)
	}
	if r := call("get_object", `{"key":"notes.txt"}`); r.IsError || r.Text != "hello world!" {
		t.Fatalf("get_object: %+v", r)
	}
	if r := call("get_object", `{"key":"missing"}`); !r.IsError || !strings.Contains(r.Text, "not found") {
		t.Fatalf("missing object: %+v", r)
	}
	if r := call("stat_object", `{"key":"notes.txt"}`); r.IsError || !strings.Contains(r.Text, "text/plain") {
		t.Fatalf("stat: %+v", r)
	}
	if r := call("put_object", `{"key":"x","content":"y"}`); !r.IsError || !strings.Contains(r.Text, "read-only") {
		t.Fatalf("put on read-only must be refused: %+v", r)
	}

	// Writes when read-only is off.
	rw, _ := c.Validate(Config{"endpoint": srv.URL, "region": "us-east-1", "bucket": "data", "readOnly": false})
	sess2, err := c.Open(ctx, g, rw, []byte("AKIATEST:secretkey"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess2.Close()
	if r, _ := sess2.Call(ctx, "put_object", json.RawMessage(`{"key":"greeting","content":"bonjour"}`)); r.IsError {
		t.Fatalf("put: %+v", r)
	}
	if store["greeting"] != "bonjour" {
		t.Fatalf("object not written: %q", store["greeting"])
	}
	if r, _ := sess2.Call(ctx, "delete_object", json.RawMessage(`{"key":"greeting"}`)); r.IsError {
		t.Fatalf("delete: %+v", r)
	}
	if _, ok := store["greeting"]; ok {
		t.Fatal("object not deleted")
	}

	// Bad credentials surface as an auth error, not a leaked signature.
	if _, err := c.Open(ctx, g, cfg, []byte("WRONGKEY:nope")); err == nil || !strings.Contains(err.Error(), "authentication failed") {
		t.Fatalf("expected auth failure, got %v", err)
	}
	// The guard blocks a private endpoint when not in test mode.
	strict := &netguard.Guard{}
	if _, err := c.Open(ctx, strict, cfg, []byte("AKIATEST:secretkey")); err == nil {
		t.Fatal("loopback endpoint must be refused")
	}
}

func TestS3Signing(t *testing.T) {
	// Canonical query encoding must sort and percent-encode per AWS rules.
	q := url.Values{"prefix": {"a b"}, "list-type": {"2"}}
	got := canonicalQueryString(q)
	if got != "list-type=2&prefix=a%20b" {
		t.Fatalf("canonical query: %q", got)
	}
	if s3URIEncode("/data/a b", false) != "/data/a%20b" {
		t.Fatalf("uri encode keeps slash, encodes space")
	}
}
