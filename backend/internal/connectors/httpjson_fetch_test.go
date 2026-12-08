package connectors

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

func TestFetch(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 500<<10)
	var auth []string
	var mu sync.Mutex
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, "other:"+r.Header.Get("Authorization"))
		mu.Unlock()
		_, _ = w.Write([]byte("elsewhere"))
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, "base:"+r.Header.Get("Authorization"))
		mu.Unlock()
		switch r.URL.Path {
		case "/big":
			_, _ = w.Write(big)
		case "/hundred":
			_, _ = w.Write(bytes.Repeat([]byte("y"), 100))
		case "/away":
			// A redirect to another host, like a Graph download.
			http.Redirect(w, r, strings.Replace(other.URL, "127.0.0.1", "localhost", 1)+"/file", http.StatusFound)
		case "/private":
			http.Redirect(w, r, "http://10.1.2.3/secret", http.StatusFound)
		default:
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":{"code":404,"message":"File not found.","errors":[{"reason":"notFound"}]}}`))
		}
	}))
	defer srv.Close()
	g := &netguard.Guard{AllowPrivate: true}
	ctx := context.Background()
	h, err := newHTTPBase(g, srv.URL, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	h.header["Authorization"] = "Bearer secret"

	// The live path keeps its 200 KB cap.
	st, data, err := h.do(ctx, "GET", "/big", nil, nil, nil)
	if err != nil || st != 200 || len(data) != MaxOutput {
		t.Fatalf("do: %d %d %v", st, len(data), err)
	}
	// A connector's own limit applies to do.
	h.limit = 1000
	if _, data, _ = h.do(ctx, "GET", "/big", nil, nil, nil); len(data) != 1000 {
		t.Fatalf("do with a limit: %d", len(data))
	}
	h.limit = 0

	// fetch reads beyond 200 KB when asked.
	st, data, hdr, trunc, err := h.fetch(ctx, "GET", "/big", nil, nil, 1<<20, nil)
	if err != nil || st != 200 || len(data) != len(big) || trunc || hdr == nil {
		t.Fatalf("fetch big: %d %d %v %v", st, len(data), trunc, err)
	}
	// ... and says when the answer is larger than the cap.
	if _, data, _, trunc, _ = h.fetch(ctx, "GET", "/big", nil, nil, 1000, nil); len(data) != 1000 || !trunc {
		t.Fatalf("fetch cap: %d %v", len(data), trunc)
	}
	if _, data, _, trunc, _ = h.fetch(ctx, "GET", "/hundred", nil, nil, 100, nil); len(data) != 100 || trunc {
		t.Fatalf("fetch exactly the cap: %d %v", len(data), trunc)
	}
	// max ≤ 0 is the connector's limit.
	if _, data, _, trunc, _ = h.fetch(ctx, "GET", "/big", nil, nil, 0, nil); len(data) != MaxOutput || !trunc {
		t.Fatalf("fetch default cap: %d %v", len(data), trunc)
	}
	// A non-2xx answer comes back as it is, for the caller to classify.
	if st, data, _, _, err = h.fetch(ctx, "GET", "/nope", nil, nil, 0, nil); err != nil || st != 404 || !IsKind(classify(st, data, nil), ErrKindNotFound) {
		t.Fatalf("fetch 404: %d %v", st, err)
	}

	// An absolute URL on the base's host gets the credential; one
	// elsewhere does not, and a redirect elsewhere does not carry it.
	mu.Lock()
	auth = nil
	mu.Unlock()
	if _, _, _, _, err = h.fetch(ctx, "GET", srv.URL+"/hundred", nil, nil, 0, nil); err != nil {
		t.Fatal(err)
	}
	if _, data, _, _, err = h.fetch(ctx, "GET", other.URL+"/file", nil, nil, 0, nil); err != nil || string(data) != "elsewhere" {
		t.Fatalf("absolute elsewhere: %q %v", data, err)
	}
	if _, data, _, _, err = h.fetch(ctx, "GET", "/away", nil, nil, 0, nil); err != nil || string(data) != "elsewhere" {
		t.Fatalf("redirect elsewhere: %q %v", data, err)
	}
	mu.Lock()
	got := strings.Join(auth, ",")
	mu.Unlock()
	if got != "base:Bearer secret,other:,base:Bearer secret,other:" {
		t.Fatalf("credentials sent: %s", got)
	}

	// The guard refuses addresses, before any request and after a
	// redirect; the errors never carry the URL.
	strict := &netguard.Guard{}
	hs := &httpBase{client: guardedClient(strict, 5*time.Second), g: strict, base: "https://www.googleapis.com", header: map[string]string{"Authorization": "Bearer secret"}}
	_, _, _, _, err = hs.fetch(ctx, "GET", "http://127.0.0.1:1/x?token=abc", nil, nil, 0, nil)
	if !IsKind(err, ErrKindInvalid) || strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), "token") {
		t.Fatalf("refused absolute URL: %v", err)
	}
	h2 := &httpBase{client: guardedClient(&netguard.Guard{AllowPrivate: false}, 5*time.Second), g: g, base: srv.URL, header: map[string]string{}}
	if _, _, _, _, err = h2.fetch(ctx, "GET", "/private", nil, nil, 0, nil); !IsKind(err, ErrKindInvalid) || strings.Contains(err.Error(), "10.1.2.3") {
		t.Fatalf("refused redirect: %v", err)
	}
	// A server that is gone is transient, without its address.
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	hd, _ := newHTTPBase(g, deadURL, 5*time.Second)
	if _, _, _, _, err = hd.fetch(ctx, "GET", "/x", nil, nil, 0, nil); !IsKind(err, ErrKindTransient) || strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("unreachable: %v", err)
	}
	// A cancelled context is the context's error.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, _, _, err = h.fetch(cctx, "GET", "/big", nil, nil, 0, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}
