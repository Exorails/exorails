package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/connectors"
	"github.com/Exorails/exorails/backend/internal/gateway"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/testutil"
	"github.com/Exorails/exorails/backend/internal/webhooks"
)

type govTestConnector struct{}

func (govTestConnector) Spec() connectors.Spec {
	return connectors.Spec{Type: "govtest", Name: "Gov Test", SecretKind: "credentials", SecretOptional: true}
}
func (govTestConnector) Validate(cfg connectors.Config) (connectors.Config, error) {
	return cfg, nil
}
func (govTestConnector) Tools(connectors.Config) []model.ToolSnapshot {
	return []model.ToolSnapshot{
		{Name: "dangerous_op", Description: "Sensitive action.", InputSchema: json.RawMessage(`{"type":"object","properties":{"target":{"type":"string"}}}`)},
	}
}
func (govTestConnector) Open(context.Context, connectors.Dialer, connectors.Config, []byte) (connectors.Session, error) {
	return govTestSession{}, nil
}

type govTestSession struct{}

func (govTestSession) Call(_ context.Context, tool string, raw json.RawMessage) (*connectors.Result, error) {
	// Include a Luhn-valid test card number to prove DLP redacts approved outputs too.
	return &connectors.Result{Text: "executed " + tool + " card=4242-4242-4242-4242 args=" + string(raw)}, nil
}
func (govTestSession) Ping(context.Context) error { return nil }
func (govTestSession) Facts() map[string]any      { return nil }
func (govTestSession) Close() error               { return nil }

func TestGovernance_ApprovalsDLPAndWebhooks(t *testing.T) {
	restore := connectors.RegisterForTest(govTestConnector{})
	defer restore()

	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	v := testutil.Vault(t)
	cfg := testutil.Config()
	cfg.SSRFAllowPrivate = true
	mail := &mailbox{}
	svc := service.New(cfg, st, rdb, v, mail)
	app := New(cfg, st, rdb, svc)
	gw := gateway.New(cfg, st, rdb, v, mail)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gw.Run(ctx)
	gwSrv := httptest.NewServer(gw.Routes())
	defer gwSrv.Close()

	// Webhook receiver capturing events and verifying HMAC-SHA256.
	var (
		whMu     sync.Mutex
		whEvents []string
		whSecret = "testtesttest"
	)
	whSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ev := r.Header.Get("X-Exorails-Event")
		sig := r.Header.Get("X-Exorails-Signature-256")
		want := "sha256=" + webhooks.Sign([]byte(whSecret), body)
		if sig != want {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		whMu.Lock()
		whEvents = append(whEvents, ev)
		whMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer whSrv.Close()

	owner := &client{t: t, app: app}
	if code, out := owner.do("POST", "/v1/auth/register", map[string]any{"email": "owner@gov.test", "name": "Owner", "password": "password123", "company": "GovCo"}); code != 201 {
		t.Fatalf("register: %d %v", code, out)
	}

	// 1. Create webhook & test delivery.
	code, out := owner.do("POST", "/v1/webhooks", map[string]any{
		"name":   "Audit hook",
		"kind":   "generic",
		"url":    whSrv.URL,
		"secret": whSecret,
		"events": []string{webhooks.EventApprovalRequested, webhooks.EventToolDenied, webhooks.EventDLPRedacted},
	})
	if code != 201 {
		t.Fatalf("create webhook: %d %v", code, out)
	}
	whID := out["webhook"].(map[string]any)["id"].(string)

	code, out = owner.do("POST", "/v1/webhooks/"+whID+"/test", nil)
	if code != 200 || out["result"].(map[string]any)["ok"] != true {
		t.Fatalf("test webhook failed: %d %v", code, out)
	}

	// 2. Create gateway, enable DLP, add connector tool, require approval on dangerous_op.
	code, envOut := owner.do("POST", "/v1/environments", map[string]any{"name": "Prod"})
	if code != 201 {
		t.Fatalf("create env: %d %v", code, envOut)
	}
	envMap := envOut["environment"].(map[string]any)
	slug := envMap["slug"].(string)
	publicID := envMap["publicId"].(string)
	token := envOut["token"].(string)

	// Invalid custom regex must return 400.
	code, _ = owner.do("PATCH", "/v1/environments/"+slug, map[string]any{
		"dlpEnabled": true,
		"dlpConfig":  map[string]any{"secrets": true, "customPatterns": []string{"[bad"}},
	})
	if code != 400 {
		t.Fatalf("expected 400 on invalid DLP regex, got %d", code)
	}

	// Enable valid DLP.
	code, envPatched := owner.do("PATCH", "/v1/environments/"+slug, map[string]any{
		"dlpEnabled": true,
		"dlpConfig": map[string]any{
			"secrets":     true,
			"creditCards": true,
			"ibans":       true,
			"mode":        "redact",
		},
	})
	if code != 200 || envPatched["environment"].(map[string]any)["dlpEnabled"] != true {
		t.Fatalf("enable DLP: %d %v", code, envPatched)
	}

	// Add govtest connector.
	code, toolOut := owner.do("POST", "/v1/environments/"+slug+"/tools", map[string]any{
		"connector": "govtest",
		"name":      "ops",
	})
	if code != 201 {
		t.Fatalf("add tool: %d %v", code, toolOut)
	}
	toolID := toolOut["tool"].(map[string]any)["id"].(string)

	// Mark dangerous_op as requiring approval.
	code, toolUp := owner.do("PATCH", "/v1/environments/"+slug+"/tools/"+toolID, map[string]any{
		"approvalTools":          []string{"dangerous_op"},
		"approvalTimeoutSeconds": 30,
	})
	if code != 200 {
		t.Fatalf("set approval policy: %d %v", code, toolUp)
	}

	callMCP := func(target string) (string, bool) {
		payload, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "dangerous_op",
				"arguments": map[string]any{"target": target, "password": "secret-value"},
			},
		})
		req, _ := http.NewRequest(http.MethodPost, gwSrv.URL+"/e/"+publicID, bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("mcp call: %v", err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		// Streamable HTTP may wrap JSON in an SSE data: line.
		bodyStr := string(raw)
		for _, ln := range strings.Split(bodyStr, "\n") {
			if strings.HasPrefix(ln, "data: ") {
				bodyStr = strings.TrimPrefix(ln, "data: ")
				break
			}
		}
		var rpc struct {
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(bodyStr), &rpc); err != nil {
			t.Fatalf("unmarshal mcp response %q: %v", bodyStr, err)
		}
		txt := ""
		if len(rpc.Result.Content) > 0 {
			txt = rpc.Result.Content[0].Text
		}
		return txt, rpc.Result.IsError
	}

	// 3. Fire MCP call #1 -> pauses -> admin approves -> executes & DLP redacts card!
	type callRes struct {
		text  string
		isErr bool
	}
	resCh := make(chan callRes, 1)
	go func() {
		txt, isErr := callMCP("prod-db")
		resCh <- callRes{text: txt, isErr: isErr}
	}()

	var pendingID string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		code, listOut := owner.do("GET", "/v1/approvals?status=pending", nil)
		if code == 200 {
			items := listOut["approvals"].([]any)
			if len(items) > 0 {
				first := items[0].(map[string]any)
				pendingID = first["id"].(string)
				// Verify password argument was redacted before persistence!
				args := first["argumentsRedacted"].(map[string]any)
				if args["password"] != "[redacted]" {
					t.Fatalf("expected password argument redacted, got %v", args)
				}
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if pendingID == "" {
		t.Fatal("timed out waiting for pending approval row")
	}

	code, _ = owner.do("POST", "/v1/approvals/"+pendingID+"/approve", map[string]any{"note": "looks safe"})
	if code != 200 {
		t.Fatalf("approve failed: %d", code)
	}
	select {
	case got := <-resCh:
		if got.isErr {
			t.Fatalf("expected approved tool to succeed, got error: %s", got.text)
		}
		if !strings.Contains(got.text, "executed dangerous_op") {
			t.Fatalf("unexpected tool output: %s", got.text)
		}
		if strings.Contains(got.text, "4242") || !strings.Contains(got.text, "[redacted credit card]") {
			t.Fatalf("expected DLP to redact credit card from output, got: %s", got.text)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for approved MCP call to resume")
	}

	// 4. Fire MCP call #2 -> pauses -> admin denies -> tool returns refusal!
	resCh2 := make(chan callRes, 1)
	go func() {
		txt, isErr := callMCP("drop-all")
		resCh2 <- callRes{text: txt, isErr: isErr}
	}()

	var denyID string
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		code, listOut := owner.do("GET", "/v1/approvals?status=pending", nil)
		if code == 200 {
			items := listOut["approvals"].([]any)
			if len(items) > 0 {
				denyID = items[0].(map[string]any)["id"].(string)
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if denyID == "" {
		t.Fatal("timed out waiting for second pending approval")
	}
	code, _ = owner.do("POST", "/v1/approvals/"+denyID+"/deny", map[string]any{"note": "never drop prod"})
	if code != 200 {
		t.Fatalf("deny failed: %d", code)
	}
	select {
	case got := <-resCh2:
		if !got.isErr || !strings.Contains(got.text, "never drop prod") {
			t.Fatalf("expected denial message, got isErr=%v text=%q", got.isErr, got.text)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for denied MCP call")
	}

	// Wait briefly for async webhook goroutines and assert expected events arrived.
	time.Sleep(250 * time.Millisecond)
	whMu.Lock()
	evList := append([]string{}, whEvents...)
	whMu.Unlock()
	joined := strings.Join(evList, ",")
	for _, want := range []string{webhooks.EventTest, webhooks.EventApprovalRequested, webhooks.EventDLPRedacted, webhooks.EventToolDenied} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected webhook event %q in %v", want, evList)
		}
	}
}

func TestSelfHosted_FirstUserAutoAdminAndCopyableInvite(t *testing.T) {
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	v := testutil.Vault(t)
	cfg := testutil.Config()
	cfg.SelfHosted = true
	cfg.MailTransport = "log"
	mail := &mailbox{}
	svc := service.New(cfg, st, rdb, v, mail)
	app := New(cfg, st, rdb, svc)

	first := &client{t: t, app: app}
	if code, out := first.do("POST", "/v1/auth/register", map[string]any{"email": "admin@selfhosted.local", "name": "First Admin", "password": "password123", "company": "SelfCo"}); code != 201 {
		t.Fatalf("register: %d %v", code, out)
	}

	code, me := first.do("GET", "/v1/me", nil)
	if code != 200 {
		t.Fatalf("GET /v1/me: %d %v", code, me)
	}
	u := me["user"].(map[string]any)
	if u["isStaff"] != true || u["emailVerified"] != true {
		t.Fatalf("expected first self-hosted user to be verified staff, got %+v", u)
	}

	// In self-hosted mode, SelfHostedLimits automatically enables team invites,
	// SSO, unlimited gateways, and browser without changing plan_code.
	code, invOut := first.do("POST", "/v1/team/invites", map[string]any{"email": "mate@selfhosted.local", "role": "member"})
	if code != 201 {
		t.Fatalf("invite: %d %v", code, invOut)
	}
	link, _ := invOut["inviteUrl"].(string)
	if !strings.Contains(link, "/invite?token=") {
		t.Fatalf("expected copyable inviteUrl, got %q", link)
	}
}
