package browserd

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/Exorails/exorails/backend/internal/netguard"
)

// TestDockerBrowserEndToEndAndSecurity runs against real hardened Chromium
// containers (exorails-browser:dev) on an --internal enable_icc=false Docker
// network. Enable with BROWSERD_DOCKER_TESTS=1.
func TestDockerBrowserEndToEndAndSecurity(t *testing.T) {
	if os.Getenv("BROWSERD_DOCKER_TESTS") != "1" {
		t.Skip("set BROWSERD_DOCKER_TESTS=1 to run real Docker browser integration & security tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	// 1. Start a local test web app standing in for public domains
	// (app.browsertest.example, other.browsertest.example, evil.browsertest.example).
	mockApp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><html><head><title>Test App Login</title></head><body>
				<h1>Sign in to TestApp</h1>
				<form method="POST" action="/do-login">
					<label for="u">Email</label>
					<input id="u" name="email" type="text" />
					<label for="p">Password</label>
					<input id="p" name="password" type="password" />
					<button type="submit">Log in</button>
				</form>
			</body></html>`)
		case "/do-login":
			_ = r.ParseForm()
			if r.FormValue("email") != "alice@acme.test" || r.FormValue("password") != "SuperSecretPassword123!" {
				http.Error(w, "bad credentials", http.StatusUnauthorized)
				return
			}
			// Set BOTH a persistent cookie AND a session-only cookie (no Max-Age/Expires).
			http.SetCookie(w, &http.Cookie{Name: "exo_persist", Value: "alive_yes", Path: "/", MaxAge: 86400})
			http.SetCookie(w, &http.Cookie{Name: "exo_sess", Value: "sess_ok", Path: "/"})
			http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
		case "/dashboard":
			persist := ""
			if c, err := r.Cookie("exo_persist"); err == nil {
				persist = c.Value
			}
			sess := ""
			if c, err := r.Cookie("exo_sess"); err == nil {
				sess = c.Value
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, `<!doctype html><html><head><title>Dashboard</title></head><body>
				<h1>Welcome Alice</h1>
				<p id="cookies">persist=%s sess=%s</p>
				<p id="ls">ls=unset</p>
				<script>
					if (!localStorage.getItem("pref")) localStorage.setItem("pref", "dark_mode");
					document.getElementById("ls").textContent = "ls=" + localStorage.getItem("pref");
				</script>
			</body></html>`, persist, sess)
		case "/second":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><html><head><title>Second Tab</title></head><body><h1>Tab Two Content</h1></body></html>`)
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, `<!doctype html><html><head><title>Other %s</title></head><body><h1>Host %s</h1></body></html>`, r.Host, r.Host)
		}
	}))
	defer mockApp.Close()
	mockAddr := strings.TrimPrefix(mockApp.URL, "http://")

	// 2. Start hardened DockerRuntime + EgressProxy on the isolated bridge.
	rt := &DockerRuntime{
		Image:       "exorails-browser:dev",
		NetworkName: "exorails-browser-net",
	}
	bridgeIP, err := rt.BridgeIP(ctx)
	if err != nil {
		t.Fatalf("BridgeIP: %v", err)
	}

	guard := &netguard.Guard{}
	proxy := NewEgressProxy(guard)
	// Route ONLY *.browsertest.example to our local mock web app; EVERY other
	// host/IP (127.0.0.1, 169.254.169.254, 10.x, container IPs) goes strictly
	// through real netguard.Guard!
	proxy.dialFunc = func(dctx context.Context, network, addr string) (net.Conn, error) {
		h, _, _ := net.SplitHostPort(addr)
		if strings.HasSuffix(strings.ToLower(h), ".browsertest.example") {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(dctx, network, mockAddr)
		}
		return guard.DialContext(dctx, network, addr)
	}
	proxyAddr, err := proxy.Start(net.JoinHostPort(bridgeIP, "0"))
	if err != nil {
		t.Fatalf("start egress proxy on %s: %v", bridgeIP, err)
	}
	defer proxy.Close(context.Background())

	store := &LocalStore{Dir: t.TempDir()}
	mgr := NewManager(rt, store, proxy, t.TempDir())
	mgr.SetProxyURL("http://" + proxyAddr)
	defer mgr.Shutdown(context.Background())

	dekA := make([]byte, 32)
	_, _ = rand.Read(dekA)

	// 3. Wake Profile A
	t0 := time.Now()
	infoA, err := mgr.Wake(ctx, WakeRequest{
		ProfileID: "prof-alice",
		DEK:       dekA,
		Policy:    DomainPolicy{Mode: PolicyOpen},
		Label:     "Production · Alice",
	})
	if err != nil {
		t.Fatalf("Wake prof-alice: %v", err)
	}
	t.Logf("Profile A woke in %s (status=%s)", time.Since(t0).Round(time.Millisecond), infoA.Status)

	// 4. Semantic MCP flow: Navigate -> Snapshot -> Password Redaction -> Type -> Click -> Screenshot
	navRes, err := mgr.Exec(ctx, "prof-alice", ExecRequest{
		Tool: "browser_navigate",
		Args: map[string]any{"url": "http://app.browsertest.example/login"},
	})
	if err != nil {
		t.Fatalf("navigate login: %v", err)
	}
	t.Logf("Login snapshot (%d refs):\n%s", navRes.Snapshot.RefCount, navRes.Snapshot.Tree)

	// Find @e refs for Email textbox, Password textbox, and Log in button
	emailRef := findRef(navRes.Snapshot.Tree, `"Email"`)
	passRef := findRef(navRes.Snapshot.Tree, `"Password"`)
	btnRef := findRef(navRes.Snapshot.Tree, `"Log in"`)
	if emailRef == "" || passRef == "" || btnRef == "" {
		t.Fatalf("missing refs in login snapshot: email=%q pass=%q btn=%q", emailRef, passRef, btnRef)
	}

	if _, err := mgr.Exec(ctx, "prof-alice", ExecRequest{Tool: "browser_type", Args: map[string]any{"ref": emailRef, "text": "alice@acme.test"}}); err != nil {
		t.Fatalf("type email: %v", err)
	}
	if _, err := mgr.Exec(ctx, "prof-alice", ExecRequest{Tool: "browser_type", Args: map[string]any{"ref": passRef, "text": "SuperSecretPassword123!"}}); err != nil {
		t.Fatalf("type password: %v", err)
	}

	// Verify password redaction in snapshot BEFORE clicking submit!
	preSnap, err := mgr.Exec(ctx, "prof-alice", ExecRequest{Tool: "browser_snapshot"})
	if err != nil {
		t.Fatalf("snapshot before submit: %v", err)
	}
	if strings.Contains(preSnap.Snapshot.Tree, "SuperSecretPassword123!") {
		t.Fatalf("SECURITY FAILURE: password value leaked into snapshot:\n%s", preSnap.Snapshot.Tree)
	}
	if !strings.Contains(preSnap.Snapshot.Tree, "(password)") {
		t.Fatalf("expected (password) marker in snapshot:\n%s", preSnap.Snapshot.Tree)
	}

	// Click Log in -> Dashboard
	if _, err := mgr.Exec(ctx, "prof-alice", ExecRequest{Tool: "browser_click", Args: map[string]any{"ref": btnRef}}); err != nil {
		t.Fatalf("click login: %v", err)
	}
	if _, err := mgr.Exec(ctx, "prof-alice", ExecRequest{Tool: "browser_wait", Args: map[string]any{"text": "Welcome Alice", "ms": 8000}}); err != nil {
		t.Fatalf("wait Welcome Alice: %v", err)
	}
	dashSnap, err := mgr.Exec(ctx, "prof-alice", ExecRequest{Tool: "browser_snapshot"})
	if err != nil {
		t.Fatalf("dashboard snapshot: %v", err)
	}
	if !strings.Contains(dashSnap.Snapshot.Tree, "persist=alive_yes") || !strings.Contains(dashSnap.Snapshot.Tree, "sess=sess_ok") || !strings.Contains(dashSnap.Snapshot.Tree, "ls=dark_mode") {
		t.Fatalf("expected cookies + localStorage on dashboard, got:\n%s", dashSnap.Snapshot.Tree)
	}

	// Screenshot produces valid JPEG
	shot, err := mgr.Exec(ctx, "prof-alice", ExecRequest{Tool: "browser_screenshot"})
	if err != nil {
		t.Fatalf("screenshot: %v", err)
	}
	imgBytes, err := base64.StdEncoding.DecodeString(shot.Screenshot.DataBase64)
	if err != nil || len(imgBytes) < 1000 || imgBytes[0] != 0xff || imgBytes[1] != 0xd8 {
		t.Fatalf("invalid JPEG screenshot (len=%d)", len(imgBytes))
	}

	// Open a 2nd tab before hibernation
	tabsRes, err := mgr.Exec(ctx, "prof-alice", ExecRequest{
		Tool: "browser_tabs",
		Args: map[string]any{"action": "new", "url": "http://app.browsertest.example/second"},
	})
	if err != nil {
		t.Fatalf("tabs new: %v", err)
	}
	if _, err := mgr.Exec(ctx, "prof-alice", ExecRequest{Tool: "browser_wait", Args: map[string]any{"text": "Tab Two Content", "ms": 5000}}); err != nil {
		t.Fatalf("wait Tab Two Content: %v", err)
	}
	t.Logf("Before hibernate: %d tabs open", len(tabsRes.Tabs))

	// 5. Security tests on active Profile A: SSRF, dangerous schemes, blacklist & allowlist
	for _, blocked := range []string{
		"file:///etc/passwd",
		"chrome://settings",
		"javascript:alert(1)",
		"devtools://devtools/bundled/inspector.html",
	} {
		if _, err := mgr.Exec(ctx, "prof-alice", ExecRequest{Tool: "browser_navigate", Args: map[string]any{"url": blocked}}); err == nil {
			t.Fatalf("SECURITY FAILURE: dangerous scheme %q was not blocked", blocked)
		}
	}

	// SSRF via real Chromium + real EgressProxy (169.254.169.254 & 127.0.0.1:55432)
	for _, ssrf := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://127.0.0.1:55432/",
	} {
		res, err := mgr.Exec(ctx, "prof-alice", ExecRequest{Tool: "browser_navigate", Args: map[string]any{"url": ssrf}})
		if err == nil && res.Snapshot != nil && !strings.Contains(strings.ToLower(res.Snapshot.Tree), "blocked") && !strings.Contains(strings.ToLower(res.Snapshot.Tree), "403") {
			t.Fatalf("SECURITY FAILURE: SSRF %q returned non-blocked content:\n%s", ssrf, res.Snapshot.Tree)
		}
	}

	// Blacklist test
	if err := mgr.UpdatePolicy("prof-alice", DomainPolicy{Mode: PolicyBlacklist, Domains: []string{"*.evil.browsertest.example"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Exec(ctx, "prof-alice", ExecRequest{Tool: "browser_navigate", Args: map[string]any{"url": "http://sub.evil.browsertest.example/"}}); err == nil {
		t.Fatalf("expected blacklisted domain to be refused")
	}

	// Allowlist test
	if err := mgr.UpdatePolicy("prof-alice", DomainPolicy{Mode: PolicyAllowlist, Domains: []string{"app.browsertest.example"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Exec(ctx, "prof-alice", ExecRequest{Tool: "browser_navigate", Args: map[string]any{"url": "http://other.browsertest.example/"}}); err == nil {
		t.Fatalf("expected non-allowlisted domain to be refused")
	}
	if err := mgr.UpdatePolicy("prof-alice", DomainPolicy{Mode: PolicyOpen}); err != nil {
		t.Fatal(err)
	}

	// Restore active tab back to /second so both tabs are on our app before hibernate
	_, _ = mgr.Exec(ctx, "prof-alice", ExecRequest{Tool: "browser_navigate", Args: map[string]any{"url": "http://app.browsertest.example/second"}})

	// 6. Test REAL noVNC WebSocket bridge + Human-in-control lock
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	viewerSrv := httptest.NewServer(NewViewerServer(mgr, pub, false))
	defer viewerSrv.Close()

	vTok, _ := SignViewerToken(priv, ViewerClaims{
		Sub: "alice", Org: "acme", Env: "prod", Profile: "prof-alice", Label: "Prod · Alice",
		Iat: time.Now().Unix(), Exp: time.Now().Add(ViewerTokenTTL).Unix(), Jti: "live-1",
	})
	noRedir := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	vr, err := noRedir.Get(viewerSrv.URL + "/s/prof-alice?t=" + vTok)
	if err != nil || len(vr.Cookies()) == 0 {
		t.Fatalf("viewer login failed: %v status=%d", err, vr.StatusCode)
	}
	vr.Body.Close()
	cookie := vr.Cookies()[0]

	wsURL := "ws" + strings.TrimPrefix(viewerSrv.URL, "http") + "/s/prof-alice/ws"
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{"binary"},
		HTTPHeader:   http.Header{"Cookie": {cookie.Name + "=" + cookie.Value}},
	})
	if err != nil {
		t.Fatalf("viewer WS dial failed: %v", err)
	}
	// Read real x11vnc RFB protocol greeting!
	_, greeting, err := ws.Read(ctx)
	if err != nil || !strings.HasPrefix(string(greeting), "RFB ") {
		t.Fatalf("expected RFB handshake from x11vnc, got %q err=%v", greeting, err)
	}
	t.Logf("Live noVNC bridge received real x11vnc handshake: %q", strings.TrimSpace(string(greeting)))

	// While human WS is open, MCP Exec MUST be blocked with ErrHumanInControl!
	if _, err := mgr.Exec(ctx, "prof-alice", ExecRequest{Tool: "browser_snapshot"}); err != ErrHumanInControl {
		t.Fatalf("SECURITY FAILURE: expected ErrHumanInControl while viewer connected, got %v", err)
	}
	_ = ws.Close(websocket.StatusNormalClosure, "")
	// Give server goroutine a moment to release human lock
	time.Sleep(250 * time.Millisecond)
	if _, err := mgr.Exec(ctx, "prof-alice", ExecRequest{Tool: "browser_snapshot"}); err != nil {
		t.Fatalf("expected MCP Exec to resume after human disconnected, got %v", err)
	}

	// 7. Test container-to-container isolation (enable_icc=false) with Profile B running simultaneously!
	dekB := make([]byte, 32)
	_, _ = rand.Read(dekB)
	if _, err := mgr.Wake(ctx, WakeRequest{ProfileID: "prof-bob", DEK: dekB, Policy: DomainPolicy{Mode: PolicyOpen}}); err != nil {
		t.Fatalf("Wake prof-bob: %v", err)
	}
	mgr.mu.Lock()
	ipA := mgr.sessions["prof-alice"].inst.ContainerIP
	cidB := mgr.sessions["prof-bob"].inst.ID
	mgr.mu.Unlock()

	// From inside Bob's container, attempting direct TCP to Alice's CDP (9222) or VNC (5900) MUST fail!
	probeCmd := exec.CommandContext(ctx, "docker", "exec", cidB, "sh", "-c",
		fmt.Sprintf("timeout 2 sh -c 'exec 3<>/dev/tcp/%s/9222' 2>&1 || echo BLOCKED", ipA))
	probeOut, _ := probeCmd.CombinedOutput()
	if !strings.Contains(string(probeOut), "BLOCKED") && !strings.Contains(string(probeOut), "bad fd") {
		t.Fatalf("SECURITY FAILURE: Bob container reached Alice CDP %s:9222: %s", ipA, probeOut)
	}
	// Also verify Bob CANNOT reach public Internet directly (bypassing proxy) thanks to --internal!
	directCmd := exec.CommandContext(ctx, "docker", "exec", cidB, "sh", "-c",
		"timeout 2 sh -c 'exec 3<>/dev/tcp/1.1.1.1/80' 2>&1 || echo NO_DIRECT_EGRESS")
	directOut, _ := directCmd.CombinedOutput()
	if !strings.Contains(string(directOut), "NO_DIRECT_EGRESS") {
		t.Fatalf("SECURITY FAILURE: container had direct internet egress bypassing proxy: %s", directOut)
	}
	// Verify Bob does NOT see Alice's cookies on /dashboard!
	bobDash, err := mgr.Exec(ctx, "prof-bob", ExecRequest{Tool: "browser_navigate", Args: map[string]any{"url": "http://app.browsertest.example/dashboard"}})
	if err != nil {
		t.Fatalf("bob navigate dashboard: %v", err)
	}
	if strings.Contains(bobDash.Snapshot.Tree, "alive_yes") || strings.Contains(bobDash.Snapshot.Tree, "sess_ok") {
		t.Fatalf("SECURITY FAILURE: Profile B saw Profile A cookies:\n%s", bobDash.Snapshot.Tree)
	}
	_, _ = mgr.Hibernate(ctx, "prof-bob")

	// 8. HIBERNATE Profile A -> verify ciphertext -> WAKE UP in brand new container -> verify tabs, cookies, session cookies & localStorage!
	hib, err := mgr.Hibernate(ctx, "prof-alice")
	if err != nil {
		t.Fatalf("Hibernate prof-alice: %v", err)
	}
	t.Logf("Profile A hibernated cleanly: archive=%d bytes, active=%ds", hib.ArchiveBytes, hib.ActiveSeconds)

	rawBlob, err := store.Get(ctx, hib.StorageKey)
	if err != nil {
		t.Fatalf("load encrypted blob: %v", err)
	}
	for _, secret := range []string{"alive_yes", "sess_ok", "dark_mode"} {
		if bytes.Contains(rawBlob, []byte(secret)) {
			t.Fatalf("SECURITY FAILURE: plaintext %q found inside encrypted archive", secret)
		}
	}

	// Wake up Profile A in a brand new container!
	tWake := time.Now()
	if _, err := mgr.Wake(ctx, WakeRequest{
		ProfileID:  "prof-alice",
		StorageKey: hib.StorageKey,
		DEK:        dekA,
		Policy:     DomainPolicy{Mode: PolicyOpen},
	}); err != nil {
		t.Fatalf("Wake prof-alice after hibernate: %v", err)
	}
	t.Logf("Profile A woke from encrypted archive in %s", time.Since(tWake).Round(time.Millisecond))

	// Allow restored tabs a moment to finish loading
	time.Sleep(1500 * time.Millisecond)

	restoredTabs, err := mgr.Exec(ctx, "prof-alice", ExecRequest{Tool: "browser_tabs", Args: map[string]any{"action": "list"}})
	if err != nil {
		t.Fatalf("tabs list after wake: %v", err)
	}
	t.Logf("Restored tabs after wake (%d):", len(restoredTabs.Tabs))
	var urls []string
	for _, tb := range restoredTabs.Tabs {
		t.Logf("  tab id=%s active=%v url=%s", tb.ID, tb.Active, tb.URL)
		urls = append(urls, tb.URL)
	}
	joinedURLs := strings.Join(urls, " | ")
	if !strings.Contains(joinedURLs, "/dashboard") || !strings.Contains(joinedURLs, "/second") {
		t.Fatalf("expected both /dashboard and /second tabs restored after wake, got: %s", joinedURLs)
	}

	// Navigate to /dashboard to check persistent cookie, session cookie & localStorage!
	wakeDash, err := mgr.Exec(ctx, "prof-alice", ExecRequest{
		Tool: "browser_navigate",
		Args: map[string]any{"url": "http://app.browsertest.example/dashboard"},
	})
	if err != nil {
		t.Fatalf("navigate dashboard after wake: %v", err)
	}
	t.Logf("Dashboard after wake:\n%s", wakeDash.Snapshot.Tree)
	if !strings.Contains(wakeDash.Snapshot.Tree, "persist=alive_yes") {
		t.Fatalf("persistent cookie lost across hibernation:\n%s", wakeDash.Snapshot.Tree)
	}
	if !strings.Contains(wakeDash.Snapshot.Tree, "sess=sess_ok") {
		t.Fatalf("session cookie lost across hibernation:\n%s", wakeDash.Snapshot.Tree)
	}
	if !strings.Contains(wakeDash.Snapshot.Tree, "ls=dark_mode") {
		t.Fatalf("localStorage lost across hibernation:\n%s", wakeDash.Snapshot.Tree)
	}

	// Reset wipes container & encrypted archive
	if err := mgr.Reset(ctx, "prof-alice", hib.StorageKey); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if _, err := store.Get(ctx, hib.StorageKey); err != ErrProfileNotFound {
		t.Fatalf("expected profile deleted after Reset, got %v", err)
	}
}

func findRef(tree, needle string) string {
	for _, line := range strings.Split(tree, "\n") {
		if strings.Contains(line, needle) {
			if i := strings.Index(line, "[@e"); i >= 0 {
				if j := strings.Index(line[i:], "]"); j > 0 {
					return line[i+1 : i+j]
				}
			}
		}
	}
	return ""
}
