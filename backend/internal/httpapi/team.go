package httpapi

import (
	"github.com/gofiber/fiber/v3"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
)

func (a *API) team(c fiber.Ctx) error {
	org := currentOrg(c)
	ctx := ctxOf(c)
	members, err := a.st.Members(ctx, org.ID)
	if err != nil {
		return handle(c, err)
	}
	invites, _ := a.st.PendingInvites(ctx, org.ID)
	limits, _ := a.svc.Limits(ctx, org)
	counts, _ := a.st.EnvCountsByUser(ctx, org.ID)
	out := make([]fiber.Map, 0, len(members))
	for _, m := range members {
		mv := memberView(m.Membership, m.Email, m.Name)
		// The gateways they may use, open ones included.
		mv["environments"] = counts[m.UserID]
		out = append(out, mv)
	}
	var policy service.SSOPolicy
	_ = jsonUnmarshal(org.SSOPolicy, &policy)
	return ok(c, fiber.Map{"members": out, "invites": invites, "maxSeats": limits.MaxSeats, "ssoEnabled": limits.Features.SSO, "accessReview": limits.Features.AccessReview, "role": currentRole(c), "ssoPolicy": policy})
}

func (a *API) invite(c fiber.Ctx) error {
	var in struct{ Email, Role string }
	if err := parse(c, &in); err != nil {
		return err
	}
	inv, link, err := a.svc.InviteWithLink(ctxOf(c), currentOrg(c), currentUser(c), in.Email, in.Role, ip(c))
	if err != nil {
		return handle(c, err)
	}
	return c.Status(201).JSON(fiber.Map{"invite": inv, "inviteUrl": link})
}

func (a *API) cancelInvite(c fiber.Ctx) error {
	if err := a.st.DeleteInvite(ctxOf(c), currentOrg(c).ID, c.Params("id")); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) acceptInvite(c fiber.Ctx) error {
	var in struct{ Token string }
	if err := parse(c, &in); err != nil {
		return err
	}
	org, err := a.svc.AcceptInvite(ctxOf(c), currentUser(c), in.Token, ip(c))
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"org": org})
}

func (a *API) setRole(c fiber.Ctx) error {
	var in struct{ Role string }
	if err := parse(c, &in); err != nil {
		return err
	}
	org := currentOrg(c)
	if err := a.svc.SetRole(ctxOf(c), org, currentUser(c), currentRole(c), c.Params("user"), in.Role, ip(c)); err != nil {
		return handle(c, err)
	}
	// A member no longer reaches the environments reserved to a list they are
	// not on: the keys they held there as an admin stop working now. Run on
	// every change to member, so a retry after a failure finishes it.
	if in.Role == model.RoleMember {
		if _, err := a.svc.RevokeAfterDemotion(ctxOf(c), org.ID, c.Params("user")); err != nil {
			return handle(c, err)
		}
	}
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) removeMember(c fiber.Ctx) error {
	if err := a.svc.RemoveMember(ctxOf(c), currentOrg(c), currentUser(c), c.Params("user"), ip(c)); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) setSSOPolicy(c fiber.Ctx) error {
	var in service.SSOPolicy
	if err := parse(c, &in); err != nil {
		return err
	}
	if err := a.svc.SetSSOPolicy(ctxOf(c), currentOrg(c), currentUser(c), in, ip(c)); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) accessReview(c fiber.Ctx) error {
	rows, err := a.st.AccessReview(ctxOf(c), currentOrg(c).ID)
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"keys": rows})
}
