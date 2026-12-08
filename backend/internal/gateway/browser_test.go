package gateway

import (
	"context"
	"encoding/base64"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Exorails/exorails/backend/internal/browserd"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
)

type fakeBrowserCall struct {
	orgID  string
	envID  string
	userID string
	tool   string
	args   map[string]any
}

type fakeBrowserRunner struct {
	enabled bool
	mu      sync.Mutex
	calls   []fakeBrowserCall
	handler func(c fakeBrowserCall) (browserd.ExecResult, error)
}

func (f *fakeBrowserRunner) Enabled() bool { return f.enabled }

func (f *fakeBrowserRunner) ExecTool(_ context.Context, org *model.Org, env *model.Environment, userID *string, tool string, args map[string]any) (browserd.ExecResult, error) {
	uid := ""
	if userID != nil {
		uid = *userID
	}
	c := fakeBrowserCall{orgID: org.ID, envID: env.ID, userID: uid, tool: tool, args: args}
	f.mu.Lock()
	f.calls = append(f.calls, c)
	f.mu.Unlock()
	if f.handler != nil {
		return f.handler(c)
	}
	return browserd.ExecResult{Text: "ok:" + tool + ":" + uid}, nil
}

// TestGatewayBrowserToolsExposureBillingAndAccess covers the full MCP surface:
// tools appear only when enabled on the gateway, every call increments the
// plan call counter once, screenshots come back as ImageContent, each member
// calls with their own userID, and revoking membership blocks subsequent calls.
func TestGatewayBrowserToolsExposureBillingAndAccess(t *testing.T) {
	shortMemberships(t, 20*time.Millisecond)
	up := fakeUpstream(t)
	gw, srv, fx := setup(t, up.URL)
	ctx := context.Background()

	runner := &fakeBrowserRunner{
		enabled: true,
		handler: func(c fakeBrowserCall) (browserd.ExecResult, error) {
			if c.tool == "browser_screenshot" {
				return browserd.ExecResult{
					OK:   true,
					Text: "Screenshot captured",
					Screenshot: &browserd.ScreenshotResult{
						URL:        "https://example.com",
						Title:      "Example",
						MimeType:   "image/jpeg",
						DataBase64: base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8, 0xff}),
					},
				}, nil
			}
			if c.tool == "browser_request_human" {
				return browserd.ExecResult{
					Text:       "Waiting for human: Please complete 2FA\nOpen the isolated browser in Exorails to complete this step: https://exorails.test/gateways/acme-api/browser",
					NeedsHuman: true,
				}, nil
			}
			return browserd.ExecResult{Text: "ran=" + c.tool + " user=" + c.userID}, nil
		},
	}
	gw.SetBrowser(runner)

	// Disabled by default: zero browser_* tools exposed.
	sess0 := connect(t, fx.url)
	tools0, err := sess0.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools0.Tools {
		if strings.HasPrefix(tl.Name, "browser_") {
			t.Fatalf("unexpected browser tool while disabled: %s", tl.Name)
		}
	}

	// Enable isolated browser on the gateway and invalidate config.
	if _, err := fx.st.UpsertEnvBrowserSettings(ctx, model.EnvBrowserSettings{
		EnvID:              fx.env.ID,
		Enabled:            true,
		Mode:               model.BrowserModePersonal,
		SharedViewerAccess: model.BrowserAccessAdmins,
		PolicyMode:         string(browserd.PolicyOpen),
		PolicyDomains:      []string{},
	}); err != nil {
		t.Fatal(err)
	}
	if err := fx.st.BumpEnvConfig(ctx, fx.env.ID); err != nil {
		t.Fatal(err)
	}
	settle(t, gw, fx.env.ID)

	sess := connect(t, fx.url)
	tools, err := sess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, tl := range tools.Tools {
		have[tl.Name] = true
	}
	want := []string{
		"browser_navigate", "browser_snapshot", "browser_click", "browser_type",
		"browser_select", "browser_press", "browser_scroll", "browser_wait",
		"browser_screenshot", "browser_tabs", "browser_back", "browser_forward",
		"browser_request_human",
	}
	for _, name := range want {
		if !have[name] {
			t.Fatalf("missing browser tool %q in %v", name, have)
		}
	}

	// Execute browser_navigate: increments monthly call counter by 1.
	before, _ := gw.usage.count(ctx, fx.org.ID)
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "browser_navigate",
		Arguments: map[string]any{"url": "https://example.com"},
	})
	if err != nil || res.IsError {
		t.Fatalf("navigate failed: %v %+v", err, res)
	}
	mara, _ := fx.st.UserByEmail(ctx, "mara@lindqvist.dev")
	if got := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(got, "user="+mara.ID) {
		t.Fatalf("unexpected navigate output: %q", got)
	}
	if after, _ := gw.usage.count(ctx, fx.org.ID); after != before+1 {
		t.Fatalf("call count did not increment by 1: before=%d after=%d", before, after)
	}

	// Screenshot returns ImageContent + image/png.
	shot, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "browser_screenshot", Arguments: map[string]any{}})
	if err != nil || shot.IsError {
		t.Fatalf("screenshot failed: %v %+v", err, shot)
	}
	var gotImg *mcp.ImageContent
	for _, c := range shot.Content {
		if ic, ok := c.(*mcp.ImageContent); ok {
			gotImg = ic
		}
	}
	if gotImg == nil || gotImg.MIMEType != "image/jpeg" || len(gotImg.Data) == 0 {
		t.Fatalf("expected ImageContent image/png, got %+v", shot.Content)
	}

	// Human-in-the-loop helper returns link to console browser page.
	hl, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "browser_request_human",
		Arguments: map[string]any{"reason": "Please complete 2FA"},
	})
	if err != nil || hl.IsError {
		t.Fatalf("request_human failed: %v %+v", err, hl)
	}
	if got := hl.Content[0].(*mcp.TextContent).Text; !strings.Contains(got, "/gateways/acme-api/browser") {
		t.Fatalf("request_human missing console URL: %q", got)
	}

	// Second user calls with their own userID; revoking their membership blocks them immediately.
	bob, err := fx.st.CreateUser(ctx, "bob@acme.dev", "Bob", nil, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := fx.st.AddMember(ctx, fx.org.ID, bob.ID, model.RoleMember); err != nil {
		t.Fatal(err)
	}
	bobTok := ids.NewEnvKeyToken()
	if _, err := fx.st.CreateEnvKey(ctx, fx.env.ID, &bob.ID, "url", ids.Hash(bobTok), ids.Prefix(bobTok), "", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	bobURL := srv.URL + "/e/" + fx.env.PublicID + "/" + bobTok
	bobSess := connect(t, bobURL)
	bobRes, err := bobSess.CallTool(ctx, &mcp.CallToolParams{Name: "browser_snapshot", Arguments: map[string]any{}})
	if err != nil || bobRes.IsError {
		t.Fatalf("bob snapshot failed: %v %+v", err, bobRes)
	}
	if got := bobRes.Content[0].(*mcp.TextContent).Text; !strings.Contains(got, "user="+bob.ID) {
		t.Fatalf("bob got wrong user context: %q", got)
	}

	// Remove Bob from org: existing warm MCP session must be denied on next browser tool call.
	if err := fx.st.RemoveMember(ctx, fx.org.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(35 * time.Millisecond)
	denied, err := bobSess.CallTool(ctx, &mcp.CallToolParams{Name: "browser_snapshot", Arguments: map[string]any{}})
	if err == nil && !denied.IsError {
		t.Fatalf("removed member was still allowed to call browser_snapshot: %+v", denied)
	}

	// Disabling browser removes tools cleanly.
	if _, err := fx.st.UpsertEnvBrowserSettings(ctx, model.EnvBrowserSettings{
		EnvID:              fx.env.ID,
		Enabled:            false,
		Mode:               model.BrowserModePersonal,
		SharedViewerAccess: model.BrowserAccessAdmins,
		PolicyMode:         string(browserd.PolicyOpen),
		PolicyDomains:      []string{},
	}); err != nil {
		t.Fatal(err)
	}
	_ = fx.st.BumpEnvConfig(ctx, fx.env.ID)
	settle(t, gw, fx.env.ID)
	sessAfter := connect(t, fx.url)
	toolsAfter, err := sessAfter.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range toolsAfter.Tools {
		if strings.HasPrefix(tl.Name, "browser_") {
			t.Fatalf("disabled browser still exposed tool %s", tl.Name)
		}
	}
}
