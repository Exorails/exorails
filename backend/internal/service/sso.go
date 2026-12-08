package service

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/Exorails/exorails/backend/internal/auth"
	"github.com/Exorails/exorails/backend/internal/model"
)

// EnforceSSO applies the sign-in policies of the organizations the user
// belongs to. prof is nil for password and magic-link sign-ins. Owners are
// exempt so a policy can never lock an organization out.
func (s *Service) EnforceSSO(ctx context.Context, user *model.User, prof *auth.SocialProfile) error {
	orgs, err := s.Store.OrgsForUser(ctx, user.ID)
	if err != nil {
		return err
	}
	for _, o := range orgs {
		if o.Role == model.RoleOwner {
			continue
		}
		var p SSOPolicy
		if len(o.SSOPolicy) == 0 || json.Unmarshal(o.SSOPolicy, &p) != nil || p.Provider == "" {
			continue
		}
		label := map[string]string{"google": "Google", "microsoft": "Microsoft", "github": "GitHub", "oidc": s.Cfg.OIDCDisplayName}[p.Provider]
		if label == "" {
			label = p.Provider
		}
		if prof == nil || prof.Provider != p.Provider {
			return Fail(403, "sso_required", o.Name+" requires signing in with "+label+".")
		}
		switch p.Provider {
		case "google", "microsoft", "oidc":
			if p.Domain != "" && !strings.EqualFold(prof.Domain, p.Domain) {
				return Fail(403, "sso_domain", o.Name+" requires an account on the "+p.Domain+" domain.")
			}
		case "github":
			if p.GitHubOrg != "" && !containsFold(prof.Orgs, p.GitHubOrg) {
				return Fail(403, "sso_org", o.Name+" requires a GitHub account that is a member of the "+p.GitHubOrg+" organization.")
			}
		}
	}
	return nil
}

func containsFold(list []string, want string) bool {
	for _, s := range list {
		if strings.EqualFold(s, want) {
			return true
		}
	}
	return false
}
