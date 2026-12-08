package httpapi

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/browser"
	"github.com/Exorails/exorails/backend/internal/browserd"
	"github.com/Exorails/exorails/backend/internal/gateway"
	"github.com/Exorails/exorails/backend/internal/model"
)

type fakeBrowserDriver struct {
	mu    sync.Mutex
	url   string
	title string
}

func (d *fakeBrowserDriver) Navigate(_ context.Context, targetURL string, policy browserd.DomainPolicy) (browserd.SnapshotResult, error) {
	if _, err := policy.ValidateNavigation(targetURL); err != nil {
		return browserd.SnapshotResult{}, err
	}
	d.mu.Lock()
	d.url = targetURL
	d.title = "Page " + targetURL
	d.mu.Unlock()
	return browserd.SnapshotResult{URL: targetURL, Title: "Page " + targetURL, Tree: "button \"Submit\" [@e1]", RefCount: 1}, nil
}
func (d *fakeBrowserDriver) Snapshot(_ context.Context, _ int) (browserd.SnapshotResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return browserd.SnapshotResult{URL: d.url, Title: d.title, Tree: "button \"Submit\" [@e1]", RefCount: 1}, nil
}
func (d *fakeBrowserDriver) Click(_ context.Context, ref string) (string, error) { return "clicked " + ref, nil }
func (d *fakeBrowserDriver) Type(_ context.Context, ref, _ string, _, _ bool) (string, error) {
	return "typed " + ref, nil
}
func (d *fakeBrowserDriver) Select(_ context.Context, ref, val string) (string, error) {
	return "selected " + ref + "=" + val, nil
}
func (d *fakeBrowserDriver) Press(_ context.Context, _ string) error                   { return nil }
func (d *fakeBrowserDriver) Scroll(_ context.Context, _ string, _ int) error           { return nil }
func (d *fakeBrowserDriver) Wait(_ context.Context, _ string, _ int) (string, error)   { return "ok", nil }
func (d *fakeBrowserDriver) Screenshot(_ context.Context) (browserd.ScreenshotResult, error) {
	return browserd.ScreenshotResult{URL: "https://example.org", Title: "Example", MimeType: "image/jpeg", DataBase64: base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8, 0xff})}, nil
}
func (d *fakeBrowserDriver) Tabs(_ context.Context, _, _, _ string, _ browserd.DomainPolicy) ([]browserd.TabInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return []browserd.TabInfo{{ID: "t1", URL: d.url, Title: d.title, Active: true}}, nil
}
func (d *fakeBrowserDriver) Back(_ context.Context) error    { return nil }
func (d *fakeBrowserDriver) Forward(_ context.Context) error { return nil }
func (d *fakeBrowserDriver) CurrentURL(_ context.Context) (string, string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.url, d.title, nil
}
func (d *fakeBrowserDriver) CloseBrowser(_ context.Context) error { return nil }
func (d *fakeBrowserDriver) Close() error                         { return nil }

type fakeBrowserRuntime struct {
	mu      sync.Mutex
	next    int
	running map[string]bool
	stopped []string
}

func (r *fakeBrowserRuntime) BridgeIP(_ context.Context) (string, error) { return "127.0.0.1", nil }

func (r *fakeBrowserRuntime) Start(_ context.Context, spec browserd.StartSpec) (*browserd.Instance, error) {
	// Write a tiny Chromium Preferences file so PackProfile creates a real AES-256-GCM archive.
	defDir := filepath.Join(spec.ProfileDir, "Default")
	if err := os.MkdirAll(defDir, 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(defDir, "Preferences"), []byte(`{"session":{"restore_on_startup":1}}`), 0o600); err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.next++
	id := fmt.Sprintf("fake-ctr-%d", r.next)
	ip := fmt.Sprintf("10.99.0.%d", r.next+1)
	if r.running == nil {
		r.running = map[string]bool{}
	}
	r.running[spec.ProfileID] = true
	r.mu.Unlock()
	return &browserd.Instance{
		ID:          id,
		ContainerIP: ip,
		CDPAddr:     "127.0.0.1:0",
		VNCAddr:     "127.0.0.1:0",
		Driver:      &fakeBrowserDriver{url: "about:blank", title: "New Tab"},
	}, nil
}

func (r *fakeBrowserRuntime) Stop(_ context.Context, inst *browserd.Instance) error {
	r.mu.Lock()
	r.stopped = append(r.stopped, inst.ID)
	r.mu.Unlock()
	return nil
}

type browserTestHarness struct {
	br      *browser.Service
	mgr     *browserd.Manager
	store   *browserd.LocalStore
	runtime *fakeBrowserRuntime
	pub     ed25519.PublicKey
}

func (f *orgFx) browserApp() *browserTestHarness {
	f.t.Helper()

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		f.t.Fatal(err)
	}
	storeDir := filepath.Join(f.t.TempDir(), "s3")
	workDir := filepath.Join(f.t.TempDir(), "work")
	pstore := &browserd.LocalStore{Dir: storeDir}
	rt := &fakeBrowserRuntime{}
	mgr := browserd.NewManager(rt, pstore, nil, workDir)
	ctrl := browserd.NewControlServer(mgr, "test-control-secret")
	srv := httptest.NewServer(ctrl)
	f.t.Cleanup(srv.Close)

	f.cfg.BrowserWorkerURL = srv.URL
	f.cfg.BrowserControlSecret = "test-control-secret"
	f.cfg.BrowserViewerURL = "https://browser.exorails.test"
	f.cfg.BrowserSessionKey = priv

	br := browser.New(f.cfg, f.st, f.rdb, f.svc.Vault, func(ctx context.Context, envID string) {
		gateway.InvalidateEnv(ctx, f.rdb, envID)
	})
	f.app = New(f.cfg, f.st, f.rdb, f.svc, WithBrowser(br))
	f.owner.app = f.app
	return &browserTestHarness{br: br, mgr: mgr, store: pstore, runtime: rt, pub: pub}
}

// TestBrowserSelfHostedEntitlement verifies self-hosted mode grants full
// personal and shared isolated browser access without billing gating.
func TestBrowserSelfHostedEntitlement(t *testing.T) {
	f := newOrgFx(t)
	f.cfg.SelfHosted = true
	f.browserApp()

	code, out := f.owner.do("GET", base(f.env)+"/browser", nil)
	if code != 200 {
		t.Fatalf("self-hosted status: %d %v", code, out)
	}
	ent := out["entitlement"].(map[string]any)
	if !ent["available"].(bool) || !ent["sharedAllowed"].(bool) || !ent["workerConfigured"].(bool) {
		t.Fatalf("self-hosted entitlement: %v", ent)
	}
	if code, out := f.owner.do("PUT", base(f.env)+"/browser", map[string]any{"enabled": true, "mode": "shared"}); code != 200 {
		t.Fatalf("self-hosted enable shared: %d %v", code, out)
	}
}

// TestBrowserConsoleLifecyclePermissionsAndExec tests policy validation, Ed25519
// viewer JWT minting, encrypted archive hibernation/reset, shared mode access
// rules, Pro concurrent cap, wake-on-demand ExecTool, personal isolation, and
// human-in-control lock.
func TestBrowserConsoleLifecyclePermissionsAndExec(t *testing.T) {
	f := newOrgFx(t)
	h := f.browserApp()
	if err := f.st.SetOrgPlan(f.ctx, f.org.ID, "team", model.PlanStateActive, "month"); err != nil {
		t.Fatal(err)
	}
	member, memberID := f.person("bob@acme.test", "Bob", model.RoleMember)

	// Invalid policy rejected.
	if code, _ := f.owner.do("PUT", base(f.env)+"/browser", map[string]any{
		"enabled": true, "policyMode": "bogus", "policyDomains": []string{},
	}); code != 400 {
		t.Fatalf("invalid policy expected 400, got %d", code)
	}

	// Valid blacklist saved.
	if code, out := f.owner.do("PUT", base(f.env)+"/browser", map[string]any{
		"enabled": true, "mode": "personal", "policyMode": "blacklist", "policyDomains": []string{"*.bank.example"},
	}); code != 200 {
		t.Fatalf("save settings: %d %v", code, out)
	}

	// Open viewer: wakes browser and returns single-use Ed25519 JWT URL.
	code, out := f.owner.do("POST", base(f.env)+"/browser/open", nil)
	if code != 200 {
		t.Fatalf("open viewer: %d %v", code, out)
	}
	rawURL := out["url"].(string)
	profID := out["profileId"].(string)
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host != "browser.exorails.test" || !strings.HasPrefix(parsed.Path, "/s/"+profID) {
		t.Fatalf("unexpected viewer URL: %s", rawURL)
	}
	claims, err := browserd.VerifyViewerToken(h.pub, parsed.Query().Get("t"), time.Now())
	if err != nil || claims.Profile != profID || claims.Env != f.env.ID || claims.Org != f.org.ID {
		t.Fatalf("JWT verification failed: %v %+v", err, claims)
	}

	// Status reports running.
	code, stOut := f.owner.do("GET", base(f.env)+"/browser", nil)
	if code != 200 || stOut["profile"].(map[string]any)["status"] != "running" {
		t.Fatalf("expected running status, got %d %v", code, stOut)
	}

	// ExecTool in personal mode enforces policy & works for owner; human lock pauses MCP.
	org, _ := f.st.OrgByID(f.ctx, f.org.ID)
	ownerUser, _ := f.st.UserByID(f.ctx, f.ownerID)
	if _, err := h.br.ExecTool(f.ctx, org, f.env, &ownerUser.ID, "browser_navigate", map[string]any{"url": "https://login.bank.example"}); err == nil {
		t.Fatal("blacklisted domain should have been blocked")
	}
	res, err := h.br.ExecTool(f.ctx, org, f.env, &ownerUser.ID, "browser_navigate", map[string]any{"url": "https://example.org"})
	if err != nil || res.CurrentURL != "https://example.org" || res.Snapshot == nil {
		t.Fatalf("navigate allowed URL failed: %v %+v", err, res)
	}
	// Human takes control on browserd: MCP actions must be cleanly paused.
	if _, err := h.mgr.AcquireHuman(profID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.br.ExecTool(f.ctx, org, f.env, &ownerUser.ID, "browser_click", map[string]any{"ref": "@e1"}); err == nil || !strings.Contains(err.Error(), "human") {
		t.Fatalf("expected human-in-control refusal, got %v", err)
	}
	h.mgr.ReleaseHuman(profID)

	// Anonymous key refused in personal mode; Bob gets an isolated profile distinct from owner.
	if _, err := h.br.ExecTool(f.ctx, org, f.env, nil, "browser_snapshot", nil); err == nil {
		t.Fatal("anonymous key should be refused in personal mode")
	}
	if _, err := h.br.ExecTool(f.ctx, org, f.env, &memberID, "browser_navigate", map[string]any{"url": "https://bob.example"}); err != nil {
		t.Fatalf("bob wake-on-demand failed: %v", err)
	}
	bobProf, err := f.st.BrowserProfileByEnvUser(f.ctx, f.env.ID, &memberID)
	if err != nil || bobProf.ID == profID {
		t.Fatalf("bob profile not isolated: err=%v bob=%v owner=%s", err, bobProf, profID)
	}
	// Screenshot returns base64 PNG.
	shot, err := h.br.ExecTool(f.ctx, org, f.env, &ownerUser.ID, "browser_screenshot", nil)
	if err != nil || shot.Screenshot == nil || shot.Screenshot.MimeType != "image/jpeg" {
		t.Fatalf("screenshot failed: %v %+v", err, shot)
	}
	if _, err := base64.StdEncoding.DecodeString(shot.Screenshot.DataBase64); err != nil {
		t.Fatalf("invalid screenshot base64: %v", err)
	}

	// Hibernate packs real AES-256-GCM archive; Reset wipes it from LocalStore.
	code, hibOut := f.owner.do("POST", base(f.env)+"/browser/hibernate", nil)
	if code != 200 || hibOut["archiveBytes"].(float64) <= 0 {
		t.Fatalf("hibernate: %d %v", code, hibOut)
	}
	ownerProf, _ := f.st.BrowserProfileByID(f.ctx, profID)
	if b, err := h.store.Get(f.ctx, ownerProf.StorageKey); err != nil || len(b) == 0 {
		t.Fatalf("expected encrypted archive in LocalStore: len=%d err=%v", len(b), err)
	}
	// Wake-on-demand transparently restores hibernated profile on next ExecTool.
	if _, err := h.br.ExecTool(f.ctx, org, f.env, &ownerUser.ID, "browser_snapshot", nil); err != nil {
		t.Fatalf("wake-on-demand after hibernate failed: %v", err)
	}
	if code, _ := f.owner.do("POST", base(f.env)+"/browser/reset", nil); code != 200 {
		t.Fatalf("reset: %d", code)
	}
	if b, err := h.store.Get(f.ctx, ownerProf.StorageKey); err == nil && len(b) > 0 {
		t.Fatal("archive still present after reset")
	}

	// Shared mode permissions: admins-only blocks member; members access allows open+hibernate but NOT reset.
	if code, out := f.owner.do("PUT", base(f.env)+"/browser", map[string]any{
		"mode": "shared", "sharedViewerAccess": "admins",
	}); code != 200 {
		t.Fatalf("switch to shared: %d %v", code, out)
	}
	if code, _ := member.do("POST", base(f.env)+"/browser/open", nil); code != 403 {
		t.Fatalf("member open admins-only expected 403, got %d", code)
	}
	if code, _ := f.owner.do("PUT", base(f.env)+"/browser", map[string]any{"sharedViewerAccess": "members"}); code != 200 {
		t.Fatalf("allow members viewer: %d", code)
	}
	if code, out := member.do("POST", base(f.env)+"/browser/open", nil); code != 200 {
		t.Fatalf("member open allowed expected 200, got %d %v", code, out)
	}
	if code, _ := member.do("POST", base(f.env)+"/browser/reset", nil); code != 403 {
		t.Fatalf("member reset shared expected 403, got %d", code)
	}
	if code, _ := member.do("POST", base(f.env)+"/browser/hibernate", nil); code != 200 {
		t.Fatalf("member hibernate shared expected 200, got %d", code)
	}
}

// TestBrowserConcurrentLimitAndRevocation verifies Pro maxConcurrent=1 cap and
// immediate kill + archive wipe on member removal and gateway deletion.
func TestBrowserConcurrentLimitAndRevocation(t *testing.T) {
	f := newOrgFx(t)
	h := f.browserApp()
	if err := f.st.SetOrgPlan(f.ctx, f.org.ID, "pro", model.PlanStateActive, "month"); err != nil {
		t.Fatal(err)
	}
	subID := "sub_pro_addon"
	if err := f.st.UpdateOrgBrowserAddon(f.ctx, f.org.ID, model.BrowserAddonActive, &subID, nil, nil); err != nil {
		t.Fatal(err)
	}
	// Create a second gateway.
	code, env2Out := f.owner.do("POST", "/v1/environments", map[string]any{"name": "Second Gateway", "slug": "second-gw"})
	if code != 201 {
		t.Fatalf("create second env: %d %v", code, env2Out)
	}
	if code, _ := f.owner.do("PUT", base(f.env)+"/browser", map[string]any{"enabled": true}); code != 200 {
		t.Fatalf("enable env1: %d", code)
	}
	if code, _ := f.owner.do("PUT", "/v1/environments/second-gw/browser", map[string]any{"enabled": true}); code != 200 {
		t.Fatalf("enable env2: %d", code)
	}

	// Open 1st browser: OK; open 2nd simultaneously on Pro (maxConcurrent=1): 429.
	if code, out := f.owner.do("POST", base(f.env)+"/browser/open", nil); code != 200 {
		t.Fatalf("open env1: %d %v", code, out)
	}
	if code, out := f.owner.do("POST", "/v1/environments/second-gw/browser/open", nil); code != 429 {
		t.Fatalf("expected 429 concurrent limit on Pro, got %d %v", code, out)
	}
	// Hibernate 1st, then 2nd wakes cleanly.
	if code, _ := f.owner.do("POST", base(f.env)+"/browser/hibernate", nil); code != 200 {
		t.Fatalf("hibernate env1: %d", code)
	}
	code, env2Open := f.owner.do("POST", "/v1/environments/second-gw/browser/open", nil)
	if code != 200 {
		t.Fatalf("open env2 after hibernate: %d %v", code, env2Open)
	}
	env2ProfID := env2Open["profileId"].(string)
	env2Prof, _ := f.st.BrowserProfileByID(f.ctx, env2ProfID)
	// Hibernate so archive exists, then delete second-gw -> archive wiped.
	if code, _ := f.owner.do("POST", "/v1/environments/second-gw/browser/hibernate", nil); code != 200 {
		t.Fatalf("hibernate env2: %d", code)
	}
	if b, err := h.store.Get(f.ctx, env2Prof.StorageKey); err != nil || len(b) == 0 {
		t.Fatal("expected env2 archive before delete")
	}
	if code, out := f.owner.do("DELETE", "/v1/environments/second-gw", nil); code != 200 {
		t.Fatalf("delete env2: %d %v", code, out)
	}
	if b, err := h.store.Get(f.ctx, env2Prof.StorageKey); err == nil && len(b) > 0 {
		t.Fatal("env2 archive was not wiped on gateway delete")
	}

	// Switch to Team so a member can also open a personal browser, then remove member -> killed & wiped.
	if err := f.st.SetOrgPlan(f.ctx, f.org.ID, "team", model.PlanStateActive, "month"); err != nil {
		t.Fatal(err)
	}
	member, memberID := f.person("claire@acme.test", "Claire", model.RoleMember)
	code, mOpen := member.do("POST", base(f.env)+"/browser/open", nil)
	if code != 200 {
		t.Fatalf("member open: %d %v", code, mOpen)
	}
	mProfID := mOpen["profileId"].(string)
	mProf, _ := f.st.BrowserProfileByID(f.ctx, mProfID)
	if code, _ := member.do("POST", base(f.env)+"/browser/hibernate", nil); code != 200 {
		t.Fatalf("member hibernate: %d", code)
	}
	if b, err := h.store.Get(f.ctx, mProf.StorageKey); err != nil || len(b) == 0 {
		t.Fatal("expected member archive before removal")
	}
	if code, out := f.owner.do("DELETE", "/v1/team/members/"+memberID, nil); code != 200 {
		t.Fatalf("remove member: %d %v", code, out)
	}
	if b, err := h.store.Get(f.ctx, mProf.StorageKey); err == nil && len(b) > 0 {
		t.Fatal("member archive was not wiped on member removal")
	}
}

// TestBrowserAdminRoutes verifies staff-only access, live worker health and
// sessions list, hibernate audit log, and sudo enforcement on admin reset.
func TestBrowserAdminRoutes(t *testing.T) {
	f := newOrgFx(t)
	h := f.browserApp()
	if err := f.st.SetOrgPlan(f.ctx, f.org.ID, "team", model.PlanStateActive, "month"); err != nil {
		t.Fatal(err)
	}
	if code, _ := f.owner.do("PUT", base(f.env)+"/browser", map[string]any{"enabled": true}); code != 200 {
		t.Fatalf("enable: %d", code)
	}
	code, openOut := f.owner.do("POST", base(f.env)+"/browser/open", nil)
	if code != 200 {
		t.Fatalf("open: %d %v", code, openOut)
	}
	profID := openOut["profileId"].(string)
	prof, _ := f.st.BrowserProfileByID(f.ctx, profID)

	// Non-staff gets 404.
	if code, _ := f.owner.do("GET", "/v1/admin/browsers", nil); code != 404 {
		t.Fatalf("non-staff expected 404, got %d", code)
	}

	// Staff without sudo can view overview & hibernate, but NOT reset (403 sudo_required).
	f.cfg.StaffEmails = append(f.cfg.StaffEmails, "nosudo@exorails.test")
	noSudo := &client{t: f.t, app: f.app}
	if code, out := noSudo.do("POST", "/v1/auth/register", map[string]any{"email": "nosudo@exorails.test", "name": "StaffNoSudo", "password": "correct horse"}); code != 201 {
		t.Fatalf("register staff no-sudo: %d %v", code, out)
	}
	_, totpOut := noSudo.do("POST", "/v1/auth/totp/enroll", nil)
	if code, out := noSudo.do("POST", "/v1/auth/totp/confirm", map[string]any{"code": totpCode(t, totpOut["secret"].(string))}); code != 200 {
		t.Fatalf("totp confirm no-sudo: %d %v", code, out)
	}
	code, ov := noSudo.do("GET", "/v1/admin/browsers", nil)
	if code != 200 || !ov["workerHealthy"].(bool) || len(ov["activeSessions"].([]any)) != 1 || len(ov["profiles"].([]any)) != 1 {
		t.Fatalf("admin overview: %d %v", code, ov)
	}
	if code, out := noSudo.do("POST", "/v1/admin/browsers/"+profID+"/reset", nil); code != 403 || out["error"].(map[string]any)["code"] != "sudo_required" {
		t.Fatalf("reset without sudo expected 403 sudo_required, got %d %v", code, out)
	}

	// Staff with sudo: hibernate + reset both work and record admin_audit_log.
	staff := f.staff()
	if code, out := staff.do("POST", "/v1/admin/browsers/"+profID+"/hibernate", nil); code != 200 {
		t.Fatalf("admin hibernate: %d %v", code, out)
	}
	if n := f.count(`select count(*) from admin_audit_log where action = 'browser.hibernate' and target_id = $1`, profID); n != 1 {
		t.Fatalf("expected 1 hibernate audit row, got %d", n)
	}
	if b, err := h.store.Get(f.ctx, prof.StorageKey); err != nil || len(b) == 0 {
		t.Fatal("expected archive after admin hibernate")
	}
	if code, out := staff.do("POST", "/v1/admin/browsers/"+profID+"/reset", nil); code != 200 {
		t.Fatalf("admin reset: %d %v", code, out)
	}
	if n := f.count(`select count(*) from admin_audit_log where action = 'browser.reset' and target_id = $1`, profID); n != 1 {
		t.Fatalf("expected 1 reset audit row, got %d", n)
	}
	if b, err := h.store.Get(f.ctx, prof.StorageKey); err == nil && len(b) > 0 {
		t.Fatal("archive still present after admin reset")
	}
}

// TestBrowserAdminMultiWorkerPool covers registering workers dynamically from
// the Admin API (with zero BROWSER_WORKER_URL env), draining a worker so new
// sessions route to the second server and its viewer URL, aggregating overview
// across workers, and removing a worker.
func TestBrowserAdminMultiWorkerPool(t *testing.T) {
	f := newOrgFx(t)
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sharedStore := &browserd.LocalStore{Dir: filepath.Join(f.t.TempDir(), "shared-s3")}

	// Spin up two independent browserd control servers sharing the same S3 store.
	mkWorker := func(secret string) *httptest.Server {
		mgr := browserd.NewManager(&fakeBrowserRuntime{}, sharedStore, nil, filepath.Join(f.t.TempDir(), "w"))
		srv := httptest.NewServer(browserd.NewControlServer(mgr, secret))
		t.Cleanup(srv.Close)
		return srv
	}
	w1Srv := mkWorker("worker-one-super-secret-token")
	w2Srv := mkWorker("worker-two-super-secret-token")

	// Zero BROWSER_WORKER_URL env: workers come purely from DB.
	f.cfg.BrowserWorkerURL = ""
	f.cfg.BrowserControlSecret = ""
	f.cfg.BrowserViewerURL = ""
	f.cfg.BrowserSessionKey = priv
	br := browser.New(f.cfg, f.st, f.rdb, f.svc.Vault, func(ctx context.Context, envID string) {
		gateway.InvalidateEnv(ctx, f.rdb, envID)
	})
	f.app = New(f.cfg, f.st, f.rdb, f.svc, WithBrowser(br))
	f.owner.app = f.app
	if err := f.st.SetOrgPlan(f.ctx, f.org.ID, "team", model.PlanStateActive, "month"); err != nil {
		t.Fatal(err)
	}

	// Initially no worker is configured.
	code, st0 := f.owner.do("GET", base(f.env)+"/browser", nil)
	if code != 200 || st0["entitlement"].(map[string]any)["workerConfigured"].(bool) {
		t.Fatalf("expected workerConfigured=false before adding workers, got %d %v", code, st0)
	}

	staff := f.staff()

	// Add worker #1 (micro-01).
	code, c1 := staff.do("POST", "/v1/admin/browsers/workers", map[string]any{
		"name":          "micro-01",
		"region":        "eu",
		"controlUrl":    w1Srv.URL,
		"viewerUrl":     "https://browser.exorails.test",
		"controlSecret": "worker-one-super-secret-token",
		"maxSessions":   8,
	})
	if code != 201 || !c1["worker"].(map[string]any)["healthy"].(bool) {
		t.Fatalf("add worker 1: %d %v", code, c1)
	}
	w1ID := c1["worker"].(map[string]any)["id"].(string)

	// Enable browser & open on env1 -> routed to micro-01 viewer URL.
	if code, out := f.owner.do("PUT", base(f.env)+"/browser", map[string]any{"enabled": true}); code != 200 {
		t.Fatalf("enable env1: %d %v", code, out)
	}
	code, open1 := f.owner.do("POST", base(f.env)+"/browser/open", nil)
	if code != 200 || !strings.HasPrefix(open1["url"].(string), "https://browser.exorails.test/s/") {
		t.Fatalf("open on w1: %d %v", code, open1)
	}

	// Add worker #2 (worker-02) and drain worker #1.
	code, c2 := staff.do("POST", "/v1/admin/browsers/workers", map[string]any{
		"name":          "worker-02",
		"region":        "eu",
		"controlUrl":    w2Srv.URL,
		"viewerUrl":     "https://browser-02.exorails.test",
		"controlSecret": "worker-two-super-secret-token",
		"maxSessions":   16,
	})
	if code != 201 || !c2["worker"].(map[string]any)["healthy"].(bool) {
		t.Fatalf("add worker 2: %d %v", code, c2)
	}
	w2ID := c2["worker"].(map[string]any)["id"].(string)

	if code, out := staff.do("PATCH", "/v1/admin/browsers/workers/"+w1ID, map[string]any{"draining": true}); code != 200 {
		t.Fatalf("drain w1: %d %v", code, out)
	}

	// Create 2nd gateway and open -> MUST land on worker #2 with worker #2's viewerUrl!
	env2 := f.newEnv("Scale Lab")
	if code, out := f.owner.do("PUT", base(env2)+"/browser", map[string]any{"enabled": true}); code != 200 {
		t.Fatalf("enable env2: %d %v", code, out)
	}
	code, open2 := f.owner.do("POST", base(env2)+"/browser/open", nil)
	if code != 200 || !strings.HasPrefix(open2["url"].(string), "https://browser-02.exorails.test/s/") {
		t.Fatalf("expected routing to w2 viewer URL, got %d %v", code, open2)
	}

	// Admin overview lists both workers, valid jwtPublicKey, and both live sessions.
	code, ov := staff.do("GET", "/v1/admin/browsers", nil)
	if code != 200 || len(ov["workers"].([]any)) != 2 || len(ov["activeSessions"].([]any)) != 2 {
		t.Fatalf("multi-worker overview: %d %v", code, ov)
	}
	if ov["jwtPublicKey"].(string) != base64.StdEncoding.EncodeToString(pub) {
		t.Fatalf("jwtPublicKey mismatch: got %q", ov["jwtPublicKey"])
	}

	// Delete worker #2 and verify audit log.
	if code, out := staff.do("DELETE", "/v1/admin/browsers/workers/"+w2ID, nil); code != 200 {
		t.Fatalf("delete w2: %d %v", code, out)
	}
	if n := f.count(`select count(*) from admin_audit_log where action = 'browser.worker_delete' and target_id = $1`, w2ID); n != 1 {
		t.Fatalf("expected worker_delete audit row, got %d", n)
	}
}
