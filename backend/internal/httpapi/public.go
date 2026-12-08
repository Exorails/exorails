package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/store"
)

func jsonUnmarshal(b []byte, v any) error {
	if len(b) == 0 {
		return nil
	}
	return json.Unmarshal(b, v)
}

func (a *API) health(c fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(ctxOf(c), 3*time.Second)
	defer cancel()
	status := fiber.Map{"ok": true, "version": a.version}
	if err := a.st.Pool().Ping(ctx); err != nil {
		status["ok"], status["db"] = false, err.Error()
	}
	if a.rdb != nil {
		if err := a.rdb.Ping(ctx).Err(); err != nil {
			status["ok"], status["redis"] = false, err.Error()
		}
	}
	if status["ok"] != true {
		return c.Status(503).JSON(status)
	}
	return ok(c, status)
}

// publicConfig tells the frontend which optional integrations exist, and
// the currencies prices are shown and paid in: currency is the base one,
// currencies every one Checkout accepts (the same amounts in each).
func (a *API) publicConfig(c fiber.Ctx) error {
	oidcName := ""
	if a.oidc != nil {
		oidcName = a.oidc.DisplayName()
	}
	return ok(c, fiber.Map{
		"github": a.github != nil, "google": a.google != nil, "x": a.x != nil, "microsoft": a.microsoft != nil,
		"oidc": a.oidc != nil, "oidcName": oidcName, "selfHosted": a.cfg.SelfHosted,
		"agentsEnabled": false, "mailConfigured": a.cfg.MailTransport != "log", "stripe": false,
		"currency": "eur", "currencies": []string{"eur", "usd"},
		"mcpUrl": a.cfg.PublicMCPURL, "appUrl": a.cfg.PublicAppURL, "webUrl": a.cfg.PublicWebURL, "version": a.version,
		"egressIps": a.cfg.EgressIPs,
	})
}

func (a *API) clientMetadata(c fiber.Ctx) error {
	c.Set("Cache-Control", "public, max-age=3600")
	return ok(c, a.svc.ClientMetadataDocument())
}

func (a *API) plans(c fiber.Ctx) error {
	list, err := a.st.Plans(ctxOf(c))
	if err != nil {
		return handle(c, err)
	}
	out := make([]fiber.Map, 0, len(list))
	for _, p := range list {
		if !p.Public {
			continue
		}
		out = append(out, fiber.Map{
			"code": p.Code, "name": p.Name, "tagline": p.Tagline, "baseCentsMonthly": p.BaseCentsMonthly, "baseCentsYearly": p.BaseCentsYearly,
			"includedCalls": p.IncludedCalls, "blockSize": p.BlockSize, "blockCents": p.BlockCents, "includedSeats": p.IncludedSeats, "extraSeatCents": p.ExtraSeatCents, "maxSkillsPerEnv": p.MaxSkillsPerEnv,
			"maxEnvs": p.MaxEnvs, "maxToolsPerEnv": p.MaxToolsPerEnv, "callLogRetentionHours": p.CallLogRetentionHours, "auditRetentionDays": p.AuditRetentionDays,
			"browserAddonCents": p.BrowserAddonCents, "browserMinutesMonthly": p.BrowserMinutesMonthly, "browserMaxConcurrent": p.BrowserMaxConcurrent,
			"features": p.FeatureSet(), "sort": p.Sort,
		})
	}
	c.Set("Cache-Control", "public, max-age=60")
	return ok(c, fiber.Map{"plans": out, "currency": "eur", "currencies": []string{"eur", "usd"}})
}

func (a *API) contact(c fiber.Ctx) error {
	var in struct {
		Name, Email, Company, Volume, Message string
		Needs                                 map[string]any
		Website                               string // honeypot
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	if in.Website != "" {
		return ok(c, fiber.Map{"ok": true})
	}
	email, valid := service.ValidEmail(in.Email)
	if !valid {
		return failField(c, "email", "Enter a valid email address.")
	}
	if strings.TrimSpace(in.Name) == "" {
		return failField(c, "name", "Tell us your name.")
	}
	name, company, message := strings.TrimSpace(in.Name), strings.TrimSpace(in.Company), strings.TrimSpace(in.Message)
	// Cold outreach is filed, not mailed: it stays in the admin under Leads
	// with the reasons, and the sender is told nothing.
	spam, score, reasons := service.LeadIsSpam(name, email, company, message)
	status := "new"
	if spam {
		status = "spam"
	}
	lead, err := a.st.CreateLead(ctxOf(c), store.NewLead{
		Name: name, Email: email, Company: company, Volume: strings.TrimSpace(in.Volume), Needs: in.Needs, Message: message,
		Status: status, SpamScore: score, SpamReasons: strings.Join(reasons, "; "),
	})
	if err != nil {
		return handle(c, err)
	}
	if !spam {
		for _, staff := range a.cfg.StaffEmails {
			_ = a.svc.Mailer.Send(ctxOf(c), mailer.LeadReceived(staff, lead.Name, lead.Email, lead.Company, lead.Volume, lead.Message))
		}
	}
	return c.Status(201).JSON(fiber.Map{"ok": true})
}

func (a *API) changelogPublic(c fiber.Ctx) error {
	entries, err := a.st.Changelog(ctxOf(c), true)
	if err != nil {
		return handle(c, err)
	}
	c.Set("Cache-Control", "public, max-age=120")
	return ok(c, fiber.Map{"entries": entries})
}

func (a *API) statusPublic(c fiber.Ctx) error {
	open, err := a.st.Incidents(ctxOf(c), true)
	if err != nil {
		return handle(c, err)
	}
	recent, _ := a.st.Incidents(ctxOf(c), false)
	if len(recent) > 20 {
		recent = recent[:20]
	}
	state := "operational"
	if len(open) > 0 {
		state = "degraded"
	}
	c.Set("Cache-Control", "public, max-age=30")
	return ok(c, fiber.Map{"state": state, "open": open, "recent": recent, "components": []string{"gateway", "api", "dashboard", "billing"}})
}

func (a *API) announcementsPublic(c fiber.Ctx) error {
	list, err := a.st.ActiveAnnouncements(ctxOf(c))
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"announcements": list})
}
