package worker

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/registry"
	"github.com/Exorails/exorails/backend/internal/skills"
)

// skillsDiscover walks GitHub for SKILL.md files and records the new ones.
// Without a token GitHub allows sixty requests an hour, which is a few
// dozen repositories per run; with one it also reaches code search. Either
// way the job stops cleanly at the first rate limit and continues tomorrow.
func (w *Worker) skillsDiscover(ctx context.Context) (any, error) {
	token := w.cfg.GitHubAPIToken
	cap := 400
	if token != "" {
		cap = 1500
	}
	found, derr := skills.Discover(ctx, w.svc.Guard, token, cap)
	inserted, updated, skipped := 0, 0, 0
	for _, f := range found {
		if ctx.Err() != nil {
			break
		}
		doc, sha, err := skills.Fetch(ctx, w.svc.Guard, token, f)
		if err != nil {
			if errors.Is(err, skills.RateLimited) {
				derr = err
				break
			}
			skipped++
			continue
		}
		if doc.Internal {
			skipped++
			continue
		}
		slug := skills.Slug(doc.Name)
		if slug == "" {
			skipped++
			continue
		}
		// A name already used by another origin gets the owner in front.
		if taken, _ := w.st.SkillSlugTaken(ctx, slug, f.RepoURL, f.Path); taken {
			slug = skills.Slug(f.Owner + "-" + doc.Name)
			if taken, _ := w.st.SkillSlugTaken(ctx, slug, f.RepoURL, f.Path); taken {
				skipped++
				continue
			}
		}
		repoURL, p, commit := f.RepoURL, f.Path, sha
		sk := &model.Skill{Source: model.SkillSourceGitHub, Slug: slug, Name: strings.TrimSpace(doc.Name), Description: doc.Description, Body: doc.Body,
			RepositoryURL: &repoURL, Path: &p, CommitSHA: &commit, Stars: f.Stars}
		ins, err := w.st.UpsertGitHubSkill(ctx, sk)
		if err != nil {
			// A second copy of a skill the repository already gave us, or a
			// row we cannot write: either way not this run's problem.
			skipped++
			continue
		}
		if ins {
			inserted++
		} else {
			updated++
		}
	}
	stats := map[string]any{"found": len(found), "inserted": inserted, "updated": updated, "skipped": skipped, "authenticated": token != ""}
	if derr != nil && !errors.Is(derr, skills.RateLimited) {
		return stats, derr
	}
	if errors.Is(derr, skills.RateLimited) {
		stats["rateLimited"] = true
	}
	return stats, nil
}

// skillsStars refreshes the star counts of GitHub skills, a week apart.
func (w *Worker) skillsStars(ctx context.Context) (any, error) {
	token := w.cfg.GitHubAPIToken
	batch := 500
	if token == "" {
		batch = 10
	}
	list, err := w.st.SkillsDueForStars(ctx, 7*24*time.Hour, batch)
	if err != nil {
		return nil, err
	}
	targets := make([]registry.StarTarget, 0, len(list))
	for _, sk := range list {
		targets = append(targets, registry.StarTarget{ID: sk.ID, RepoURL: *sk.RepositoryURL})
	}
	counts, rateLimited := registry.FetchStars(ctx, w.svc.Guard, token, targets)
	fetched := 0
	for id, stars := range counts {
		if err := w.st.SetSkillStars(ctx, id, stars); err == nil {
			fetched++
		}
	}
	return map[string]any{"tried": len(targets), "fetched": fetched, "rateLimited": rateLimited}, nil
}

// skillsLogos fetches the GitHub avatar of each skill's publisher, through
// the guard, and keeps it as bytes. Sites are never visited: a skill has no
// website of its own, and the avatar is the face people know it by.
func (w *Worker) skillsLogos(ctx context.Context) (any, error) {
	list, err := w.st.SkillsDueForLogo(ctx, 30*24*time.Hour, 200)
	if err != nil {
		return nil, err
	}
	var found int64
	w.parallel(ctx, len(list), 8, func(i int) {
		sk := list[i]
		data, ctype := registry.FindLogo(ctx, w.svc.Guard, registry.LogoSources{RepositoryURL: *sk.RepositoryURL, SkipSites: true})
		if err := w.st.SetSkillLogo(ctx, sk.ID, data, ctype); err == nil && data != nil {
			atomic.AddInt64(&found, 1)
		}
	})
	return map[string]any{"tried": len(list), "found": found}, nil
}

// skillsRefresh looks at the origin of GitHub skills and parks a changed
// file in the upstream columns. The served text never moves on its own: an
// admin reads the diff and applies it.
func (w *Worker) skillsRefresh(ctx context.Context) (any, error) {
	token := w.cfg.GitHubAPIToken
	batch := 200
	if token == "" {
		batch = 25
	}
	list, err := w.st.SkillsDueForRefresh(ctx, 24*time.Hour, batch)
	if err != nil {
		return nil, err
	}
	checked, changed := 0, 0
	for _, sk := range list {
		if ctx.Err() != nil {
			break
		}
		owner, repo, ok := skills.RepoParts(*sk.RepositoryURL)
		if !ok || sk.Path == nil {
			continue
		}
		doc, sha, err := skills.Fetch(ctx, w.svc.Guard, token, skills.Found{Owner: owner, Repo: repo, Path: *sk.Path})
		if err != nil {
			if errors.Is(err, skills.RateLimited) {
				break
			}
			slog.Debug("skills: refresh", "slug", sk.Slug, "err", err)
			_ = w.st.TouchSkill(ctx, sk.ID)
			continue
		}
		checked++
		if sk.CommitSHA != nil && *sk.CommitSHA == sha {
			_ = w.st.SetSkillUpstream(ctx, sk.ID, "", "")
			continue
		}
		if err := w.st.SetSkillUpstream(ctx, sk.ID, sha, doc.Body); err == nil {
			changed++
		}
	}
	return map[string]any{"due": len(list), "checked": checked, "changed": changed}, nil
}
