package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"github.com/Exorails/exorails/backend/internal/browser"
	"github.com/Exorails/exorails/backend/internal/model"
)

func (a *API) envBrowserStatus(c fiber.Ctx) error {
	v, err := a.browser.EnvStatus(ctxOf(c), currentOrg(c), currentEnv(c), currentUser(c), currentRole(c))
	if err != nil {
		return err
	}
	return c.JSON(v)
}

func (a *API) updateEnvBrowser(c fiber.Ctx) error {
	var in browser.UpdateSettingsInput
	if err := c.Bind().Body(&in); err != nil {
		return fail(c, 400, "bad_body", "Invalid JSON body.")
	}
	saved, err := a.browser.UpdateEnvSettings(ctxOf(c), currentOrg(c), currentEnv(c), currentUser(c), in, ip(c))
	if err != nil {
		return err
	}
	return c.JSON(map[string]any{"settings": saved})
}

func (a *API) openEnvBrowser(c fiber.Ctx) error {
	res, err := a.browser.OpenViewer(ctxOf(c), currentOrg(c), currentEnv(c), currentUser(c), currentRole(c), ip(c))
	if err != nil {
		return err
	}
	return c.JSON(res)
}

func (a *API) hibernateEnvBrowser(c fiber.Ctx) error {
	res, err := a.browser.HibernateProfile(ctxOf(c), currentOrg(c), currentEnv(c), currentUser(c), currentRole(c), ip(c))
	if err != nil {
		return err
	}
	return c.JSON(res)
}

func (a *API) resetEnvBrowser(c fiber.Ctx) error {
	if err := a.browser.ResetProfile(ctxOf(c), currentOrg(c), currentEnv(c), currentUser(c), currentRole(c), ip(c)); err != nil {
		return err
	}
	return c.JSON(map[string]any{"ok": true})
}

func (a *API) browserAdminRoutes(r fiber.Router) {
	r.Get("/browsers", a.adminBrowsers)
	r.Post("/browsers/:id/hibernate", a.adminBrowserHibernate)
	r.Post("/browsers/:id/reset", a.requireSudo, a.adminBrowserReset)
	r.Post("/browsers/workers", a.requireSudo, a.adminBrowserWorkerCreate)
	r.Patch("/browsers/workers/:id", a.requireSudo, a.adminBrowserWorkerUpdate)
	r.Delete("/browsers/workers/:id", a.requireSudo, a.adminBrowserWorkerDelete)
}

func (a *API) adminBrowserWorkerCreate(c fiber.Ctx) error {
	var in browser.CreateWorkerInput
	if err := c.Bind().Body(&in); err != nil {
		return fail(c, 400, "bad_body", "Invalid JSON body.")
	}
	w, err := a.browser.AdminCreateWorker(ctxOf(c), in)
	if err != nil {
		return err
	}
	a.auditAdmin(c, "browser.worker_create", "browser_worker", w.ID, nil, map[string]any{
		"name": w.Name, "region": w.Region, "controlUrl": w.ControlURL, "viewerUrl": w.ViewerURL, "maxSessions": w.MaxSessions,
	})
	return c.Status(201).JSON(map[string]any{"worker": w})
}

func (a *API) adminBrowserWorkerUpdate(c fiber.Ctx) error {
	id := c.Params("id")
	var in browser.UpdateWorkerInput
	if err := c.Bind().Body(&in); err != nil {
		return fail(c, 400, "bad_body", "Invalid JSON body.")
	}
	w, err := a.browser.AdminUpdateWorker(ctxOf(c), id, in)
	if err != nil {
		return err
	}
	a.auditAdmin(c, "browser.worker_update", "browser_worker", id, nil, map[string]any{
		"name": w.Name, "enabled": w.Enabled, "draining": w.Draining, "maxSessions": w.MaxSessions,
	})
	return c.JSON(map[string]any{"worker": w})
}

func (a *API) adminBrowserWorkerDelete(c fiber.Ctx) error {
	id := c.Params("id")
	if err := a.browser.AdminDeleteWorker(ctxOf(c), id); err != nil {
		return err
	}
	a.auditAdmin(c, "browser.worker_delete", "browser_worker", id, nil, map[string]any{"deleted": true})
	return c.JSON(map[string]any{"ok": true})
}

func (a *API) adminBrowsers(c fiber.Ctx) error {
	out, err := a.browser.AdminOverview(ctxOf(c))
	if err != nil {
		return err
	}
	return c.JSON(out)
}

func (a *API) adminBrowserHibernate(c fiber.Ctx) error {
	id := c.Params("id")
	res, err := a.browser.AdminHibernate(ctxOf(c), id)
	if err != nil {
		return err
	}
	a.auditAdmin(c, "browser.hibernate", "browser_profile", id, nil, map[string]any{"archiveBytes": res.ArchiveBytes})
	return c.JSON(res)
}

func (a *API) adminBrowserReset(c fiber.Ctx) error {
	id := c.Params("id")
	if err := a.browser.AdminReset(ctxOf(c), id); err != nil {
		return err
	}
	a.auditAdmin(c, "browser.reset", "browser_profile", id, nil, map[string]any{"wiped": true})
	return c.JSON(map[string]any{"ok": true})
}

// Keep unused model import guarded if refactored.
var _ = model.RoleAdmin
