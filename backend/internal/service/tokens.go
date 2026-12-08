package service

import (
	"context"
	"strings"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
)

// CreatePAT mints a personal API token; the value is shown once.
func (s *Service) CreatePAT(ctx context.Context, user *model.User, org *model.Org, name string, scopes []string, ip string) (*model.APIToken, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "CLI"
	}
	scopes = cleanScopes(scopes)
	if len(scopes) == 0 {
		return nil, "", FieldError("scopes", "A token needs at least one scope: read or manage.")
	}
	token := ids.NewPAT()
	t, err := s.Store.CreateAPIToken(ctx, user.ID, org.ID, name, ids.Hash(token), ids.Prefix(token), scopes)
	if err != nil {
		return nil, "", err
	}
	s.Store.Audit(ctx, org.ID, &user.ID, "token.create", "api_token", t.ID, map[string]any{"name": name}, ip)
	return t, token, nil
}

// Scopes a personal token can carry. `read` may only issue safe requests;
// `manage` may change things. Anything else is refused at creation rather
// than stored and quietly ignored.
const (
	ScopeRead   = "read"
	ScopeManage = "manage"
)

func cleanScopes(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case ScopeRead:
			if !seen[ScopeRead] {
				seen[ScopeRead] = true
				out = append(out, ScopeRead)
			}
		case ScopeManage:
			if !seen[ScopeManage] {
				seen[ScopeManage] = true
				out = append(out, ScopeManage)
			}
		}
	}
	if len(in) == 0 {
		return []string{ScopeManage}
	}
	return out
}

// PATMayWrite reports whether a token is allowed to change anything.
func PATMayWrite(t *model.APIToken) bool {
	for _, s := range t.Scopes {
		if s == ScopeManage {
			return true
		}
	}
	return false
}
