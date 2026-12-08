package service

import (
	"context"
	"fmt"

	"github.com/Exorails/exorails/backend/internal/model"
)

// Who may use an environment is decided in one place, store.MayUseEnv. What
// follows here is what happens when someone loses that right: every key
// they hold on the environment is revoked and dropped from the gateway
// caches, and what they connected with their own account for it is
// forgotten. The gateway refuses them anyway within seconds
// (gateway/membership.go); revoking makes it immediate and permanent.
//
// Each function is idempotent: run again after a failure, it finishes the
// job without undoing anything.

// RevokeLostAccess follows a person's removal from an environment's list:
// when they may no longer use it (they are not an admin, and it is not open
// to the company), their keys on it are revoked and what they connected
// for it is forgotten. It returns how many keys were revoked.
func (s *Service) RevokeLostAccess(ctx context.Context, env *model.Environment, userID string) (int, error) {
	ok, err := s.Store.MayUseEnv(ctx, env.OrgID, env.ID, userID)
	if err != nil {
		return 0, err
	}
	if ok {
		return 0, nil
	}
	hashes, err := s.Store.RevokeEnvKeysForUserInEnv(ctx, env.ID, userID)
	s.invalidateTokens(ctx, hashes)
	if err != nil {
		return len(hashes), fmt.Errorf("revoke keys: %w", err)
	}
	s.ForgetPersonalGrants(ctx, env.OrgID, env.ID, userID)
	return len(hashes), nil
}

// CloseAccess follows an environment reserved to its list: everyone who may
// no longer use it (neither listed nor an admin) loses their keys on it and
// what they connected for it. It returns how many keys were revoked.
func (s *Service) CloseAccess(ctx context.Context, env *model.Environment) (int, error) {
	hashes, err := s.Store.RevokeEnvKeysOfNonUsers(ctx, env.ID, env.OrgID)
	s.invalidateTokens(ctx, hashes)
	if err != nil {
		return len(hashes), fmt.Errorf("revoke keys: %w", err)
	}
	if err := s.Store.DeletePersonalGrantsOutsideAccess(ctx, env.ID, env.OrgID); err != nil {
		return len(hashes), fmt.Errorf("forget personal grants: %w", err)
	}
	s.InvalidateEnv(ctx, env.ID)
	return len(hashes), nil
}

// RevokeAfterDemotion follows a person who is no longer an owner or admin:
// on the environments reserved to a list they are not on, their keys are
// revoked and what they connected is forgotten. While they are still an
// admin nothing happens. It returns how many keys were revoked.
func (s *Service) RevokeAfterDemotion(ctx context.Context, orgID, userID string) (int, error) {
	hashes, err := s.Store.RevokeRestrictedKeysOfUser(ctx, orgID, userID)
	s.invalidateTokens(ctx, hashes)
	if err != nil {
		return len(hashes), fmt.Errorf("revoke keys: %w", err)
	}
	envs, err := s.Store.EnvIDsNotUsableBy(ctx, orgID, userID)
	if err != nil {
		return len(hashes), fmt.Errorf("environments no longer usable: %w", err)
	}
	for _, id := range envs {
		s.ForgetPersonalGrants(ctx, orgID, id, userID)
	}
	return len(hashes), nil
}

// invalidateTokens drops revoked keys from every gateway cache.
func (s *Service) invalidateTokens(ctx context.Context, hashes []string) {
	for _, h := range hashes {
		s.InvalidateToken(ctx, h)
	}
}
