package httpapi

import (
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/Exorails/exorails/backend/internal/gateway"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/webhooks"
)

// ---- Human-in-the-Loop Approvals ----

func (a *API) listApprovals(c fiber.Ctx) error {
	org := currentOrg(c)
	user := currentUser(c)
	ctx := ctxOf(c)

	status := strings.TrimSpace(c.Query("status"))
	if status == "all" {
		status = ""
	}
	limit := atoi(c.Query("limit"), 50)
	// Members only see approval requests triggered by their own tokens; admins
	// and owners see the entire organization queue.
	scopeUser := ""
	if !service.RoleAtLeast(currentRole(c), model.RoleAdmin) {
		scopeUser = user.ID
	}
	list, err := a.st.ToolApprovalsByOrg(ctx, org.ID, status, scopeUser, limit)
	if err != nil {
		return handle(c, err)
	}
	pendingCount := 0
	if scopeUser == "" {
		pendingCount, _ = a.st.PendingApprovalsCount(ctx, org.ID)
	} else {
		for _, item := range list {
			if item.Status == model.ApprovalPending {
				pendingCount++
			}
		}
	}
	return ok(c, fiber.Map{"approvals": list, "pendingCount": pendingCount, "role": currentRole(c)})
}

func (a *API) decideApproval(decision string) fiber.Handler {
	return func(c fiber.Ctx) error {
		var in struct {
			Note string `json:"note"`
		}
		if err := parse(c, &in); err != nil {
			return err
		}
		note := strings.TrimSpace(in.Note)
		if len(note) > 300 {
			note = note[:300]
		}
		org := currentOrg(c)
		actor := currentUser(c)
		ctx := ctxOf(c)

		appr, err := a.st.DecideToolApproval(ctx, org.ID, c.Params("id"), decision, actor.ID, note)
		if err != nil {
			if err == store.ErrNotFound {
				return fail(c, 409, "already_decided", "This approval request is no longer pending (it may have expired or already been decided).")
			}
			return handle(c, err)
		}
		// Wake up any gateway replica currently waiting on this approval.
		if a.rdb != nil {
			_ = a.rdb.Publish(ctx, gateway.ApprovalDecisionChannel(appr.ID), decision).Err()
		}
		a.st.Audit(ctx, org.ID, &actor.ID, "approval."+decision, "tool_approval", appr.ID, map[string]any{
			"envId": appr.EnvID, "tool": appr.ExposedName, "note": note,
		}, ip(c))
		return ok(c, fiber.Map{"approval": appr})
	}
}

// ---- Audit & Alert Webhooks ----

func webhookView(h model.OrgWebhook) fiber.Map {
	events := h.Events
	if events == nil {
		events = []string{}
	}
	return fiber.Map{
		"id":         h.ID,
		"orgId":      h.OrgID,
		"name":       h.Name,
		"kind":       h.Kind,
		"url":        h.URL,
		"hasSecret":  len(h.SecretEnc) > 0,
		"events":     events,
		"enabled":    h.Enabled,
		"lastStatus": h.LastStatus,
		"lastError":  h.LastError,
		"lastSentAt": h.LastSentAt,
		"createdAt":  h.CreatedAt,
		"updatedAt":  h.UpdatedAt,
	}
}

func normalizeWebhookEvents(in []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		ev := strings.TrimSpace(raw)
		if ev == "" || seen[ev] {
			continue
		}
		if ev != "*" && !webhooks.ValidEvent(ev) {
			return nil, service.FieldError("events", "Unknown webhook event: "+ev)
		}
		seen[ev] = true
		out = append(out, ev)
	}
	if len(out) == 0 {
		return nil, service.FieldError("events", "Select at least one event.")
	}
	return out, nil
}

func (a *API) listWebhooks(c fiber.Ctx) error {
	list, err := a.st.WebhooksByOrg(ctxOf(c), currentOrg(c).ID)
	if err != nil {
		return handle(c, err)
	}
	out := make([]fiber.Map, 0, len(list))
	for _, h := range list {
		out = append(out, webhookView(h))
	}
	return ok(c, fiber.Map{"webhooks": out, "availableEvents": webhooks.AllEvents})
}

func (a *API) createWebhook(c fiber.Ctx) error {
	var in struct {
		Name    string   `json:"name"`
		Kind    string   `json:"kind"`
		URL     string   `json:"url"`
		Secret  string   `json:"secret"`
		Events  []string `json:"events"`
		Enabled *bool    `json:"enabled"`
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return failField(c, "name", "Give the webhook a name.")
	}
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	if kind == "" {
		kind = "generic"
	}
	if !webhooks.ValidKind(kind) {
		return failField(c, "kind", "Webhook kind must be generic, slack, or discord.")
	}
	cleanURL, err := a.svc.Webhooks.ValidateURL(in.URL)
	if err != nil {
		return failField(c, "url", err.Error())
	}
	events, err := normalizeWebhookEvents(in.Events)
	if err != nil {
		return handle(c, err)
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	id := ids.NewString()
	var secretEnc []byte
	if sec := strings.TrimSpace(in.Secret); sec != "" {
		secretEnc, err = a.svc.Vault.SealSystem("webhook:"+id, []byte(sec))
		if err != nil {
			return handle(c, err)
		}
	}
	org := currentOrg(c)
	actor := currentUser(c)
	h, err := a.st.CreateWebhook(ctxOf(c), store.NewWebhook{
		ID: id, OrgID: org.ID, Name: name, Kind: kind, URL: cleanURL,
		SecretEnc: secretEnc, Events: events, Enabled: enabled,
	})
	if err != nil {
		return handle(c, err)
	}
	a.st.Audit(ctxOf(c), org.ID, &actor.ID, "webhook.create", "org_webhook", h.ID, map[string]any{"name": h.Name, "kind": h.Kind, "events": h.Events}, ip(c))
	return c.Status(201).JSON(fiber.Map{"webhook": webhookView(*h)})
}

func (a *API) updateWebhook(c fiber.Ctx) error {
	org := currentOrg(c)
	actor := currentUser(c)
	id := c.Params("id")
	var in struct {
		Name        *string   `json:"name"`
		Kind        *string   `json:"kind"`
		URL         *string   `json:"url"`
		Secret      *string   `json:"secret"`
		ClearSecret bool      `json:"clearSecret"`
		Events      *[]string `json:"events"`
		Enabled     *bool     `json:"enabled"`
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	patch := store.WebhookPatch{Enabled: in.Enabled, ClearSecret: in.ClearSecret}
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if n == "" {
			return failField(c, "name", "Give the webhook a name.")
		}
		patch.Name = &n
	}
	if in.Kind != nil {
		k := strings.ToLower(strings.TrimSpace(*in.Kind))
		if !webhooks.ValidKind(k) {
			return failField(c, "kind", "Webhook kind must be generic, slack, or discord.")
		}
		patch.Kind = &k
	}
	if in.URL != nil {
		u, err := a.svc.Webhooks.ValidateURL(*in.URL)
		if err != nil {
			return failField(c, "url", err.Error())
		}
		patch.URL = &u
	}
	if in.Events != nil {
		evs, err := normalizeWebhookEvents(*in.Events)
		if err != nil {
			return handle(c, err)
		}
		patch.Events = &evs
	}
	if in.Secret != nil && strings.TrimSpace(*in.Secret) != "" {
		enc, err := a.svc.Vault.SealSystem("webhook:"+id, []byte(strings.TrimSpace(*in.Secret)))
		if err != nil {
			return handle(c, err)
		}
		patch.SecretEnc = enc
		patch.SetSecret = true
	}
	h, err := a.st.UpdateWebhook(ctxOf(c), org.ID, id, patch)
	if err != nil {
		return handle(c, err)
	}
	a.st.Audit(ctxOf(c), org.ID, &actor.ID, "webhook.update", "org_webhook", h.ID, map[string]any{"name": h.Name, "enabled": h.Enabled}, ip(c))
	return ok(c, fiber.Map{"webhook": webhookView(*h)})
}

func (a *API) deleteWebhook(c fiber.Ctx) error {
	org := currentOrg(c)
	actor := currentUser(c)
	id := c.Params("id")
	if err := a.st.DeleteWebhook(ctxOf(c), org.ID, id); err != nil {
		return handle(c, err)
	}
	a.st.Audit(ctxOf(c), org.ID, &actor.ID, "webhook.delete", "org_webhook", id, nil, ip(c))
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) testWebhook(c fiber.Ctx) error {
	h, err := a.st.WebhookByID(ctxOf(c), currentOrg(c).ID, c.Params("id"))
	if err != nil {
		return handle(c, err)
	}
	res := a.svc.Webhooks.SendTest(ctxOf(c), h)
	return ok(c, fiber.Map{"result": res})
}
