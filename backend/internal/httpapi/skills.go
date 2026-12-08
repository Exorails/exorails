package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/Exorails/exorails/backend/internal/gateway"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/skills"
)

// connectorOfSkill maps one of our skills to the connector it teaches when
// the slug is not the connector type itself.
var connectorOfSkill = map[string]string{"http-openapi": "http"}

// decorate gives every skill its face: the publisher's avatar for a GitHub
// skill, the connector's logo for ours, a monogram otherwise.
func (a *API) decorate(ctx context.Context, list []model.Skill) {
	var connectors map[string]string
	for i := range list {
		sk := &list[i]
		sk.Mono = monogram(sk.Name)
		switch {
		case sk.Source == model.SkillSourceGitHub && sk.HasLogo:
			sk.LogoURL = "/v1/skills/" + sk.ID + "/logo"
		case sk.Source == model.SkillSourceExorails:
			if connectors == nil {
				connectors, _ = a.st.ConnectorLogoIDs(ctx)
			}
			typ := sk.Slug
			if t, ok := connectorOfSkill[sk.Slug]; ok {
				typ = t
			}
			if id, ok := connectors[typ]; ok {
				sk.LogoURL = "/v1/catalog/" + id + "/logo"
			}
		}
	}
}

func (a *API) decorateEnv(ctx context.Context, list []model.EnvSkill) {
	flat := make([]model.Skill, len(list))
	for i := range list {
		flat[i] = list[i].Skill
	}
	a.decorate(ctx, flat)
	for i := range list {
		list[i].Skill = flat[i]
	}
}

// monogram is the two-letter stand-in when there is no logo.
func monogram(name string) string {
	words := strings.Fields(strings.NewReplacer("-", " ", "_", " ", "/", " ").Replace(name))
	switch len(words) {
	case 0:
		return "SK"
	case 1:
		w := words[0]
		if len(w) >= 2 {
			return strings.ToUpper(w[:2])
		}
		return strings.ToUpper(w)
	default:
		return strings.ToUpper(words[0][:1] + words[1][:1])
	}
}

// skillLogo serves a stored avatar. Public and cacheable, like a catalogue
// logo: the marketing site shows skills too.
func (a *API) skillLogo(c fiber.Ctx) error {
	data, ctype, updated, err := a.st.SkillLogo(ctxOf(c), c.Params("id"))
	if err != nil {
		return c.SendStatus(404)
	}
	etag := `"` + ids.Hash(c.Params("id") + updated.UTC().Format(time.RFC3339Nano))[:16] + `"`
	c.Set("Cache-Control", "public, max-age=86400, stale-while-revalidate=604800")
	c.Set("ETag", etag)
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	if c.Get("If-None-Match") == etag {
		return c.SendStatus(304)
	}
	if ctype == "" {
		ctype = "image/png"
	}
	c.Set("Content-Type", ctype)
	return c.Send(data)
}

// ---- Skills: public catalogue ----

// skillsCatalog lists the catalogue without bodies: a body is read when a
// skill is opened, not while scrolling a list of sixty.
func (a *API) skillsCatalog(c fiber.Ctx) error {
	limit, offset := atoi(c.Query("limit"), 60), atoi(c.Query("offset"), 0)
	list, err := a.st.SkillsCatalog(ctxOf(c), c.Query("q"), c.Query("source"), limit, offset)
	if err != nil {
		return handle(c, err)
	}
	for i := range list {
		list[i].Body = ""
	}
	a.decorate(ctxOf(c), list)
	total, _ := a.st.CountSkillsCatalog(ctxOf(c), c.Query("q"), c.Query("source"))
	out := fiber.Map{"skills": list, "query": strings.TrimSpace(c.Query("q")), "total": total, "offset": offset, "limit": limit}
	if stats, err := a.st.SkillStats(ctxOf(c)); err == nil {
		out["stats"] = stats
	}
	return ok(c, out)
}

// skillPublic returns one catalogue skill with its body.
func (a *API) skillPublic(c fiber.Ctx) error {
	sk, err := a.st.SkillByID(ctxOf(c), c.Params("id"))
	if err != nil || sk.OrgID != nil || !sk.Active {
		return fail(c, 404, "not_found", "Unknown skill.")
	}
	one := []model.Skill{*sk}
	a.decorate(ctxOf(c), one)
	return ok(c, fiber.Map{"skill": one[0]})
}

// ---- Skills: the organization's own ----

func (a *API) orgSkills(c fiber.Ctx) error {
	list, err := a.st.SkillsOfOrg(ctxOf(c), currentOrg(c).ID)
	if err != nil {
		return handle(c, err)
	}
	a.decorate(ctxOf(c), list)
	return ok(c, fiber.Map{"skills": list})
}

// ---- Skills: attached to an environment ----

func (a *API) envSkillsView(c fiber.Ctx, env *model.Environment) (fiber.Map, error) {
	ctx := ctxOf(c)
	list, err := a.st.SkillsByEnv(ctx, env.ID)
	if err != nil {
		return nil, err
	}
	limits, err := a.svc.Limits(ctx, currentOrg(c))
	if err != nil {
		return nil, err
	}
	a.decorateEnv(ctx, list)
	// The guides that come with the environment's connectors, as the agent
	// will see them; they take no slot and are not in the catalogue.
	servers, _ := a.st.ToolServersByEnv(ctx, env.ID)
	ec := &gateway.EnvContext{Env: *env}
	for _, ts := range servers {
		ec.Servers = append(ec.Servers, gateway.ServerCtx{Server: ts})
	}
	guides := gateway.Guides(ec)
	for i := range guides {
		guides[i].Body = ""
	}
	a.decorate(ctx, guides)
	return fiber.Map{"skills": list, "used": len(list), "limit": limits.MaxSkillsPerEnv, "planName": limits.PlanName,
		"guides": guides, "connectorGuides": env.ConnectorGuides}, nil
}

func (a *API) envSkills(c fiber.Ctx) error {
	v, err := a.envSkillsView(c, currentEnv(c))
	if err != nil {
		return handle(c, err)
	}
	return ok(c, v)
}

// addEnvSkill attaches a catalogue skill (skillId) or creates one of the
// organization's own (name, description, body).
func (a *API) addEnvSkill(c fiber.Ctx) error {
	var in struct {
		SkillID     string `json:"skillId"`
		Slug        string `json:"slug"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Body        string `json:"body"`
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	var (
		sk  *model.EnvSkill
		err error
	)
	if in.SkillID != "" {
		sk, err = a.svc.AttachSkill(ctxOf(c), currentOrg(c), currentEnv(c), currentUser(c), in.SkillID, ip(c))
	} else {
		sk, err = a.svc.CreateCustomSkill(ctxOf(c), currentOrg(c), currentEnv(c), currentUser(c), service.SkillInput{Slug: in.Slug, Name: in.Name, Description: in.Description, Body: in.Body}, ip(c))
	}
	if err != nil {
		return handle(c, err)
	}
	return c.Status(201).JSON(fiber.Map{"skill": sk})
}

// updateEnvSkill toggles a skill in this environment, or edits the text of
// one the organization wrote.
func (a *API) updateEnvSkill(c fiber.Ctx) error {
	var in struct {
		Enabled     *bool   `json:"enabled"`
		Name        *string `json:"name"`
		Description *string `json:"description"`
		Body        *string `json:"body"`
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	ctx := ctxOf(c)
	id := c.Params("skill")
	if in.Name != nil || in.Description != nil || in.Body != nil {
		cur, err := a.st.SkillByID(ctx, id)
		if err != nil {
			return fail(c, 404, "not_found", "Unknown skill.")
		}
		next := service.SkillInput{Name: cur.Name, Description: cur.Description, Body: cur.Body}
		if in.Name != nil {
			next.Name = *in.Name
		}
		if in.Description != nil {
			next.Description = *in.Description
		}
		if in.Body != nil {
			next.Body = *in.Body
		}
		if _, err := a.svc.UpdateCustomSkill(ctx, currentOrg(c), currentUser(c), id, next, ip(c)); err != nil {
			return handle(c, err)
		}
	}
	if in.Enabled != nil {
		if _, err := a.svc.SetSkillEnabled(ctx, currentOrg(c), currentEnv(c), currentUser(c), id, *in.Enabled, ip(c)); err != nil {
			return handle(c, err)
		}
	}
	v, err := a.envSkillsView(c, currentEnv(c))
	if err != nil {
		return handle(c, err)
	}
	return ok(c, v)
}

func (a *API) removeEnvSkill(c fiber.Ctx) error {
	if err := a.svc.DetachSkill(ctxOf(c), currentOrg(c), currentEnv(c), currentUser(c), c.Params("skill"), ip(c)); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"removed": true})
}

// envSkillsBundle hands the environment's enabled skills back as the
// directory layout the skills CLI installs from: one folder per skill with
// its SKILL.md. Downloaded from the browser, with the session, so no
// unauthenticated address ever describes an environment.
func (a *API) envSkillsBundle(c fiber.Ctx) error {
	env := currentEnv(c)
	list, err := a.st.SkillsByEnv(ctxOf(c), env.ID)
	if err != nil {
		return handle(c, err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	n := 0
	for _, sk := range list {
		if !sk.Enabled || !sk.Active {
			continue
		}
		f, err := zw.Create("skills/" + sk.Slug + "/SKILL.md")
		if err != nil {
			return handle(c, err)
		}
		if _, err := f.Write([]byte(skillMarkdown(&sk.Skill))); err != nil {
			return handle(c, err)
		}
		n++
	}
	readme, _ := zw.Create("README.md")
	_, _ = readme.Write([]byte("# Skills of the " + env.Name + " environment\n\nInstall on this machine with:\n\n    npx skills add ./exorails-" + env.Slug + "-skills\n\nExported from Exorails. The same skills are served to the agent through the environment's URL without any installation.\n"))
	if err := zw.Close(); err != nil {
		return handle(c, err)
	}
	if n == 0 {
		return fail(c, 404, "empty", "This environment has no enabled skill to export.")
	}
	c.Set("Content-Type", "application/zip")
	c.Set("Content-Disposition", `attachment; filename="exorails-`+env.Slug+`-skills.zip"`)
	c.Set("Cache-Control", "no-store")
	return c.Send(buf.Bytes())
}

// skillMarkdown renders a skill back into the SKILL.md format.
func skillMarkdown(sk *model.Skill) string {
	return "---\nname: " + yamlString(sk.Name) + "\ndescription: " + yamlString(sk.Description) + "\n---\n\n" + sk.Body + "\n"
}

func yamlString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", " ").Replace(s) + `"`
}

// ---- Skills: admin ----

func (a *API) adminSkills(c fiber.Ctx) error {
	ctx := ctxOf(c)
	list, err := a.st.SkillsAdminList(ctx, c.Query("q"), c.Query("source"), atoi(c.Query("limit"), 200))
	if err != nil {
		return handle(c, err)
	}
	for i := range list {
		list[i].Body = ""
	}
	a.decorate(ctx, list)
	adoption, _ := a.st.SkillAdoption(ctx)
	stats, _ := a.st.SkillStats(ctx)
	return ok(c, fiber.Map{"skills": list, "adoption": adoption, "stats": stats})
}

// adminSkill returns one skill in full, with the pending upstream text so
// the admin can read the diff.
func (a *API) adminSkill(c fiber.Ctx) error {
	sk, err := a.st.SkillByID(ctxOf(c), c.Params("id"))
	if err != nil {
		return fail(c, 404, "not_found", "Unknown skill.")
	}
	return ok(c, fiber.Map{"skill": sk, "upstreamBody": sk.UpstreamBody})
}

// adminSkillUpsert creates a catalogue skill of ours, or edits any
// catalogue skill: text, verified, active, sort.
func (a *API) adminSkillUpsert(c fiber.Ctx) error {
	var in struct {
		Slug        string  `json:"slug"`
		Name        *string `json:"name"`
		Description *string `json:"description"`
		Body        *string `json:"body"`
		Verified    *bool   `json:"verified"`
		Active      *bool   `json:"active"`
		Sort        *int    `json:"sort"`
	}
	if err := parse(c, &in); err != nil {
		return err
	}
	ctx := ctxOf(c)
	id := c.Params("id")
	var sk *model.Skill
	if id == "" {
		next := service.SkillInput{Slug: in.Slug}
		if in.Name != nil {
			next.Name = *in.Name
		}
		if in.Description != nil {
			next.Description = *in.Description
		}
		if in.Body != nil {
			next.Body = *in.Body
		}
		if err := service.ValidateSkillInput(&next); err != nil {
			return handle(c, err)
		}
		sk = &model.Skill{Source: model.SkillSourceExorails, Slug: next.Slug, Name: next.Name, Description: next.Description, Body: next.Body, Verified: true, Active: true, Sort: 50}
		if in.Sort != nil {
			sk.Sort = *in.Sort
		}
		if err := a.st.CreateSkill(ctx, sk); err != nil {
			return handle(c, err)
		}
		a.auditAdmin(c, "skill.create", "skill", sk.ID, nil, fiber.Map{"slug": sk.Slug})
		return c.Status(201).JSON(fiber.Map{"skill": sk})
	}
	cur, err := a.st.SkillByID(ctx, id)
	if err != nil || cur.OrgID != nil {
		return fail(c, 404, "not_found", "Unknown skill.")
	}
	before := fiber.Map{"verified": cur.Verified, "active": cur.Active, "sort": cur.Sort}
	if in.Name != nil {
		cur.Name = *in.Name
	}
	if in.Description != nil {
		cur.Description = *in.Description
	}
	if in.Body != nil {
		cur.Body = *in.Body
	}
	if in.Verified != nil {
		cur.Verified = *in.Verified
	}
	if in.Active != nil {
		cur.Active = *in.Active
	}
	if in.Sort != nil {
		cur.Sort = *in.Sort
	}
	check := service.SkillInput{Slug: cur.Slug, Name: cur.Name, Description: cur.Description, Body: cur.Body}
	if err := service.ValidateSkillInput(&check); err != nil {
		return handle(c, err)
	}
	cur.Name, cur.Description, cur.Body = check.Name, check.Description, check.Body
	if err := a.st.UpdateSkill(ctx, cur); err != nil {
		return handle(c, err)
	}
	a.svc.InvalidateSkillEnvs(ctx, cur.ID)
	a.auditAdmin(c, "skill.update", "skill", cur.ID, before, fiber.Map{"verified": cur.Verified, "active": cur.Active, "sort": cur.Sort})
	return ok(c, fiber.Map{"skill": cur})
}

// adminSkillApply makes the pending upstream version the served one.
func (a *API) adminSkillApply(c fiber.Ctx) error {
	ctx := ctxOf(c)
	if err := a.st.ApplySkillUpstream(ctx, c.Params("id")); err != nil {
		return fail(c, 409, "nothing_to_apply", "This skill has no pending update.")
	}
	a.svc.InvalidateSkillEnvs(ctx, c.Params("id"))
	a.auditAdmin(c, "skill.apply_upstream", "skill", c.Params("id"), nil, nil)
	sk, _ := a.st.SkillByID(ctx, c.Params("id"))
	return ok(c, fiber.Map{"skill": sk})
}

// adminSkillRefresh reads the origin now rather than at the next job.
func (a *API) adminSkillRefresh(c fiber.Ctx) error {
	ctx := ctxOf(c)
	sk, err := a.st.SkillByID(ctx, c.Params("id"))
	if err != nil || sk.Source != model.SkillSourceGitHub || sk.RepositoryURL == nil || sk.Path == nil {
		return fail(c, 404, "not_found", "Not a GitHub skill.")
	}
	owner, repo, okRepo := skills.RepoParts(*sk.RepositoryURL)
	if !okRepo {
		return fail(c, 400, "bad_origin", "The repository URL is not a GitHub one.")
	}
	doc, sha, err := skills.Fetch(ctx, a.svc.Guard, a.cfg.GitHubAPIToken, skills.Found{Owner: owner, Repo: repo, Path: *sk.Path})
	if err != nil {
		return fail(c, 502, "origin_unreachable", "GitHub did not answer: "+err.Error())
	}
	if sk.CommitSHA != nil && *sk.CommitSHA == sha {
		_ = a.st.SetSkillUpstream(ctx, sk.ID, "", "")
	} else {
		_ = a.st.SetSkillUpstream(ctx, sk.ID, sha, doc.Body)
	}
	fresh, _ := a.st.SkillByID(ctx, sk.ID)
	return ok(c, fiber.Map{"skill": fresh, "changed": fresh != nil && fresh.HasUpdate()})
}

func (a *API) adminSkillDelete(c fiber.Ctx) error {
	ctx := ctxOf(c)
	a.svc.InvalidateSkillEnvs(ctx, c.Params("id"))
	if err := a.st.DeleteSkill(ctx, c.Params("id")); err != nil {
		return handle(c, err)
	}
	a.auditAdmin(c, "skill.delete", "skill", c.Params("id"), nil, nil)
	return ok(c, fiber.Map{"deleted": true})
}
