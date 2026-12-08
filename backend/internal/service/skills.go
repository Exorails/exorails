package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/skills"
	"github.com/Exorails/exorails/backend/internal/store"
)

// SkillInput is what a customer writes for a skill of their own.
type SkillInput struct {
	Slug        string
	Name        string
	Description string
	Body        string
}

var skillSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// ValidateSkillInput normalizes the input and reports the first problem.
func ValidateSkillInput(in *SkillInput) error {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.Body = strings.TrimSpace(strings.ReplaceAll(in.Body, "\r\n", "\n"))
	in.Slug = strings.TrimSpace(in.Slug)
	if in.Slug == "" {
		in.Slug = skills.Slug(in.Name)
	}
	switch {
	case in.Name == "":
		return FieldError("name", "Give the skill a name.")
	case len(in.Name) > skills.NameMax:
		return FieldError("name", fmt.Sprintf("Keep the name under %d characters.", skills.NameMax))
	case !skillSlugRe.MatchString(in.Slug):
		return FieldError("slug", "Lowercase letters, digits and hyphens only, 64 at most.")
	case in.Description == "":
		return FieldError("description", "Write the one line the agent reads to decide whether this skill applies.")
	case len(in.Description) > skills.DescriptionMax:
		return FieldError("description", fmt.Sprintf("The description is read in every session; keep it under %d characters.", skills.DescriptionMax))
	case in.Body == "":
		return FieldError("body", "The body is what the agent follows. It cannot be empty.")
	case len(in.Body) > skills.BodyMax:
		return FieldError("body", fmt.Sprintf("The body is %d bytes; the limit is %d.", len(in.Body), skills.BodyMax))
	}
	return nil
}

// skillRoom checks the plan's ceiling before one more skill is attached.
func (s *Service) skillRoom(ctx context.Context, org *model.Org, env *model.Environment) error {
	limits, err := s.Limits(ctx, org)
	if err != nil {
		return err
	}
	if limits.MaxSkillsPerEnv < 0 {
		return nil
	}
	n, _ := s.Store.CountEnvSkills(ctx, env.ID)
	if int64(n) >= limits.MaxSkillsPerEnv {
		return Fail(402, "limit_skills", fmt.Sprintf("The %s plan allows %d skills per environment. Upgrade to add more.", limits.PlanName, limits.MaxSkillsPerEnv))
	}
	return nil
}

// skillTouched makes the gateway pick the change up: the configuration
// version moves and every replica drops its copy.
func (s *Service) skillTouched(ctx context.Context, envID string) {
	_ = s.Store.BumpEnvConfig(ctx, envID)
	s.InvalidateEnv(ctx, envID)
}

// AttachSkill adds a catalogue skill, or one of the organization's own, to
// an environment.
func (s *Service) AttachSkill(ctx context.Context, org *model.Org, env *model.Environment, user *model.User, skillID, ip string) (*model.EnvSkill, error) {
	sk, err := s.Store.SkillByID(ctx, skillID)
	if err != nil {
		return nil, FieldError("skillId", "Unknown skill.")
	}
	if !sk.Active || (sk.OrgID != nil && *sk.OrgID != org.ID) {
		return nil, FieldError("skillId", "Unknown skill.")
	}
	if err := s.skillRoom(ctx, org, env); err != nil {
		return nil, err
	}
	if err := s.Store.AttachSkill(ctx, env.ID, sk.ID, &user.ID); err != nil {
		return nil, err
	}
	s.skillTouched(ctx, env.ID)
	s.Store.Audit(ctx, org.ID, &user.ID, "skill.attach", "skill", sk.ID, map[string]any{"env": env.Slug, "slug": sk.Slug, "source": sk.Source}, ip)
	return s.envSkill(ctx, env.ID, sk.ID)
}

// CreateCustomSkill writes a skill private to the organization and attaches
// it to the environment it was written in.
func (s *Service) CreateCustomSkill(ctx context.Context, org *model.Org, env *model.Environment, user *model.User, in SkillInput, ip string) (*model.EnvSkill, error) {
	if err := ValidateSkillInput(&in); err != nil {
		return nil, err
	}
	if err := s.skillRoom(ctx, org, env); err != nil {
		return nil, err
	}
	if _, err := s.Store.SkillBySlug(ctx, &org.ID, in.Slug); err == nil {
		return nil, FieldError("slug", "Your organization already has a skill with this slug.")
	}
	sk := &model.Skill{OrgID: &org.ID, Source: model.SkillSourceCustom, Slug: in.Slug, Name: in.Name, Description: in.Description, Body: in.Body, Active: true, Sort: 100, CreatedBy: &user.ID}
	if err := s.Store.CreateSkill(ctx, sk); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, FieldError("slug", "Your organization already has a skill with this slug.")
		}
		return nil, err
	}
	if err := s.Store.AttachSkill(ctx, env.ID, sk.ID, &user.ID); err != nil {
		return nil, err
	}
	s.skillTouched(ctx, env.ID)
	s.Store.Audit(ctx, org.ID, &user.ID, "skill.create", "skill", sk.ID, map[string]any{"env": env.Slug, "slug": sk.Slug}, ip)
	return s.envSkill(ctx, env.ID, sk.ID)
}

// UpdateCustomSkill edits a skill the organization wrote. Every environment
// carrying it sees the new text.
func (s *Service) UpdateCustomSkill(ctx context.Context, org *model.Org, user *model.User, skillID string, in SkillInput, ip string) (*model.Skill, error) {
	sk, err := s.Store.SkillByID(ctx, skillID)
	if err != nil || sk.OrgID == nil || *sk.OrgID != org.ID || sk.Source != model.SkillSourceCustom {
		return nil, Fail(404, "not_found", "This skill is not one of yours.")
	}
	in.Slug = sk.Slug
	if err := ValidateSkillInput(&in); err != nil {
		return nil, err
	}
	sk.Name, sk.Description, sk.Body = in.Name, in.Description, in.Body
	if err := s.Store.UpdateSkill(ctx, sk); err != nil {
		return nil, err
	}
	s.InvalidateSkillEnvs(ctx, sk.ID)
	s.Store.Audit(ctx, org.ID, &user.ID, "skill.update", "skill", sk.ID, map[string]any{"slug": sk.Slug}, ip)
	return sk, nil
}

// SetSkillEnabled pauses or resumes a skill in one environment.
func (s *Service) SetSkillEnabled(ctx context.Context, org *model.Org, env *model.Environment, user *model.User, skillID string, enabled bool, ip string) (*model.EnvSkill, error) {
	if err := s.Store.SetEnvSkillEnabled(ctx, env.ID, skillID, enabled); err != nil {
		return nil, Fail(404, "not_found", "This skill is not attached to the environment.")
	}
	s.skillTouched(ctx, env.ID)
	s.Store.Audit(ctx, org.ID, &user.ID, "skill.toggle", "skill", skillID, map[string]any{"env": env.Slug, "enabled": enabled}, ip)
	return s.envSkill(ctx, env.ID, skillID)
}

// DetachSkill removes a skill from an environment. A custom skill nobody
// else uses goes with it: there is no screen where an orphan would show.
func (s *Service) DetachSkill(ctx context.Context, org *model.Org, env *model.Environment, user *model.User, skillID, ip string) error {
	if err := s.Store.DetachSkill(ctx, env.ID, skillID); err != nil {
		return Fail(404, "not_found", "This skill is not attached to the environment.")
	}
	s.skillTouched(ctx, env.ID)
	if sk, err := s.Store.SkillByID(ctx, skillID); err == nil && sk.Source == model.SkillSourceCustom && sk.OrgID != nil && *sk.OrgID == org.ID {
		if n, _ := s.Store.CountSkillAttachments(ctx, sk.ID); n == 0 {
			_ = s.Store.DeleteSkill(ctx, sk.ID)
		}
	}
	s.Store.Audit(ctx, org.ID, &user.ID, "skill.detach", "skill", skillID, map[string]any{"env": env.Slug}, ip)
	return nil
}

// InvalidateSkillEnvs refreshes every environment carrying a skill after
// its text changed.
func (s *Service) InvalidateSkillEnvs(ctx context.Context, skillID string) {
	envs, _ := s.Store.EnvsUsingSkill(ctx, skillID)
	for _, id := range envs {
		s.skillTouched(ctx, id)
	}
}

func (s *Service) envSkill(ctx context.Context, envID, skillID string) (*model.EnvSkill, error) {
	list, err := s.Store.SkillsByEnv(ctx, envID)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == skillID {
			return &list[i], nil
		}
	}
	return nil, store.ErrNotFound
}
