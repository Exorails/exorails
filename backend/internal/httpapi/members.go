package httpapi

import (
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/store"
)

// ---- Access: who may use a gateway ----

// mayUse reports whether the caller may use the environment: admins
// always, everyone when it is open to the organization, the people on its
// access list otherwise (store.MayUseEnv, the rule the gateway reads too).
// A failed check refuses.
func (a *API) mayUse(c fiber.Ctx, env *model.Environment) bool {
	ok, err := a.st.MayUseEnv(ctxOf(c), env.OrgID, env.ID, currentUser(c).ID)
	return err == nil && ok
}

// requireUse refuses a caller who may not use the environment.
func (a *API) requireUse(c fiber.Ctx) error {
	if !a.mayUse(c, currentEnv(c)) {
		return noAccess(c)
	}
	return c.Next()
}

// noAccess is the refusal of someone who may not use a gateway.
func noAccess(c fiber.Ctx) error {
	return fail(c, 403, "no_access", "You do not have access to this gateway. Ask an admin to add you.")
}

// usableEnvs returns mayUse for many environments of the caller's
// organization, read in one query. A failed read refuses them all.
func (a *API) usableEnvs(c fiber.Ctx) func(env *model.Environment) bool {
	usable := map[string]bool{}
	if ids, err := a.st.EnvIDsUsableBy(ctxOf(c), currentOrg(c).ID, currentUser(c).ID); err == nil {
		for _, id := range ids {
			usable[id] = true
		}
	}
	return func(env *model.Environment) bool { return usable[env.ID] }
}

// ---- The access list of a gateway ----

// envMembers lists who may use the environment: the whole organization
// when it is open to all, its access list otherwise.
func (a *API) envMembers(c fiber.Ctx) error {
	env := currentEnv(c)
	ctx := ctxOf(c)
	var rows []store.EnvMemberRow
	var err error
	if env.OpenToAll {
		rows, err = a.st.OrgMembersOf(ctx, env.OrgID, env.ID)
	} else {
		rows, err = a.st.EnvMembers(ctx, env.ID)
	}
	if err != nil {
		return handle(c, err)
	}
	if rows == nil {
		rows = []store.EnvMemberRow{}
	}
	return ok(c, fiber.Map{"members": rows, "openToAll": env.OpenToAll})
}

// addEnvMember puts a person on a gateway's access list. Someone not yet
// in the organization is invited to it first.
func (a *API) addEnvMember(c fiber.Ctx) error {
	var in struct{ Email string }
	if err := parse(c, &in); err != nil {
		return err
	}
	env := currentEnv(c)
	ctx := ctxOf(c)
	email, valid := service.ValidEmail(in.Email)
	if !valid {
		return failField(c, "email", "Enter a valid email address.")
	}
	user, err := a.st.UserByEmail(ctx, email)
	if err == nil {
		if _, err := a.st.Membership(ctx, env.OrgID, user.ID); err == nil {
			if err := a.st.AddEnvMember(ctx, env.ID, user.ID, model.RoleMember); err != nil {
				return handle(c, err)
			}
			a.st.Audit(ctx, env.OrgID, ptr(currentUser(c).ID), "env.member_add", "environment", env.ID, map[string]any{"user": user.ID}, ip(c))
			return ok(c, fiber.Map{"added": true})
		}
	}
	inv, err := a.svc.Invite(ctx, currentOrg(c), currentUser(c), email, model.RoleMember, ip(c))
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"added": false, "invited": true, "invite": inv})
}

func (a *API) removeEnvMember(c fiber.Ctx) error {
	env := currentEnv(c)
	ctx := ctxOf(c)
	userID := c.Params("user")
	if _, err := uuid.Parse(userID); err != nil {
		return fail(c, 404, "not_found", "This person is not on the list.")
	}
	err := a.st.RemoveEnvMember(ctx, env.ID, userID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return handle(c, err)
	}
	removed := err == nil
	// Unless they still reach it (an admin, or a gateway open to the
	// organization), they lose it now: their URL and their agents' tokens
	// stop working, and what they connected with their own account for it
	// goes. It runs even when the row was already gone, so a retry after a
	// failed revocation finishes it.
	revoked, err := a.svc.RevokeLostAccess(ctx, env, userID)
	if err != nil {
		return handle(c, err)
	}
	if !removed && revoked == 0 {
		return fail(c, 404, "not_found", "This person is not on the list.")
	}
	a.st.Audit(ctx, env.OrgID, ptr(currentUser(c).ID), "env.member_remove", "environment", env.ID, map[string]any{"user": userID, "revokedKeys": revoked}, ip(c))
	return ok(c, fiber.Map{"ok": true})
}

// ---- Activity ----

// orgActivity is the organization's last seven days across its gateways,
// from the daily rollups of the call log: calls, failed calls, gateways
// that served a call, calls per day, and the number of members.
func (a *API) orgActivity(c fiber.Ctx) error {
	org := currentOrg(c)
	ctx := ctxOf(c)
	const days = 7
	since := time.Now().UTC().AddDate(0, 0, -(days - 1))
	week, err := a.st.OrgCallsSince(ctx, org.ID, since)
	if err != nil {
		return handle(c, err)
	}
	perDay, err := a.st.OrgCallsPerDay(ctx, org.ID, days)
	if err != nil {
		return handle(c, err)
	}
	if perDay == nil {
		perDay = []store.DayCount{}
	}
	members, _ := a.st.CountMembers(ctx, org.ID)
	return ok(c, fiber.Map{"week": week, "days": perDay, "members": members})
}
