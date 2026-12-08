package service

import (
	"context"
	"log/slog"
	"strings"

	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/store"
)

// Someone who leaves an organization (removed from it, or their account
// deleted) takes with them the accounts they connected for themselves,
// which are deleted. A shared account they authorized for its gateways
// depends on whose it is:
//   - Their own (its address is one of theirs: their account's, or one
//     they sign in with), or one nothing tells the owner of: it was one
//     person's consent and must not keep serving the gateways once they
//     are gone. The tool stops (its grant expires, its tokens are dropped)
//     and the organization's owners and admins are told which ones to
//     authorize again.
//   - Another account (a dedicated one, a shared mailbox): it is the
//     organization's, and its tools keep running. An owner of the
//     organization becomes the person who authorized it, the audit log
//     records the hand-over, and the owners are told.

// reasonAuthorizerLeft is what a stopped tool and its grant say.
const reasonAuthorizerLeft = "the person who authorized this account left the organization; authorize it again"

// leaver is someone who left a company, as far as it is still known.
type leaver struct {
	name string
	// addresses are theirs, lower-cased: their account's, and those of the
	// identities they sign in with. Empty when no longer known (an account
	// deleted before this rule is anonymized): every account then counts
	// as theirs.
	addresses map[string]bool
}

// owns reports whether the account at address may be the leaver's own:
// one of their addresses, or an account nothing tells the owner of.
func (l *leaver) owns(address string) bool {
	a := strings.ToLower(strings.TrimSpace(address))
	return a == "" || len(l.addresses) == 0 || l.addresses[a]
}

// leaverOf reads what is still known of a person who left: u when the
// caller has them (before their account is anonymized), else their row.
func (s *Service) leaverOf(ctx context.Context, userID string, u *model.User) *leaver {
	l := &leaver{addresses: map[string]bool{}}
	if u == nil {
		if got, err := s.Store.UserByID(ctx, userID); err == nil {
			u = got
		}
	}
	if u == nil || u.DeletedAt != nil {
		return l // anonymized: neither name nor address is left
	}
	l.name = firstNonEmpty(u.Name, u.Email)
	if a := strings.ToLower(strings.TrimSpace(u.Email)); a != "" {
		l.addresses[a] = true
	}
	if ids, err := s.Store.IdentitiesByUser(ctx, u.ID); err == nil {
		for _, id := range ids {
			if id.Email != nil && strings.TrimSpace(*id.Email) != "" {
				l.addresses[strings.ToLower(strings.TrimSpace(*id.Email))] = true
			}
		}
	}
	return l
}

// authorizerLeft handles the shared authorizations a person made for the
// gateways of an organization they just left, and ends the authorizations they
// started there and did not complete. u is the person as read before their
// account was anonymized (nil: read here).
func (s *Service) authorizerLeft(ctx context.Context, orgID, userID string, u *model.User) {
	if err := s.Store.ClearFlowsStartedBy(ctx, orgID, userID); err != nil {
		slog.Warn("leaver: clear flows", "org", orgID, "err", err)
	}
	grants, err := s.Store.SharedGrantsOfLeavers(ctx, orgID, userID)
	if err != nil {
		slog.Warn("leaver: shared grants", "org", orgID, "err", err)
		return
	}
	s.leaverGrants(ctx, grants, map[string]*leaver{userID: s.leaverOf(ctx, userID, u)})
}

// PauseGrantsOfLeavers handles every working shared authorization whose
// authorizer no longer belongs to the company of its environment, whoever
// removed them and whenever (people who left before this rule, a path
// that did not call authorizerLeft), and returns how many it stopped or
// handed to an owner. The worker runs it with the probes.
func (s *Service) PauseGrantsOfLeavers(ctx context.Context) (int, error) {
	grants, err := s.Store.SharedGrantsOfLeavers(ctx, "", "")
	if err != nil {
		return 0, err
	}
	return s.leaverGrants(ctx, grants, map[string]*leaver{}), nil
}

// leaverGrants stops the grants that read a leaver's own account and hands
// the others to an owner of the company, then emails each company once per
// person who left: its owners and admins for the sources that stopped, its
// owners for the ones handed over. known holds the leavers already read
// (their accounts may be anonymized since); the others are read here.
func (s *Service) leaverGrants(ctx context.Context, grants []store.LeaverGrant, known map[string]*leaver) int {
	type key struct{ org, actor string }
	stopped, handed := map[key][]string{}, map[key][]string{}
	heir := map[key]store.MemberRow{}
	var order []key
	seen := map[key]bool{}
	for _, g := range grants {
		l, ok := known[g.ActorID]
		if !ok {
			l = s.leaverOf(ctx, g.ActorID, nil)
			known[g.ActorID] = l
		}
		k := key{g.OrgID, g.ActorID}
		label := firstNonEmpty(g.Label, g.Alias) + " in " + g.EnvName
		if !l.owns(g.Account) {
			owner, found := heir[k]
			if !found {
				owner, found = s.heirOf(ctx, g.OrgID, g.ActorID)
				if found {
					heir[k] = owner
				}
			}
			if found {
				ok, err := s.Store.TransferLeaverGrant(ctx, g.GrantID, g.ActorID, owner.UserID)
				if err != nil {
					slog.Warn("leaver: hand over grant", "grant", g.GrantID, "err", err)
					continue
				}
				if !ok {
					continue
				}
				s.Store.Audit(ctx, g.OrgID, nil, "tool.authorizer_transferred", "tool_server", g.ToolServerID,
					map[string]any{"alias": g.Alias, "account": g.Account, "authorizer": g.ActorID, "to": owner.UserID}, "")
				if !seen[k] {
					seen[k] = true
					order = append(order, k)
				}
				handed[k] = append(handed[k], label)
				continue
			}
			// No owner to hand it to: it stops, as an account of theirs would.
		}
		ok, err := s.Store.ExpireLeaverGrant(ctx, g.GrantID, reasonAuthorizerLeft)
		if err != nil {
			slog.Warn("leaver: expire grant", "grant", g.GrantID, "err", err)
			continue
		}
		if !ok {
			continue
		}
		_ = s.Store.SetToolServerStatus(ctx, g.ToolServerID, model.ToolStatusNeedsAuth, reasonAuthorizerLeft)
		_ = s.Store.BumpEnvConfig(ctx, g.EnvID)
		s.InvalidateEnv(ctx, g.EnvID)
		s.Store.Audit(ctx, g.OrgID, nil, "tool.authorizer_left", "tool_server", g.ToolServerID,
			map[string]any{"alias": g.Alias, "account": g.Account, "authorizer": g.ActorID}, "")
		if !seen[k] {
			seen[k] = true
			order = append(order, k)
		}
		stopped[k] = append(stopped[k], label)
	}
	link := s.Cfg.PublicAppURL + "/gateways"
	for _, k := range order {
		name := known[k.actor].name
		if strings.TrimSpace(name) == "" {
			name = "Someone"
		}
		members, err := s.Store.Members(ctx, k.org)
		if err != nil {
			continue
		}
		send := func(msg mailer.Message) {
			if err := s.Mailer.Send(ctx, msg); err != nil {
				slog.Warn("leaver: email", "org", k.org, "err", err)
			}
		}
		for _, m := range members {
			if m.Role != model.RoleOwner && m.Role != model.RoleAdmin {
				continue
			}
			if len(stopped[k]) > 0 {
				send(mailer.AuthorizerLeft(m.Email, name, stopped[k], link))
			}
			if m.Role == model.RoleOwner && len(handed[k]) > 0 {
				h := heir[k]
				send(mailer.AuthorizerTransferred(m.Email, name, firstNonEmpty(h.Name, h.Email), handed[k], link))
			}
		}
	}
	n := 0
	for _, v := range stopped {
		n += len(v)
	}
	for _, v := range handed {
		n += len(v)
	}
	return n
}

// heirOf is the owner of a company who takes over the authorizations a
// person who left made with accounts not theirs: its first owner, never
// the person who left.
func (s *Service) heirOf(ctx context.Context, orgID, leaverID string) (store.MemberRow, bool) {
	members, err := s.Store.Members(ctx, orgID)
	if err != nil {
		slog.Warn("leaver: owners", "org", orgID, "err", err)
		return store.MemberRow{}, false
	}
	for _, m := range members {
		if m.Role == model.RoleOwner && m.UserID != leaverID {
			return m, true
		}
	}
	return store.MemberRow{}, false
}
