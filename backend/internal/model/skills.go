package model

import "time"

// Where a skill comes from.
const (
	SkillSourceExorails = "exorails" // written by us, shipped with the code
	SkillSourceGitHub   = "github"   // a public SKILL.md, imported and pinned
	SkillSourceCustom   = "custom"   // written by a customer, private to the org
)

// Skill is a procedure an agent can load: the name and description it sees
// in the tool list, and the body it reads when it calls the tool. The body
// is not a secret and travels through every cache; nothing in it is hidden
// from JSON on purpose.
type Skill struct {
	ID          string  `db:"id" json:"id"`
	OrgID       *string `db:"org_id" json:"orgId,omitempty"` // nil = catalogue
	Source      string  `db:"source" json:"source"`
	Slug        string  `db:"slug" json:"slug"`
	Name        string  `db:"name" json:"name"`
	Description string  `db:"description" json:"description"`
	Body        string  `db:"body" json:"body,omitempty"`
	// Origin and pin of a GitHub skill: the file's git object id at import.
	RepositoryURL *string `db:"repository_url" json:"repositoryUrl"`
	Path          *string `db:"path" json:"path,omitempty"`
	CommitSHA     *string `db:"commit_sha" json:"commitSha,omitempty"`
	// A newer upstream version, held until an admin applies it.
	UpstreamSHA    *string    `db:"upstream_sha" json:"upstreamSha,omitempty"`
	UpstreamBody   *string    `db:"upstream_body" json:"-"`
	Stars          *int       `db:"stars" json:"stars"`
	StarsFetchedAt *time.Time `db:"stars_fetched_at" json:"-"`
	Verified       bool       `db:"verified" json:"verified"`
	Active         bool       `db:"active" json:"active"`
	Sort           int        `db:"sort" json:"sort"`
	CreatedBy      *string    `db:"created_by" json:"-"`
	// HasLogo is read with the row; LogoURL and Mono are set by the API.
	HasLogo   bool      `db:"has_logo" json:"hasLogo"`
	LogoURL   string    `db:"-" json:"logoUrl,omitempty"`
	Mono      string    `db:"-" json:"mono,omitempty"`
	CreatedAt time.Time `db:"created_at" json:"createdAt"`
	UpdatedAt time.Time `db:"updated_at" json:"updatedAt"`
}

// ToolName is what the agent sees in the tool list. The prefix is fixed,
// whatever the environment's prefix mode: a procedure has to be told apart
// from a tool that acts.
func (s *Skill) ToolName() string { return "skill__" + s.Slug }

// HasUpdate reports whether a newer upstream version is waiting.
func (s *Skill) HasUpdate() bool {
	return s.UpstreamSHA != nil && (s.CommitSHA == nil || *s.UpstreamSHA != *s.CommitSHA)
}

// EnvSkill is a skill attached to an environment.
type EnvSkill struct {
	Skill
	Enabled bool      `db:"enabled" json:"enabled"`
	AddedAt time.Time `db:"added_at" json:"addedAt"`
}
