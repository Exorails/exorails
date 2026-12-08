package netguard

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestValidateURL(t *testing.T) {
	g := &Guard{}
	for _, ok := range []string{"https://mcp.linear.app/mcp", "https://api.githubcopilot.com/mcp/"} {
		if _, err := g.ValidateURL(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"http://mcp.linear.app/mcp", "https://user:pw@x.dev/", "https://127.0.0.1/mcp", "https://10.0.0.5/mcp", "https://169.254.169.254/latest", "https://localhost/mcp", "https://[::1]/mcp", "ftp://x", ""} {
		if _, err := g.ValidateURL(bad); err == nil {
			t.Errorf("expected rejection for %q", bad)
		}
	}
	dev := &Guard{AllowPrivate: true}
	if _, err := dev.ValidateURL("http://127.0.0.1:9999/mcp"); err != nil {
		t.Errorf("dev mode should allow loopback: %v", err)
	}
}

// The deprecated IPv4-compatible form is not folded by To4(), so it matched
// none of the private or loopback tests and was accepted.
func TestGuardRefusesTheLegacyIPv6Forms(t *testing.T) {
	g := &Guard{}
	for _, s := range []string{"::7f00:1", "::a00:1", "::ffff:127.0.0.1", "::ffff:169.254.169.254", "100.100.100.200"} {
		if g.allowedIP(net.ParseIP(s)) {
			t.Errorf("accepted %s", s)
		}
	}
	for _, s := range []string{"93.184.216.34", "2606:2800:220:1:248:1893:25c8:1946"} {
		if !g.allowedIP(net.ParseIP(s)) {
			t.Errorf("refused a public address: %s", s)
		}
	}
}

// A trusted host is the operator's model or embedding endpoint: http and a
// private or loopback address are accepted for that exact name, and nothing
// else is loosened.
func TestTrustedHostsValidate(t *testing.T) {
	g := &Guard{TrustedHosts: []string{"llm.lan", "10.0.0.5", "169.254.169.254"}}
	for _, ok := range []string{"http://llm.lan:8000/v1", "https://LLM.lan./v1", "http://10.0.0.5:8000/v1", "https://api.githubcopilot.com/mcp/"} {
		if _, err := g.ValidateURL(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"http://other.lan/v1",           // http only for the trusted name
		"https://10.0.0.6/v1",           // another private address
		"http://10.0.0.6/v1",            // idem, over http
		"https://localhost/v1",          // not trusted
		"https://llm.lan.internal/v1",   // a longer name is another host
		"http://169.254.169.254/latest", // link-local stays refused, trusted or not
		"http://user:pw@llm.lan/v1",     // credentials never
	} {
		if _, err := g.ValidateURL(bad); err == nil {
			t.Errorf("expected rejection for %q", bad)
		}
	}
}

// Dialing follows the same rule on resolved addresses: localhost trusted by
// name opens 127.0.0.1, while the address itself, untrusted, does not.
func TestTrustedHostsDial(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	trusted := &Guard{TrustedHosts: []string{"localhost"}}
	c, err := trusted.DialContext(ctx, "tcp", net.JoinHostPort("localhost", port))
	if err != nil {
		t.Fatalf("trusted name: %v", err)
	}
	c.Close()
	if _, err := trusted.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", port)); !errors.Is(err, ErrBlocked) {
		t.Fatalf("an untrusted private address must be refused, got %v", err)
	}
	if _, err := (&Guard{}).DialContext(ctx, "tcp", net.JoinHostPort("localhost", port)); !errors.Is(err, ErrBlocked) {
		t.Fatalf("without trust, localhost must be refused, got %v", err)
	}
}

// A trusted host cannot hand its trust on: a redirect to a private address
// is refused, while one to the trusted host itself is followed.
func TestTrustedHostRedirects(t *testing.T) {
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("private"))
	}))
	defer private.Close()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, r.URL.Query().Get("to"), http.StatusFound)
	}))
	defer model.Close()
	_, modelPort, _ := net.SplitHostPort(strings.TrimPrefix(model.URL, "http://"))
	_, privatePort, _ := net.SplitHostPort(strings.TrimPrefix(private.URL, "http://"))

	g := &Guard{TrustedHosts: []string{"localhost"}}
	client := &http.Client{Transport: g.Transport(), CheckRedirect: g.CheckRedirect, Timeout: 5 * time.Second}
	start := "http://localhost:" + modelPort + "/?to="
	if _, err := client.Get(start + url.QueryEscape("http://127.0.0.1:"+privatePort+"/")); err == nil {
		t.Fatal("a redirect from a trusted host to a private address must be refused")
	}
	res, err := client.Get(start + url.QueryEscape("http://localhost:"+privatePort+"/"))
	if err != nil {
		t.Fatalf("a redirect to the trusted host itself: %v", err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(body) != "private" {
		t.Fatalf("body: %q", body)
	}
}
