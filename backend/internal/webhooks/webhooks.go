// Package webhooks dispatches outbound audit and security alerts to
// organization-configured endpoints (Slack, Discord, or generic HMAC-SHA256
// signed JSON) through the SSRF guard.
package webhooks

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/netguard"
	"github.com/Exorails/exorails/backend/internal/redact"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/vault"
)

// Supported webhook event names.
const (
	EventApprovalRequested = "approval.requested"
	EventToolDenied        = "tool.denied"
	EventDLPRedacted       = "dlp.redacted"
	EventToolError         = "tool.error"
	EventGrantExpired      = "grant.expired"
	EventConnectOffline    = "connect.offline"
	EventTest              = "webhook.test"
)

// AllEvents is the ordered set of subscribable event names.
var AllEvents = []string{
	EventApprovalRequested,
	EventToolDenied,
	EventDLPRedacted,
	EventToolError,
	EventGrantExpired,
	EventConnectOffline,
}

// ValidKind reports whether k is a supported webhook payload format.
func ValidKind(k string) bool {
	return k == "generic" || k == "slack" || k == "discord"
}

// ValidEvent reports whether ev is a subscribable event name.
func ValidEvent(ev string) bool {
	return slices.Contains(AllEvents, ev)
}

// Event is one outbound notification payload.
type Event struct {
	Type     string         `json:"event"`
	OrgID    string         `json:"orgId"`
	EnvID    string         `json:"envId,omitempty"`
	EnvName  string         `json:"envName,omitempty"`
	Title    string         `json:"title"`
	Summary  string         `json:"summary"`
	Severity string         `json:"severity,omitempty"` // info | warn | bad
	URL      string         `json:"url,omitempty"`
	Data     map[string]any `json:"data,omitempty"`
}

// DeliveryResult summarizes a single webhook delivery attempt.
type DeliveryResult struct {
	OK         bool   `json:"ok"`
	StatusCode int    `json:"statusCode"`
	Error      string `json:"error,omitempty"`
}

// Dispatcher sends webhook notifications using the SSRF-guarded HTTP client.
type Dispatcher struct {
	store  *store.Store
	vault  *vault.Vault
	guard  *netguard.Guard
	client *http.Client
	appURL string
}

// New builds a webhook dispatcher.
func New(st *store.Store, v *vault.Vault, guard *netguard.Guard, appURL string) *Dispatcher {
	if guard == nil {
		guard = &netguard.Guard{}
	}
	return &Dispatcher{
		store:  st,
		vault:  v,
		guard:  guard,
		appURL: strings.TrimRight(appURL, "/"),
		client: &http.Client{
			Transport:     guard.Transport(),
			CheckRedirect: guard.CheckRedirect,
			Timeout:       8 * time.Second,
		},
	}
}

// ValidateURL verifies that a webhook destination URL is safe to dial.
func (d *Dispatcher) ValidateURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("webhook URL is required")
	}
	u, err := d.guard.ValidateURL(raw)
	if err != nil {
		return "", err
	}
	if u.Scheme != "https" && !d.guard.AllowPrivate {
		return "", errors.New("webhook URL must use https://")
	}
	return u.String(), nil
}

// DispatchAsync fans out ev to all enabled org webhooks subscribed to ev.Type
// without blocking the caller.
func (d *Dispatcher) DispatchAsync(ev Event) {
	if d == nil || d.store == nil || ev.OrgID == "" || ev.Type == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		d.Dispatch(ctx, ev)
	}()
}

// Dispatch delivers ev synchronously to every matching org webhook.
func (d *Dispatcher) Dispatch(ctx context.Context, ev Event) {
	if d == nil || d.store == nil || ev.OrgID == "" || ev.Type == "" {
		return
	}
	hooks, err := d.store.EnabledWebhooksForEvent(ctx, ev.OrgID, ev.Type)
	if err != nil || len(hooks) == 0 {
		return
	}
	for i := range hooks {
		h := hooks[i]
		res := d.deliver(ctx, &h, ev)
		var statusPtr *int
		if res.StatusCode > 0 {
			sc := res.StatusCode
			statusPtr = &sc
		}
		errMsg := redact.Truncate(redact.String(res.Error), 300)
		if err := d.store.RecordWebhookDelivery(ctx, h.ID, statusPtr, errMsg); err != nil {
			slog.Warn("webhooks: record delivery", "webhook", h.ID, "err", err)
		}
	}
}

// SendTest sends a synchronous test event to one webhook and records the status.
func (d *Dispatcher) SendTest(ctx context.Context, h *model.OrgWebhook) DeliveryResult {
	ev := Event{
		Type:     EventTest,
		OrgID:    h.OrgID,
		Title:    "Exorails webhook test",
		Summary:  fmt.Sprintf("Test notification for webhook %q.", h.Name),
		Severity: "info",
		URL:      d.appURL + "/settings",
		Data:     map[string]any{"webhookId": h.ID, "webhookName": h.Name},
	}
	res := d.deliver(ctx, h, ev)
	var statusPtr *int
	if res.StatusCode > 0 {
		sc := res.StatusCode
		statusPtr = &sc
	}
	errMsg := redact.Truncate(redact.String(res.Error), 300)
	_ = d.store.RecordWebhookDelivery(ctx, h.ID, statusPtr, errMsg)
	return res
}

func (d *Dispatcher) deliver(ctx context.Context, h *model.OrgWebhook, ev Event) DeliveryResult {
	if _, err := d.ValidateURL(h.URL); err != nil {
		return DeliveryResult{OK: false, Error: err.Error()}
	}
	deliveryID := ids.NewString()
	now := time.Now().UTC()
	body, err := formatPayload(h.Kind, deliveryID, now, ev)
	if err != nil {
		return DeliveryResult{OK: false, Error: err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.URL, bytes.NewReader(body))
	if err != nil {
		return DeliveryResult{OK: false, Error: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Exorails-Webhooks/1.0")
	req.Header.Set("X-Exorails-Event", ev.Type)
	req.Header.Set("X-Exorails-Delivery", deliveryID)
	req.Header.Set("X-Exorails-Timestamp", fmt.Sprintf("%d", now.Unix()))

	// Sign generic webhooks (and any webhook with a stored secret) using HMAC-SHA256.
	if len(h.SecretEnc) > 0 && d.vault != nil {
		secret, err := d.vault.OpenSystem("webhook:"+h.ID, h.SecretEnc)
		if err == nil && len(secret) > 0 {
			sig := Sign(secret, body)
			vault.Zero(secret)
			req.Header.Set("X-Exorails-Signature-256", "sha256="+sig)
		}
	}

	resp, err := d.client.Do(req)
	if err != nil {
		return DeliveryResult{OK: false, Error: err.Error()}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return DeliveryResult{OK: true, StatusCode: resp.StatusCode}
	}
	return DeliveryResult{
		OK:         false,
		StatusCode: resp.StatusCode,
		Error:      fmt.Sprintf("HTTP %d", resp.StatusCode),
	}
}

// Sign computes the hex HMAC-SHA256 signature of payload under secret.
func Sign(secret, payload []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

func formatPayload(kind, deliveryID string, ts time.Time, ev Event) ([]byte, error) {
	switch kind {
	case "slack":
		return formatSlack(ts, ev)
	case "discord":
		return formatDiscord(ts, ev)
	default:
		return json.Marshal(map[string]any{
			"id":         deliveryID,
			"event":      ev.Type,
			"occurredAt": ts.Format(time.RFC3339),
			"orgId":      ev.OrgID,
			"envId":      ev.EnvID,
			"envName":    ev.EnvName,
			"title":      ev.Title,
			"summary":    ev.Summary,
			"severity":   ev.Severity,
			"url":        ev.URL,
			"data":       ev.Data,
		})
	}
}

func formatSlack(ts time.Time, ev Event) ([]byte, error) {
	text := fmt.Sprintf("*%s*\n%s", ev.Title, ev.Summary)
	if ev.URL != "" {
		text += fmt.Sprintf("\n<%s|Open in Exorails>", ev.URL)
	}
	blocks := []map[string]any{
		{
			"type": "section",
			"text": map[string]any{"type": "mrkdwn", "text": text},
		},
	}
	var fields []map[string]any
	fields = append(fields, map[string]any{"type": "mrkdwn", "text": fmt.Sprintf("*Event:* `%s`", ev.Type)})
	if ev.EnvName != "" {
		fields = append(fields, map[string]any{"type": "mrkdwn", "text": fmt.Sprintf("*Gateway:* %s", ev.EnvName)})
	}
	if tool, ok := ev.Data["tool"].(string); ok && tool != "" {
		fields = append(fields, map[string]any{"type": "mrkdwn", "text": fmt.Sprintf("*Tool:* `%s`", tool)})
	}
	if who, ok := ev.Data["requestedBy"].(string); ok && who != "" {
		fields = append(fields, map[string]any{"type": "mrkdwn", "text": fmt.Sprintf("*Actor:* %s", who)})
	}
	if len(fields) > 0 {
		blocks = append(blocks, map[string]any{"type": "context", "elements": fields})
	}
	return json.Marshal(map[string]any{
		"text":   fmt.Sprintf("[%s] %s — %s", ev.Type, ev.Title, ev.Summary),
		"blocks": blocks,
	})
}

func formatDiscord(ts time.Time, ev Event) ([]byte, error) {
	color := 0x2563EB // blue
	switch ev.Severity {
	case "warn":
		color = 0xD97706 // amber
	case "bad":
		color = 0xDC2626 // red
	}
	var fields []map[string]any
	fields = append(fields, map[string]any{"name": "Event", "value": "`" + ev.Type + "`", "inline": true})
	if ev.EnvName != "" {
		fields = append(fields, map[string]any{"name": "Gateway", "value": ev.EnvName, "inline": true})
	}
	if tool, ok := ev.Data["tool"].(string); ok && tool != "" {
		fields = append(fields, map[string]any{"name": "Tool", "value": "`" + tool + "`", "inline": true})
	}
	if args, ok := ev.Data["arguments"].(string); ok && args != "" {
		fields = append(fields, map[string]any{"name": "Arguments", "value": "```json\n" + redact.Truncate(args, 900) + "\n```", "inline": false})
	}
	embed := map[string]any{
		"title":       ev.Title,
		"description": ev.Summary,
		"color":       color,
		"fields":      fields,
		"timestamp":   ts.Format(time.RFC3339),
	}
	if ev.URL != "" {
		embed["url"] = ev.URL
	}
	return json.Marshal(map[string]any{
		"embeds": []map[string]any{embed},
	})
}
