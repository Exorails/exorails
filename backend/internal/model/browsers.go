package model

import "time"

const (
	BrowserModePersonal = "personal"
	BrowserModeShared   = "shared"

	BrowserAccessAdmins  = "admins"
	BrowserAccessMembers = "members"

	BrowserAddonNone     = "none"
	BrowserAddonActive   = "active"
	BrowserAddonPastDue  = "past_due"
	BrowserAddonCanceled = "canceled"
)

// EnvBrowserSettings holds the per-gateway configuration for isolated browsers.
type EnvBrowserSettings struct {
	EnvID              string    `db:"env_id" json:"envId"`
	Enabled            bool      `db:"enabled" json:"enabled"`
	Mode               string    `db:"mode" json:"mode"`                             // personal | shared
	SharedViewerAccess string    `db:"shared_viewer_access" json:"sharedViewerAccess"` // admins | members
	PolicyMode         string    `db:"policy_mode" json:"policyMode"`                // open | allowlist | blacklist
	PolicyDomains      []string  `db:"policy_domains" json:"policyDomains"`
	UpdatedAt          time.Time `db:"updated_at" json:"updatedAt"`
}

// BrowserWorker is one browserd worker server registered in the pool.
// ControlSecretCiphertext is write-only and never serialized to JSON.
type BrowserWorker struct {
	ID                      string    `db:"id" json:"id"`
	Name                    string    `db:"name" json:"name"`
	Region                  string    `db:"region" json:"region"`
	ControlURL              string    `db:"control_url" json:"controlUrl"`
	ViewerURL               string    `db:"viewer_url" json:"viewerUrl"`
	ControlSecretCiphertext []byte    `db:"control_secret_ciphertext" json:"-"`
	MaxSessions             int       `db:"max_sessions" json:"maxSessions"`
	Enabled                 bool      `db:"enabled" json:"enabled"`
	Draining                bool      `db:"draining" json:"draining"`
	CreatedAt               time.Time `db:"created_at" json:"createdAt"`
	UpdatedAt               time.Time `db:"updated_at" json:"updatedAt"`
}

// BrowserProfile is one encrypted isolated browser profile (personal per user
// or shared per gateway). DEKCiphertext is never serialized to JSON.
type BrowserProfile struct {
	ID            string     `db:"id" json:"id"`
	OrgID         string     `db:"org_id" json:"orgId"`
	EnvID         string     `db:"env_id" json:"envId"`
	UserID        *string    `db:"user_id" json:"userId,omitempty"`
	Mode          string     `db:"mode" json:"mode"`
	StorageKey    string     `db:"storage_key" json:"-"`
	DEKCiphertext []byte     `db:"dek_ciphertext" json:"-"`
	DEKKeyVersion int        `db:"dek_key_version" json:"-"`
	Status        string     `db:"status" json:"status"`
	WorkerID      *string    `db:"worker_id" json:"-"`
	WorkerURL     *string    `db:"worker_url" json:"-"`
	ArchiveBytes  int64      `db:"archive_bytes" json:"archiveBytes"`
	LastActiveAt  *time.Time `db:"last_active_at" json:"lastActiveAt,omitempty"`
	CreatedAt     time.Time  `db:"created_at" json:"createdAt"`
	UpdatedAt     time.Time  `db:"updated_at" json:"updatedAt"`
}

// BrowserSession tracks active duration of one browser wake/hibernate cycle.
type BrowserSession struct {
	ID            string     `db:"id" json:"id"`
	ProfileID     string     `db:"profile_id" json:"profileId"`
	OrgID         string     `db:"org_id" json:"orgId"`
	EnvID         string     `db:"env_id" json:"envId"`
	StartedBy     *string    `db:"started_by" json:"startedBy,omitempty"`
	StartedAt     time.Time  `db:"started_at" json:"startedAt"`
	EndedAt       *time.Time `db:"ended_at" json:"endedAt,omitempty"`
	ActiveSeconds int        `db:"active_seconds" json:"activeSeconds"`
	EndReason     *string    `db:"end_reason" json:"endReason,omitempty"`
}
