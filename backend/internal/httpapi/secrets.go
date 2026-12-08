package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"github.com/Exorails/exorails/backend/internal/model"
)

func secretViews(list []model.Secret, usedBy map[string][]string) []fiber.Map {
	out := make([]fiber.Map, 0, len(list))
	for _, s := range list {
		users := usedBy[s.ID]
		if users == nil {
			users = []string{}
		}
		out = append(out, fiber.Map{"id": s.ID, "name": s.Name, "createdAt": s.CreatedAt, "rotatedAt": s.RotatedAt, "lastUsedAt": s.LastUsedAt, "usedBy": users})
	}
	return out
}

func (a *API) listSecrets(c fiber.Ctx) error {
	env := currentEnv(c)
	list, err := a.st.SecretsByEnv(ctxOf(c), env.ID)
	if err != nil {
		return handle(c, err)
	}
	usedBy, _ := a.st.SecretUsers(ctxOf(c), env.ID)
	return ok(c, fiber.Map{"secrets": secretViews(list, usedBy)})
}

func (a *API) addSecret(c fiber.Ctx) error {
	var in struct{ Name, Value string }
	if err := parse(c, &in); err != nil {
		return err
	}
	sec, err := a.svc.AddSecret(ctxOf(c), currentEnv(c), in.Name, in.Value, currentUser(c).ID, ip(c))
	if err != nil {
		return handle(c, err)
	}
	return c.Status(201).JSON(fiber.Map{"secret": secretViews([]model.Secret{*sec}, nil)[0]})
}

func (a *API) rotateSecret(c fiber.Ctx) error {
	var in struct{ Value string }
	if err := parse(c, &in); err != nil {
		return err
	}
	if err := a.svc.RotateSecret(ctxOf(c), currentEnv(c), c.Params("secret"), in.Value, currentUser(c).ID, ip(c)); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) deleteSecret(c fiber.Ctx) error {
	if err := a.svc.DeleteSecret(ctxOf(c), currentEnv(c), c.Params("secret"), currentUser(c).ID, ip(c)); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"ok": true})
}
