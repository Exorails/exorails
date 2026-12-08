package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/store"
)

func TestClientAddr(t *testing.T) {
	req := func(remote string, h map[string]string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/e/x", nil)
		r.RemoteAddr = remote
		for k, v := range h {
			r.Header.Set(k, v)
		}
		return r
	}
	cases := []struct {
		name  string
		r     *http.Request
		trust bool
		want  string
		err   bool
	}{
		{"socket only", req("203.0.113.9:5555", nil), false, "203.0.113.9", false},
		{"header ignored without trust", req("203.0.113.9:5555", map[string]string{"CF-Connecting-IP": "198.51.100.1"}), false, "203.0.113.9", false},
		{"cloudflare header", req("10.0.0.2:1", map[string]string{"CF-Connecting-IP": "198.51.100.1"}), true, "198.51.100.1", false},
		{"header from a public peer is ignored", req("203.0.113.9:5555", map[string]string{"CF-Connecting-IP": "198.51.100.1"}), true, "203.0.113.9", false},
		{"cloudflare wins over xff", req("10.0.0.2:1", map[string]string{"CF-Connecting-IP": "198.51.100.1", "X-Forwarded-For": "192.0.2.7, 10.0.0.2"}), true, "198.51.100.1", false},
		{"first of xff", req("10.0.0.2:1", map[string]string{"X-Forwarded-For": " 192.0.2.7 , 10.0.0.2"}), true, "192.0.2.7", false},
		{"trust but no header", req("203.0.113.9:5555", nil), true, "203.0.113.9", false},
		{"ipv6 socket", req("[2001:db8::10]:443", nil), false, "2001:db8::10", false},
		{"ipv6 header", req("10.0.0.2:1", map[string]string{"CF-Connecting-IP": "2001:db8::10"}), true, "2001:db8::10", false},
		{"mapped v4", req("[::ffff:203.0.113.9]:80", nil), false, "203.0.113.9", false},
		{"garbage header", req("10.0.0.2:1", map[string]string{"CF-Connecting-IP": "not-an-ip"}), true, "", true},
		{"garbage socket", req("nope", nil), false, "", true},
	}
	for _, c := range cases {
		got, err := clientAddr(c.r, c.trust)
		if c.err {
			if err == nil {
				t.Fatalf("%s: expected an error, got %s", c.name, got)
			}
			continue
		}
		if err != nil || got.String() != c.want {
			t.Fatalf("%s: got %s (%v), want %s", c.name, got, err, c.want)
		}
	}
}

func TestAddrAllowed(t *testing.T) {
	a := func(s string) netip.Addr { return netip.MustParseAddr(s) }
	cidrs := []string{"203.0.113.9/32", "198.51.100.0/24", "2001:db8:1::/64", "broken"}
	for addr, want := range map[string]bool{
		"203.0.113.9":         true,
		"203.0.113.10":        false,
		"198.51.100.200":      true,
		"198.51.101.1":        false,
		"2001:db8:1::42":      true,
		"2001:db8:2::42":      false,
		"::ffff:198.51.100.7": true, // callers unmap; the unmapped form matches
	} {
		if got := addrAllowed(a(addr).Unmap(), cidrs); got != want {
			t.Fatalf("%s: allowed=%v want %v", addr, got, want)
		}
	}
	if !addrAllowed(a("192.0.2.1"), nil) == false {
		t.Fatal("no list must allow everyone (handled by the caller)")
	}
}

// The gateway refuses calls from outside the list with a 403 that names the
// caller's address, and lets everything through again once the list is
// cleared.
func TestGatewayRefusesAddressesOutsideTheList(t *testing.T) {
	up := fakeUpstream(t)
	gw, _, fx := setup(t, up.URL)
	ctx := context.Background()
	setList := func(cidrs []string) {
		t.Helper()
		set := store.EnvSettings{Name: fx.env.Name, ToolPrefixMode: fx.env.ToolPrefixMode, CallTimeoutMs: fx.env.CallTimeoutMs, LogArguments: fx.env.LogArguments, AuthPolicy: "url", KeyTTLDays: fx.env.KeyTTLDays, AllowedCIDRs: cidrs}
		if err := fx.st.UpdateEnvironment(ctx, fx.env.ID, set); err != nil {
			t.Fatal(err)
		}
		InvalidateEnv(ctx, gw.rdb, fx.env.ID)
		gw.resolver.Invalidate("env:" + fx.env.ID)
	}
	post := func(headers map[string]string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, fx.url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}

	// The test server is reached over loopback; the list names another range.
	setList([]string{"198.51.100.0/24"})
	code, body := post(nil)
	if code != http.StatusForbidden {
		t.Fatalf("outside the list: status %d body %s", code, body)
	}
	var rpc struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal([]byte(body), &rpc)
	if !strings.Contains(rpc.Error.Message, "127.0.0.1") || strings.Contains(rpc.Error.Message, "198.51.100") {
		t.Fatalf("message must name the caller, never the list: %q", rpc.Error.Message)
	}

	// A spoofed proxy header changes nothing while the proxy is not trusted.
	if code, _ := post(map[string]string{"CF-Connecting-IP": "198.51.100.7"}); code != http.StatusForbidden {
		t.Fatalf("header trusted without TRUST_PROXY: %d", code)
	}

	// Loopback on the list: through.
	setList([]string{"127.0.0.0/8", "::1/128"})
	if code, body := post(nil); code != http.StatusOK {
		t.Fatalf("inside the list: status %d body %s", code, body)
	}

	// Behind a trusted proxy the edge header is the caller.
	gw.cfg.TrustProxy = true
	t.Cleanup(func() { gw.cfg.TrustProxy = false })
	setList([]string{"198.51.100.0/24"})
	if code, _ := post(map[string]string{"CF-Connecting-IP": "198.51.100.7"}); code != http.StatusOK {
		t.Fatalf("trusted proxy header inside the list: %d", code)
	}
	if code, _ := post(map[string]string{"CF-Connecting-IP": "192.0.2.1"}); code != http.StatusForbidden {
		t.Fatalf("trusted proxy header outside the list: %d", code)
	}

	// Cleared: everyone again.
	setList(nil)
	if code, _ := post(nil); code != http.StatusOK {
		t.Fatalf("cleared list: %d", code)
	}
}

// Who may use the environment is checked before where the call comes from: a
// person who lost access hears that, not a remark about their address, and
// someone who may use it still meets the address list.
func TestMembershipIsCheckedBeforeTheAddress(t *testing.T) {
	up := fakeUpstream(t)
	gw, srv, fx := setup(t, up.URL)
	ctx := context.Background()
	_, otherURL := memberWithKey(t, srv.URL, fx, "other@lindqvist.dev", model.RoleMember)
	closed := false
	set := store.EnvSettings{Name: fx.env.Name, ToolPrefixMode: fx.env.ToolPrefixMode, CallTimeoutMs: fx.env.CallTimeoutMs, LogArguments: fx.env.LogArguments,
		AuthPolicy: model.AuthPolicyURL, KeyTTLDays: fx.env.KeyTTLDays, AllowedCIDRs: []string{"198.51.100.0/24"}, OpenToAll: &closed}
	if err := fx.st.UpdateEnvironment(ctx, fx.env.ID, set); err != nil {
		t.Fatal(err)
	}
	settle(t, gw, fx.env.ID)
	if code, msg := postPolicy(t, otherURL, ""); code != http.StatusForbidden || msg != errNoLongerMember.Error() {
		t.Fatalf("a member not on the list: %d %q", code, msg)
	}
	if code, msg := postPolicy(t, fx.url, ""); code != http.StatusForbidden || !strings.Contains(msg, "127.0.0.1") {
		t.Fatalf("the owner outside the address list: %d %q", code, msg)
	}
}
