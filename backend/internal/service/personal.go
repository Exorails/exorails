package service

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/store"
)

// reasonEachPerson is the status reason of a personal server nobody can use
// yet: nobody has connected their account, or every connection lapsed.
const reasonEachPerson = "each person connects their own account"

// SetGrantMode switches whose account an OAuth server uses. Going personal
// stops using the shared authorization (it was one person's account) and
// forgets what the provider said about it; going shared forgets every
// person's authorization, and an admin authorizes the shared account.
func (s *Service) SetGrantMode(ctx context.Context, env *model.Environment, ts *model.ToolServer, mode, actor, ip string) (*model.ToolServer, error) {
	if ts.AuthMode != model.AuthOAuth {
		return nil, FieldError("grantMode", "Only a server authorized with OAuth has accounts to choose.")
	}
	if mode != model.GrantShared && mode != model.GrantPersonal {
		return nil, FieldError("grantMode", "Accounts must be shared or personal.")
	}
	if ts.GrantMode == mode {
		return ts, nil
	}
	if err := s.Store.SetGrantMode(ctx, env.ID, ts.ID, mode); err != nil {
		return nil, err
	}
	meta := map[string]any{"alias": ts.Alias, "mode": mode}
	if mode == model.GrantPersonal {
		if err := s.Store.ClearSharedGrant(ctx, ts.ID); err != nil {
			return nil, err
		}
		if ts.IsConnector() {
			opts := ts.ConnectorOptions()
			delete(opts, "account")
			delete(opts, "timeZone")
			delete(opts, "scoped")
			if b, err := json.Marshal(opts); err == nil {
				_ = s.Store.SetConnectorConfig(ctx, env.ID, ts.ID, b)
			}
		}
	} else {
		if err := s.Store.DeletePersonalGrants(ctx, ts.ID); err != nil {
			return nil, err
		}
		_ = s.Store.SetToolServerStatus(ctx, ts.ID, model.ToolStatusNeedsAuth, "authorize this server to connect it")
	}
	fresh, err := s.Store.ToolServerByID(ctx, env.ID, ts.ID)
	if err != nil {
		return nil, err
	}
	if mode == model.GrantPersonal {
		s.awaitPeople(ctx, fresh)
	}
	_ = s.Store.BumpEnvConfig(ctx, env.ID)
	s.InvalidateEnv(ctx, env.ID)
	s.Store.Audit(ctx, env.OrgID, &actor, "tool.grant_mode", "tool_server", ts.ID, meta, ip)
	return s.Store.ToolServerByID(ctx, env.ID, ts.ID)
}

// DisconnectPersonal forgets a person's own authorization of a server: the
// account grantID names, or every account they connected when it is "".
func (s *Service) DisconnectPersonal(ctx context.Context, env *model.Environment, ts *model.ToolServer, userID, grantID, ip string) error {
	if grantID != "" {
		if err := s.Store.DeletePersonalGrantByID(ctx, ts.ID, userID, grantID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return Fail(404, "not_found", "This account is not connected here.")
			}
			return err
		}
	} else if err := s.Store.DeletePersonalGrant(ctx, ts.ID, userID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	s.InvalidateEnv(ctx, env.ID)
	s.Store.Audit(ctx, env.OrgID, &userID, "tool.disconnect", "tool_server", ts.ID, map[string]any{"alias": ts.Alias}, ip)
	return nil
}

// ForgetPersonalGrants drops what a person authorized with their own
// account in an organization's environments when they leave it, or in one
// environment (envID set) when they lose access to it.
func (s *Service) ForgetPersonalGrants(ctx context.Context, orgID, envID, userID string) {
	envs, err := s.Store.DeletePersonalGrantsOfUser(ctx, orgID, envID, userID)
	if err != nil {
		return
	}
	for _, id := range envs {
		s.InvalidateEnv(ctx, id)
	}
}
