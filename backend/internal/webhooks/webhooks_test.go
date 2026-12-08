package webhooks

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/netguard"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

func TestWebhookDelivery_HMACAndFormats(t *testing.T) {
	var (
		gotSig   string
		gotEvent string
		gotBody  []byte
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get("X-Exorails-Signature-256")
		gotEvent = r.Header.Get("X-Exorails-Event")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	v := testutil.Vault(t)
	guard := &netguard.Guard{AllowPrivate: true}
	d := New(nil, v, guard, "https://app.example.com")

	secret := "testtesttest"
	enc, err := v.SealSystem("webhook:wh-1", []byte(secret))
	if err != nil {
		t.Fatal(err)
	}

	// Generic HMAC signed JSON.
	res := d.deliver(context.Background(), &model.OrgWebhook{
		ID: "wh-1", OrgID: "org-1", Name: "SIEM", Kind: "generic", URL: srv.URL, SecretEnc: enc,
	}, Event{
		Type: EventApprovalRequested, OrgID: "org-1", EnvName: "prod", Title: "Approval needed", Summary: "Run ssh",
	})
	if !res.OK || res.StatusCode != 200 {
		t.Fatalf("expected 200 OK, got %+v", res)
	}
	if gotEvent != EventApprovalRequested {
		t.Fatalf("wrong event header: %q", gotEvent)
	}
	wantSig := "sha256=" + Sign([]byte(secret), gotBody)
	if gotSig != wantSig {
		t.Fatalf("HMAC mismatch: got %q want %q", gotSig, wantSig)
	}

	// Slack format.
	res = d.deliver(context.Background(), &model.OrgWebhook{
		ID: "wh-2", OrgID: "org-1", Name: "Slack", Kind: "slack", URL: srv.URL,
	}, Event{
		Type: EventDLPRedacted, OrgID: "org-1", EnvName: "prod", Title: "DLP redacted", Summary: "2 secrets scrubbed",
	})
	if !res.OK {
		t.Fatalf("slack delivery failed: %+v", res)
	}
	var slackMsg map[string]any
	if err := json.Unmarshal(gotBody, &slackMsg); err != nil || slackMsg["blocks"] == nil {
		t.Fatalf("expected slack blocks payload, got %s", string(gotBody))
	}

	// Discord format.
	res = d.deliver(context.Background(), &model.OrgWebhook{
		ID: "wh-3", OrgID: "org-1", Name: "Discord", Kind: "discord", URL: srv.URL,
	}, Event{
		Type: EventToolDenied, OrgID: "org-1", EnvName: "prod", Title: "Denied", Summary: "Admin denied call", Severity: "bad",
	})
	if !res.OK {
		t.Fatalf("discord delivery failed: %+v", res)
	}
	var discordMsg map[string]any
	if err := json.Unmarshal(gotBody, &discordMsg); err != nil || discordMsg["embeds"] == nil {
		t.Fatalf("expected discord embeds payload, got %s", string(gotBody))
	}

	// Strict SSRF guard blocks loopback URLs.
	strict := New(nil, v, &netguard.Guard{AllowPrivate: false}, "https://app.example.com")
	if _, err := strict.ValidateURL("http://127.0.0.1:8080/hook"); err == nil {
		t.Fatal("expected SSRF guard to block loopback webhook URL")
	}
	if _, err := strict.ValidateURL("http://example.com/hook"); err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("expected https requirement error, got %v", err)
	}
}
