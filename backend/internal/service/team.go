package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/store"
)

// requireTeam checks that the org's plan allows shared environments.
func (s *Service) requireTeam(ctx context.Context, org *model.Org) error {
	l, err := s.Limits(ctx, org)
	if err != nil {
		return err
	}
	if !l.Features.SharedEnvs {
		return Fail(402, "team_plan", "Members are part of the Team plan. Upgrade to invite people.")
	}
	return nil
}

// canAddMember checks the plan's people allowance: Free and Pro cover one
// person; Team bills every person beyond the ones it includes.
func (s *Service) canAddMember(ctx context.Context, org *model.Org) error {
	l, err := s.Limits(ctx, org)
	if err != nil {
		return err
	}
	if l.MaxSeats < 0 {
		return nil
	}
	members, _ := s.Store.CountMembers(ctx, org.ID)
	pending, _ := s.Store.PendingInvites(ctx, org.ID)
	if int64(members+len(pending)) >= l.MaxSeats {
		who := fmt.Sprintf("%d people", l.MaxSeats)
		if l.MaxSeats == 1 {
			who = "one person"
		}
		return Fail(402, "limit_seats", fmt.Sprintf("The %s plan covers %s. Upgrade to Team to invite more.", l.PlanName, who))
	}
	return nil
}

// Invite emails an invitation to join the org.
func (s *Service) Invite(ctx context.Context, org *model.Org, inviter *model.User, email, role, ip string) (*model.Invite, error) {
	inv, _, err := s.InviteWithLink(ctx, org, inviter, email, role, ip)
	return inv, err
}

// InviteWithLink creates an invitation, emails it (when configured), and
// returns the direct invitation URL so self-hosted admins can copy-paste it
// even without SMTP configured.
func (s *Service) InviteWithLink(ctx context.Context, org *model.Org, inviter *model.User, email, role, ip string) (*model.Invite, string, error) {
	if err := s.canAddMember(ctx, org); err != nil {
		return nil, "", err
	}
	email, ok := ValidEmail(email)
	if !ok {
		return nil, "", FieldError("email", "Enter a valid email address.")
	}
	if role != model.RoleAdmin {
		role = model.RoleMember
	}
	if u, err := s.Store.UserByEmail(ctx, email); err == nil {
		if _, err := s.Store.Membership(ctx, org.ID, u.ID); err == nil {
			return nil, "", Fail(409, "already_member", email+" is already a member.")
		}
	}
	token := ids.NewOpaque()
	inv, err := s.Store.CreateInvite(ctx, org.ID, email, role, ids.Hash(token), inviter.ID, InviteTTL)
	if err != nil {
		return nil, "", err
	}
	link := s.Cfg.PublicAppURL + "/invite?token=" + token
	if err := s.Mailer.Send(ctx, mailer.Invite(email, org.Name, inviter.Name, link)); err != nil {
		return nil, "", err
	}
	s.Store.Audit(ctx, org.ID, &inviter.ID, "team.invite", "invite", inv.ID, map[string]any{"email": email, "role": role}, ip)
	return inv, link, nil
}

// AcceptInvite adds the signed-in user to the org and bills the seat.
func (s *Service) AcceptInvite(ctx context.Context, user *model.User, token string, ip string) (*model.Org, error) {
	inv, err := s.Store.InviteByHash(ctx, ids.Hash(token))
	if err != nil {
		return nil, Fail(400, "invalid_invite", "This invitation is invalid or has expired.")
	}
	if !strings.EqualFold(inv.Email, user.Email) {
		return nil, Fail(403, "invite_email", "This invitation was sent to "+inv.Email+". Sign in with that address.")
	}
	org, err := s.Store.OrgByID(ctx, inv.OrgID)
	if err != nil {
		return nil, Fail(400, "invalid_invite", "The organization no longer exists.")
	}
	if err := s.Store.AddMember(ctx, org.ID, user.ID, inv.Role); err != nil {
		return nil, err
	}
	_ = s.Store.AcceptInvite(ctx, inv.ID)
	s.Store.Audit(ctx, org.ID, &user.ID, "team.join", "user", user.ID, map[string]any{"role": inv.Role}, ip)
	s.InvalidateOrg(ctx, org.ID)
	s.syncSeats(ctx, org)
	return org, nil
}

// RemoveMember drops a member and every URL they hold.
func (s *Service) RemoveMember(ctx context.Context, org *model.Org, actor *model.User, userID, ip string) error {
	m, err := s.Store.Membership(ctx, org.ID, userID)
	if err != nil {
		return Fail(404, "not_member", "Not a member.")
	}
	if m.Role == model.RoleOwner {
		return Fail(403, "owner", "Owners cannot be removed. Transfer ownership first.")
	}
	hashes, err := s.Store.RevokeEnvKeysForUser(ctx, org.ID, userID)
	if err != nil {
		return err
	}
	for _, h := range hashes {
		s.InvalidateToken(ctx, h)
	}
	leaving, _ := s.Store.UserByID(ctx, userID) // nil when unreadable: every account then counts as theirs
	if err := s.Store.RemoveMember(ctx, org.ID, userID); err != nil {
		return err
	}
	// The accounts they connected for themselves leave with them, and so
	// does their place on the environments reserved to a list.
	_, _ = s.Store.DeletePersonalGrantsOfUser(ctx, org.ID, "", userID)
	if s.OnMemberRemoved != nil {
		s.OnMemberRemoved(ctx, org.ID, userID)
	}
	_ = s.Store.RemoveEnvMemberships(ctx, org.ID, userID)
	// The shared accounts of theirs they authorized stop until someone in
	// the company authorizes them again; the others pass to an owner.
	s.authorizerLeft(ctx, org.ID, userID, leaving)
	s.Store.Audit(ctx, org.ID, &actor.ID, "team.remove", "user", userID, map[string]any{"revokedKeys": len(hashes)}, ip)
	s.InvalidateOrg(ctx, org.ID)
	s.syncSeats(ctx, org)
	return nil
}

// SetRole changes a member's role; only owners promote to owner.
func (s *Service) SetRole(ctx context.Context, org *model.Org, actor *model.User, actorRole, userID, role, ip string) error {
	switch role {
	case model.RoleOwner, model.RoleAdmin, model.RoleMember:
	default:
		return FieldError("role", "Unknown role.")
	}
	target, err := s.Store.Membership(ctx, org.ID, userID)
	if err != nil {
		return Fail(404, "not_member", "Not a member.")
	}
	if (role == model.RoleOwner || target.Role == model.RoleOwner) && actorRole != model.RoleOwner {
		return Fail(403, "owner_only", "Only owners can change ownership.")
	}
	if target.Role == model.RoleOwner && role != model.RoleOwner {
		owners := 0
		members, _ := s.Store.Members(ctx, org.ID)
		for _, mm := range members {
			if mm.Role == model.RoleOwner {
				owners++
			}
		}
		if owners <= 1 {
			return Fail(409, "last_owner", "The organization needs at least one owner.")
		}
	}
	if err := s.Store.SetMemberRole(ctx, org.ID, userID, role); err != nil {
		return err
	}
	s.Store.Audit(ctx, org.ID, &actor.ID, "team.role", "user", userID, map[string]any{"role": role}, ip)
	return nil
}

// SSOPolicy is the enforced sign-in policy of a Team org.
type SSOPolicy struct {
	Provider  string `json:"provider,omitempty"` // "", "google", "microsoft", "github"
	Domain    string `json:"domain,omitempty"`   // google workspace domain
	GitHubOrg string `json:"githubOrg,omitempty"`
}

// SetSSOPolicy stores the policy (Team plan).
func (s *Service) SetSSOPolicy(ctx context.Context, org *model.Org, actor *model.User, p SSOPolicy, ip string) error {
	if err := s.requireTeam(ctx, org); err != nil {
		return err
	}
	switch p.Provider {
	case "", "google", "microsoft", "github", "oidc":
	default:
		return FieldError("provider", "Provider must be google, microsoft, github or oidc.")
	}
	if err := s.Store.SetOrgSSOPolicy(ctx, org.ID, p); err != nil {
		return err
	}
	s.Store.Audit(ctx, org.ID, &actor.ID, "team.sso", "org", org.ID, p, ip)
	return nil
}

// CreateTeamOrg creates a new organization the user owns (Team upgrade
// happens through billing).
func (s *Service) CreateTeamOrg(ctx context.Context, user *model.User, name string) (*model.Org, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, FieldError("name", "Name the organization.")
	}
	return s.Store.CreateOrg(ctx, name, "team", user.ID)
}

// syncSeats reconciles the billed seat count with the member count when a
// Stripe subscription exists.
func (s *Service) syncSeats(ctx context.Context, org *model.Org) {
	if s.Billing == nil {
		return
	}
	if err := s.Billing.SyncSeats(ctx, org); err != nil && !errors.Is(err, store.ErrNotFound) {
		s.Store.Audit(ctx, org.ID, nil, "billing.seats_error", "org", org.ID, map[string]any{"error": err.Error()}, "")
	}
}
