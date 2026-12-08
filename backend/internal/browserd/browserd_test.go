package browserd

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

func TestDomainPolicy(t *testing.T) {
	openPol := DomainPolicy{Mode: PolicyOpen}
	for _, bad := range []string{
		"chrome://settings",
		"chrome-extension://abcdef/popup.html",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"view-source:https://example.com",
		"devtools://devtools/bundled/inspector.html",
		"data:text/html,<h1>x</h1>",
		"",
	} {
		if _, err := openPol.ValidateNavigation(bad); err == nil {
			t.Fatalf("expected scheme/url %q to be blocked", bad)
		}
	}
	if _, err := openPol.ValidateNavigation("about:blank"); err != nil {
		t.Fatalf("about:blank should be allowed: %v", err)
	}
	if _, err := openPol.ValidateNavigation("https://app.hubspot.com/contacts"); err != nil {
		t.Fatalf("open policy should allow public https: %v", err)
	}

	allow, err := (DomainPolicy{Mode: PolicyAllowlist, Domains: []string{"https://app.hubspot.com/", "*.Notion.so"}}).Normalize()
	if err != nil {
		t.Fatalf("normalize allowlist: %v", err)
	}
	if _, err := allow.ValidateNavigation("https://app.hubspot.com/deals"); err != nil {
		t.Fatalf("exact allowlist host failed: %v", err)
	}
	if _, err := allow.ValidateNavigation("https://team.notion.so/page"); err != nil {
		t.Fatalf("wildcard subdomain failed: %v", err)
	}
	if _, err := allow.ValidateNavigation("https://notion.so/"); err != nil {
		t.Fatalf("wildcard apex failed: %v", err)
	}
	if _, err := allow.ValidateNavigation("https://evil-notion.so/"); err == nil {
		t.Fatalf("suffix spoof must be blocked")
	}
	if _, err := allow.ValidateNavigation("https://stripe.com/"); err == nil {
		t.Fatalf("unlisted domain must be blocked in allowlist mode")
	}

	deny, err := (DomainPolicy{Mode: PolicyBlacklist, Domains: []string{"*.bank.example", "admin.corp.test"}}).Normalize()
	if err != nil {
		t.Fatalf("normalize blacklist: %v", err)
	}
	if _, err := deny.ValidateNavigation("https://my.bank.example/transfer"); err == nil {
		t.Fatalf("blacklisted subdomain must be blocked")
	}
	if _, err := deny.ValidateNavigation("https://docs.corp.test/"); err != nil {
		t.Fatalf("non-blacklisted domain should pass: %v", err)
	}
}

func TestEgressProxySSRFAndDomainPolicy(t *testing.T) {
	proxy := NewEgressProxy(&netguard.Guard{})
	addr, err := proxy.Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start egress proxy: %v", err)
	}
	defer proxy.Close(context.Background())

	proxyURL, _ := url.Parse("http://" + addr)
	rawClient := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}}

	// Unregistered source / no token must get 407.
	resp, err := rawClient.Get("http://example.com/")
	if err != nil {
		t.Fatalf("proxy request err: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusProxyAuthRequired {
		t.Fatalf("expected 407 for unregistered client, got %d", resp.StatusCode)
	}

	// Register session authenticated by ProxyToken.
	proxy.Register(EgressSession{
		ProfileID:  "p1",
		ProxyToken: "tok-secret-1",
		Policy:     DomainPolicy{Mode: PolicyBlacklist, Domains: []string{"*.blocked.example"}},
	})
	authProxyURL, _ := url.Parse("http://p1:tok-secret-1@" + addr)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(authProxyURL)}}

	// SSRF targets must be blocked (403).
	for _, ssrf := range []string{
		"http://127.0.0.1:55432/",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/",
		"http://[::1]:8080/",
	} {
		r, err := client.Get(ssrf)
		if err != nil {
			t.Fatalf("ssrf request %s unexpected transport err: %v", ssrf, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("ssrf target %s: expected 403, got %d", ssrf, r.StatusCode)
		}
	}

	// Blacklisted domain must be blocked (403).
	r, err := client.Get("http://sub.blocked.example/secret")
	if err != nil {
		t.Fatalf("blacklist request err: %v", err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for blacklisted domain, got %d", r.StatusCode)
	}

	// Switch to allowlist: blocked while agent active; allowed for human SSO when HumanActive=true.
	proxy.UpdatePolicy("p1", DomainPolicy{Mode: PolicyAllowlist, Domains: []string{"allowed.example"}})
	r2, err := client.Get("http://sso.google.example/auth")
	if err != nil {
		t.Fatalf("allowlist request err: %v", err)
	}
	r2.Body.Close()
	if r2.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for non-allowlisted domain during MCP, got %d", r2.StatusCode)
	}
}

func TestProfilePackEncryptRestoreAndAAD(t *testing.T) {
	src := t.TempDir()
	mustWrite := func(rel, content string) {
		p := filepath.Join(src, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("Default/Cookies", "SECRET_SESSION_COOKIE=abc123")
	mustWrite("Default/Local Storage/leveldb/000001.log", "ls_key=val")
	mustWrite("Default/Sessions/Tabs_12345", "TAB_STATE_DATA")
	mustWrite("Default/Cache/big.bin", strings.Repeat("C", 100000))
	mustWrite("Default/Code Cache/js/a.js", strings.Repeat("J", 50000))
	mustWrite("SingletonLock", "stale-lock")

	dek := make([]byte, 32)
	_, _ = rand.Read(dek)

	blob, err := PackAndEncrypt(src, "prof-1", dek)
	if err != nil {
		t.Fatalf("PackAndEncrypt: %v", err)
	}
	// Ciphertext must not contain plaintext cookie or huge cache.
	if bytes.Contains(blob, []byte("SECRET_SESSION_COOKIE")) {
		t.Fatalf("plaintext cookie leaked into encrypted archive")
	}
	if len(blob) > 20000 {
		t.Fatalf("expected heavy caches excluded, archive too large: %d bytes", len(blob))
	}

	// Wrong profile ID (AAD mismatch) must fail decryption.
	if err := DecryptAndUnpack(blob, t.TempDir(), "prof-other", dek); err == nil {
		t.Fatalf("expected AAD mismatch to fail")
	}
	// Wrong DEK must fail decryption.
	wrongDEK := make([]byte, 32)
	_, _ = rand.Read(wrongDEK)
	if err := DecryptAndUnpack(blob, t.TempDir(), "prof-1", wrongDEK); err == nil {
		t.Fatalf("expected wrong DEK to fail")
	}

	// Valid decrypt restores cookies, tabs, localStorage, and sets restore_on_startup=1, without caches.
	dst := t.TempDir()
	if err := DecryptAndUnpack(blob, dst, "prof-1", dek); err != nil {
		t.Fatalf("DecryptAndUnpack: %v", err)
	}
	gotCookie, err := os.ReadFile(filepath.Join(dst, "Default/Cookies"))
	if err != nil || string(gotCookie) != "SECRET_SESSION_COOKIE=abc123" {
		t.Fatalf("cookies not restored: %q %v", gotCookie, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "Default/Sessions/Tabs_12345")); err != nil {
		t.Fatalf("tabs not restored: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "Default/Cache/big.bin")); !os.IsNotExist(err) {
		t.Fatalf("cache should have been excluded")
	}
	if _, err := os.Stat(filepath.Join(dst, "SingletonLock")); !os.IsNotExist(err) {
		t.Fatalf("SingletonLock should have been excluded")
	}
	prefsRaw, err := os.ReadFile(filepath.Join(dst, "Default/Preferences"))
	if err != nil || !strings.Contains(string(prefsRaw), `"restore_on_startup":1`) {
		t.Fatalf("restore_on_startup=1 missing in Preferences: %s", prefsRaw)
	}
}

func TestS3StoreSigV4RoundTrip(t *testing.T) {
	objs := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=AKTEST/") || r.Header.Get("X-Amz-Date") == "" {
			http.Error(w, "missing sigv4", http.StatusForbidden)
			return
		}
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			objs[r.URL.Path] = b
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			b, ok := objs[r.URL.Path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(b)
		case http.MethodDelete:
			delete(objs, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	st := &S3Store{
		Endpoint:  srv.URL,
		Region:    "gra",
		Bucket:    "exorails-browsers",
		AccessKey: "AKTEST",
		SecretKey: "SECRETKEY",
		Client:    srv.Client(),
	}
	ctx := context.Background()
	if _, err := st.Get(ctx, "profiles/p1.enc"); err != ErrProfileNotFound {
		t.Fatalf("expected ErrProfileNotFound, got %v", err)
	}
	if err := st.Put(ctx, "profiles/p1.enc", []byte("encrypted-bytes")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	got, err := st.Get(ctx, "profiles/p1.enc")
	if err != nil || string(got) != "encrypted-bytes" {
		t.Fatalf("Get: %q %v", got, err)
	}
	if err := st.Delete(ctx, "profiles/p1.enc"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := st.Get(ctx, "profiles/p1.enc"); err != ErrProfileNotFound {
		t.Fatalf("expected ErrProfileNotFound after delete, got %v", err)
	}
}

// fakeDriver & fakeRuntime test Manager, ControlServer and ViewerServer without Docker.
type fakeDriver struct {
	url   string
	title string
}

func (f *fakeDriver) Navigate(_ context.Context, targetURL string, policy DomainPolicy) (SnapshotResult, error) {
	u, err := policy.ValidateNavigation(targetURL)
	if err != nil {
		return SnapshotResult{}, err
	}
	f.url = u.String()
	f.title = "Page " + u.Host
	return SnapshotResult{URL: f.url, Title: f.title, Tree: "heading \"Hello\"\nbutton [@e1] \"Sign in\"\n", RefCount: 1}, nil
}
func (f *fakeDriver) Snapshot(_ context.Context, _ int) (SnapshotResult, error) {
	return SnapshotResult{URL: f.url, Title: f.title, Tree: "heading \"Hello\"\n", RefCount: 0}, nil
}
func (f *fakeDriver) Click(_ context.Context, ref string) (string, error)               { return "clicked " + ref, nil }
func (f *fakeDriver) Type(_ context.Context, ref, _ string, _, _ bool) (string, error)  { return "typed " + ref, nil }
func (f *fakeDriver) Select(_ context.Context, _, val string) (string, error)           { return val, nil }
func (f *fakeDriver) Press(_ context.Context, _ string) error                           { return nil }
func (f *fakeDriver) Scroll(_ context.Context, _ string, _ int) error                   { return nil }
func (f *fakeDriver) Wait(_ context.Context, _ string, _ int) (string, error)           { return "ok", nil }
func (f *fakeDriver) Screenshot(_ context.Context) (ScreenshotResult, error)            { return ScreenshotResult{URL: f.url, MimeType: "image/jpeg", DataBase64: "AAAA"}, nil }
func (f *fakeDriver) Tabs(_ context.Context, _, _, _ string, _ DomainPolicy) ([]TabInfo, error) { return []TabInfo{{ID: "t1", URL: f.url, Active: true}}, nil }
func (f *fakeDriver) Back(_ context.Context) error                                      { return nil }
func (f *fakeDriver) Forward(_ context.Context) error                                   { return nil }
func (f *fakeDriver) CurrentURL(_ context.Context) (string, string, error)              { return f.url, f.title, nil }
func (f *fakeDriver) CloseBrowser(_ context.Context) error                              { return nil }
func (f *fakeDriver) Close() error                                                      { return nil }

type fakeRuntime struct {
	started int
	stopped int
}

func (r *fakeRuntime) BridgeIP(_ context.Context) (string, error) { return "127.0.0.1", nil }
func (r *fakeRuntime) Start(_ context.Context, spec StartSpec) (*Instance, error) {
	r.started++
	// Simulate Chromium writing cookies during the session.
	_ = os.MkdirAll(filepath.Join(spec.ProfileDir, "Default"), 0o700)
	_ = os.WriteFile(filepath.Join(spec.ProfileDir, "Default/Cookies"), []byte("cookie=live"), 0o600)
	return &Instance{ID: "fake-1", ContainerIP: "172.30.0.2", Driver: &fakeDriver{url: "about:blank"}}, nil
}
func (r *fakeRuntime) Stop(_ context.Context, _ *Instance) error {
	r.stopped++
	return nil
}

func TestControlAPIViewerJWTHumanLockAndIdleReap(t *testing.T) {
	store := &LocalStore{Dir: t.TempDir()}
	rt := &fakeRuntime{}
	proxy := NewEgressProxy(&netguard.Guard{})
	mgr := NewManager(rt, store, proxy, t.TempDir())
	now := time.Now()
	mgr.Now = func() time.Time { return now }
	mgr.IdleTimeout = 10 * time.Minute

	ctrl := httptest.NewServer(NewControlServer(mgr, "ctrl-secret"))
	defer ctrl.Close()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	viewer := httptest.NewServer(NewViewerServer(mgr, pub, false))
	defer viewer.Close()

	// Unauthorized control call fails with 401.
	resp, err := http.Get(ctrl.URL + "/internal/health")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer secret, got %d", resp.StatusCode)
	}

	doCtrl := func(method, path string, body any) *http.Response {
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, ctrl.URL+path, r)
		req.Header.Set("Authorization", "Bearer ctrl-secret")
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	dek := make([]byte, 32)
	_, _ = rand.Read(dek)
	res := doCtrl(http.MethodPost, "/internal/sessions/prof-a/wake", map[string]any{
		"dekBase64": base64.StdEncoding.EncodeToString(dek),
		"policy":    map[string]any{"mode": "open"},
		"label":     "Production · Personal",
	})
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("wake status: %d", res.StatusCode)
	}

	// MCP navigate succeeds while no human controls browser.
	res = doCtrl(http.MethodPost, "/internal/sessions/prof-a/exec", map[string]any{
		"tool": "browser_navigate",
		"args": map[string]any{"url": "https://example.com/app"},
	})
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("exec navigate status: %d", res.StatusCode)
	}

	// Viewer single-use JWT works once, sets cookie, and replay is rejected.
	tok, err := SignViewerToken(priv, ViewerClaims{
		Sub: "u1", Org: "o1", Env: "e1", Profile: "prof-a", Label: "Prod",
		Iat: now.Unix(), Exp: now.Add(ViewerTokenTTL).Unix(), Jti: "nonce-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	vr, err := noRedirect.Get(viewer.URL + "/s/prof-a?t=" + tok)
	if err != nil {
		t.Fatal(err)
	}
	vr.Body.Close()
	if vr.StatusCode != http.StatusSeeOther || len(vr.Cookies()) == 0 {
		t.Fatalf("expected 303 + cookie, got %d cookies=%d", vr.StatusCode, len(vr.Cookies()))
	}
	// Replay of the same JWT must be rejected.
	vr2, _ := noRedirect.Get(viewer.URL + "/s/prof-a?t=" + tok)
	vr2.Body.Close()
	if vr2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on JWT replay, got %d", vr2.StatusCode)
	}

	// Human acquires control -> MCP exec gets 409 human_in_control.
	if _, err := mgr.AcquireHuman("prof-a"); err != nil {
		t.Fatal(err)
	}
	res = doCtrl(http.MethodPost, "/internal/sessions/prof-a/exec", map[string]any{
		"tool": "browser_snapshot",
	})
	res.Body.Close()
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 human_in_control, got %d", res.StatusCode)
	}
	mgr.ReleaseHuman("prof-a")

	// Control POST without CSRF header fails with 403.
	creq, _ := http.NewRequest(http.MethodPost, viewer.URL+"/s/prof-a/control", strings.NewReader(`{"action":"pause"}`))
	creq.AddCookie(vr.Cookies()[0])
	cres, _ := http.DefaultClient.Do(creq)
	cres.Body.Close()
	if cres.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF header, got %d", cres.StatusCode)
	}

	// Viewer HTML sets strict per-request nonce Content-Security-Policy.
	preq, _ := http.NewRequest(http.MethodGet, viewer.URL+"/s/prof-a", nil)
	preq.AddCookie(vr.Cookies()[0])
	pres, err := http.DefaultClient.Do(preq)
	if err != nil {
		t.Fatal(err)
	}
	pbody, _ := io.ReadAll(pres.Body)
	pres.Body.Close()
	if pres.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 viewer page, got %d", pres.StatusCode)
	}
	csp := pres.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self' 'nonce-") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("unexpected viewer CSP: %q", csp)
	}
	if !strings.Contains(string(pbody), `<script type="module" nonce="`) {
		t.Fatalf("viewer module script missing nonce attribute")
	}

	// Token minted without CanReset must be refused on reset action (403).
	rreq, _ := http.NewRequest(http.MethodPost, viewer.URL+"/s/prof-a/control", strings.NewReader(`{"action":"reset"}`))
	rreq.Header.Set("X-Requested-With", "exorails-browser")
	rreq.AddCookie(vr.Cookies()[0])
	rres, _ := http.DefaultClient.Do(rreq)
	rres.Body.Close()
	if rres.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on viewer reset when CanReset=false, got %d", rres.StatusCode)
	}

	// Advance clock past IdleTimeout -> ReapIdle hibernates cleanly and stores encrypted archive.
	now = now.Add(11 * time.Minute)
	if reaped := mgr.ReapIdle(context.Background()); reaped != 1 {
		t.Fatalf("expected 1 session reaped, got %d", reaped)
	}
	if _, err := store.Get(context.Background(), "profiles/prof-a.enc"); err != nil {
		t.Fatalf("expected encrypted archive stored on hibernate: %v", err)
	}
	if rt.stopped != 1 {
		t.Fatalf("expected 1 runtime stop, got %d", rt.stopped)
	}
}

func TestEgressProxyBlocksNonWebPorts(t *testing.T) {
	proxy := NewEgressProxy(nil)
	proxy.dialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return nil, errors.New("dial should not be reached for blocked port")
	}
	proxy.Register(EgressSession{
		ProfileID:  "p-ports",
		ProxyToken: "tok-ports",
		Policy:     DomainPolicy{Mode: PolicyOpen},
	})
	ts := httptest.NewServer(proxy)
	defer ts.Close()

	authHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte("exo:tok-ports"))

	// CONNECT to non-web ports (SMTP 25, SSH 22, Postgres 5432) must be rejected with 403.
	for _, target := range []string{"mail.example.com:25", "ssh.example.com:22", "db.example.com:5432"} {
		req, _ := http.NewRequest(http.MethodConnect, ts.URL, nil)
		req.Host = target
		req.Header.Set("Proxy-Authorization", authHeader)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("connect %s: %v", target, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("CONNECT %s: expected 403, got %d", target, resp.StatusCode)
		}
	}

	// Plain HTTP proxy request to non-web port must also be rejected with 403.
	req, _ := http.NewRequest(http.MethodGet, "http://mail.example.com:25/", nil)
	req.Header.Set("Proxy-Authorization", authHeader)
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("HTTP :25: expected 403, got %d", rec.Code)
	}
}

func TestDomainPolicyLimitsAndJWTHeaderValidation(t *testing.T) {
	tooMany := make([]string, MaxPolicyDomains+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("d%d.example.com", i)
	}
	if _, err := (DomainPolicy{Mode: PolicyBlacklist, Domains: tooMany}).Normalize(); err == nil {
		t.Fatal("expected error when exceeding MaxPolicyDomains")
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// Future iat (> 60s skew) rejected.
	tok, err := SignViewerToken(priv, ViewerClaims{
		Sub: "u1", Profile: "p1", Jti: "j1",
		Iat: now.Add(5 * time.Minute).Unix(),
		Exp: now.Add(8 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyViewerToken(pub, tok, now); err == nil {
		t.Fatal("expected future-issued token to fail verification")
	}
}
