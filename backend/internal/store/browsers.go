package store

import (
	"context"
	"errors"
	"time"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
)

const browserProfileCols = `id, org_id, env_id, user_id, mode, storage_key, dek_ciphertext, dek_key_version, status, worker_id, worker_url, archive_bytes, last_active_at, created_at, updated_at`

const browserWorkerCols = `id, name, region, control_url, viewer_url, control_secret_ciphertext, max_sessions, enabled, draining, created_at, updated_at`

// BrowserWorkers lists all registered browserd worker servers.
func (s *Store) BrowserWorkers(ctx context.Context) ([]model.BrowserWorker, error) {
	return many[model.BrowserWorker](ctx, s.db, `select `+browserWorkerCols+` from browser_workers order by created_at asc`)
}

// BrowserWorkerByID fetches one registered browser worker by id.
func (s *Store) BrowserWorkerByID(ctx context.Context, id string) (*model.BrowserWorker, error) {
	return one[model.BrowserWorker](ctx, s.db, `select `+browserWorkerCols+` from browser_workers where id = $1`, id)
}

// CountEnabledBrowserWorkers reports how many DB workers are currently enabled.
func (s *Store) CountEnabledBrowserWorkers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `select count(*) from browser_workers where enabled = true`).Scan(&n)
	return n, err
}

// CreateBrowserWorker inserts a new browser worker node.
func (s *Store) CreateBrowserWorker(ctx context.Context, w model.BrowserWorker) (*model.BrowserWorker, error) {
	if w.ID == "" {
		w.ID = ids.NewString()
	}
	if w.Region == "" {
		w.Region = "eu"
	}
	if w.MaxSessions <= 0 {
		w.MaxSessions = 16
	}
	return one[model.BrowserWorker](ctx, s.db, `
		insert into browser_workers (id, name, region, control_url, viewer_url, control_secret_ciphertext, max_sessions, enabled, draining)
		values ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		returning `+browserWorkerCols,
		w.ID, w.Name, w.Region, w.ControlURL, w.ViewerURL, w.ControlSecretCiphertext, w.MaxSessions, w.Enabled, w.Draining)
}

// UpdateBrowserWorker updates mutable fields of a browser worker node.
func (s *Store) UpdateBrowserWorker(ctx context.Context, w model.BrowserWorker) (*model.BrowserWorker, error) {
	return one[model.BrowserWorker](ctx, s.db, `
		update browser_workers
		set name = $2,
		    region = $3,
		    control_url = $4,
		    viewer_url = $5,
		    control_secret_ciphertext = $6,
		    max_sessions = $7,
		    enabled = $8,
		    draining = $9,
		    updated_at = now()
		where id = $1
		returning `+browserWorkerCols,
		w.ID, w.Name, w.Region, w.ControlURL, w.ViewerURL, w.ControlSecretCiphertext, w.MaxSessions, w.Enabled, w.Draining)
}

// DeleteBrowserWorker deletes a browser worker from the pool.
func (s *Store) DeleteBrowserWorker(ctx context.Context, id string) error {
	return execOne(ctx, s.db, `delete from browser_workers where id = $1`, id)
}

// UpdateOrgBrowserAddon persists the Pro browser add-on subscription state.
func (s *Store) UpdateOrgBrowserAddon(ctx context.Context, orgID, status string, subID *string, periodEnd, cancelAt *time.Time) error {
	_, err := exec(ctx, s.db, `
		update orgs
		set browser_addon_status = $2,
		    browser_addon_subscription_id = $3,
		    browser_addon_period_end = $4,
		    browser_addon_cancel_at = $5,
		    updated_at = now()
		where id = $1`, orgID, status, subID, periodEnd, cancelAt)
	return err
}

// OrgByBrowserAddonSub looks up an org by its browser add-on Stripe subscription id.
func (s *Store) OrgByBrowserAddonSub(ctx context.Context, subID string) (*model.Org, error) {
	return one[model.Org](ctx, s.db, `select `+orgCols+` from orgs where browser_addon_subscription_id = $1 and deleted_at is null`, subID)
}

// EnvBrowserSettings returns the browser config of an environment (or defaults if unset).
func (s *Store) EnvBrowserSettings(ctx context.Context, envID string) (*model.EnvBrowserSettings, error) {
	row, err := one[model.EnvBrowserSettings](ctx, s.db, `
		select env_id, enabled, mode, shared_viewer_access, policy_mode, policy_domains, updated_at
		from env_browser_settings where env_id = $1`, envID)
	if errors.Is(err, ErrNotFound) {
		return &model.EnvBrowserSettings{
			EnvID:              envID,
			Enabled:            false,
			Mode:               model.BrowserModePersonal,
			SharedViewerAccess: model.BrowserAccessAdmins,
			PolicyMode:         "open",
			PolicyDomains:      []string{},
		}, nil
	}
	if err != nil {
		return nil, err
	}
	if row.PolicyDomains == nil {
		row.PolicyDomains = []string{}
	}
	return row, nil
}

// UpsertEnvBrowserSettings writes the browser configuration of an environment.
func (s *Store) UpsertEnvBrowserSettings(ctx context.Context, cfg model.EnvBrowserSettings) (*model.EnvBrowserSettings, error) {
	if cfg.PolicyDomains == nil {
		cfg.PolicyDomains = []string{}
	}
	return one[model.EnvBrowserSettings](ctx, s.db, `
		insert into env_browser_settings (env_id, enabled, mode, shared_viewer_access, policy_mode, policy_domains, updated_at)
		values ($1, $2, $3, $4, $5, $6, now())
		on conflict (env_id) do update set
			enabled = excluded.enabled,
			mode = excluded.mode,
			shared_viewer_access = excluded.shared_viewer_access,
			policy_mode = excluded.policy_mode,
			policy_domains = excluded.policy_domains,
			updated_at = now()
		returning env_id, enabled, mode, shared_viewer_access, policy_mode, policy_domains, updated_at`,
		cfg.EnvID, cfg.Enabled, cfg.Mode, cfg.SharedViewerAccess, cfg.PolicyMode, cfg.PolicyDomains)
}

// BrowserProfileByEnvUser fetches a personal profile (userID != nil) or the shared profile (userID == nil).
func (s *Store) BrowserProfileByEnvUser(ctx context.Context, envID string, userID *string) (*model.BrowserProfile, error) {
	if userID == nil {
		return one[model.BrowserProfile](ctx, s.db, `select `+browserProfileCols+` from browser_profiles where env_id = $1 and user_id is null`, envID)
	}
	return one[model.BrowserProfile](ctx, s.db, `select `+browserProfileCols+` from browser_profiles where env_id = $1 and user_id = $2`, envID, *userID)
}

// BrowserProfileByID fetches one browser profile by id.
func (s *Store) BrowserProfileByID(ctx context.Context, id string) (*model.BrowserProfile, error) {
	return one[model.BrowserProfile](ctx, s.db, `select `+browserProfileCols+` from browser_profiles where id = $1`, id)
}

// BrowserProfilesByEnv lists every profile belonging to an environment.
func (s *Store) BrowserProfilesByEnv(ctx context.Context, envID string) ([]model.BrowserProfile, error) {
	return many[model.BrowserProfile](ctx, s.db, `select `+browserProfileCols+` from browser_profiles where env_id = $1 order by created_at asc`, envID)
}

// BrowserProfilesByOrgUser lists every personal profile of a member in an org (for revocation).
func (s *Store) BrowserProfilesByOrg(ctx context.Context, orgID string) ([]model.BrowserProfile, error) {
	return many[model.BrowserProfile](ctx, s.db, `select `+browserProfileCols+` from browser_profiles where org_id = $1`, orgID)
}

func (s *Store) BrowserProfilesByOrgUser(ctx context.Context, orgID, userID string) ([]model.BrowserProfile, error) {
	return many[model.BrowserProfile](ctx, s.db, `select `+browserProfileCols+` from browser_profiles where org_id = $1 and user_id = $2`, orgID, userID)
}

// CreateBrowserProfile inserts a new profile row; returns existing row on concurrent insert.
func (s *Store) CreateBrowserProfile(ctx context.Context, p model.BrowserProfile) (*model.BrowserProfile, error) {
	if p.ID == "" {
		p.ID = ids.NewString()
	}
	if p.Status == "" {
		p.Status = "idle"
	}
	row, err := one[model.BrowserProfile](ctx, s.db, `
		insert into browser_profiles (id, org_id, env_id, user_id, mode, storage_key, dek_ciphertext, dek_key_version, status)
		values ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		returning `+browserProfileCols,
		p.ID, p.OrgID, p.EnvID, p.UserID, p.Mode, p.StorageKey, p.DEKCiphertext, p.DEKKeyVersion, p.Status)
	if err != nil {
		if existing, gerr := s.BrowserProfileByEnvUser(ctx, p.EnvID, p.UserID); gerr == nil {
			return existing, nil
		}
		return nil, err
	}
	return row, nil
}

// UpdateBrowserProfileState updates status, worker_id, worker_url, archive_bytes and last_active_at.
func (s *Store) UpdateBrowserProfileState(ctx context.Context, id, status string, workerID, workerURL *string, archiveBytes *int64, touch bool) error {
	_, err := exec(ctx, s.db, `
		update browser_profiles
		set status = $2,
		    worker_id = case when $2 = 'idle' then null else coalesce($3, worker_id) end,
		    worker_url = case when $2 = 'idle' then null else coalesce($4, worker_url) end,
		    archive_bytes = coalesce($5, archive_bytes),
		    last_active_at = case when $6 then now() else last_active_at end,
		    updated_at = now()
		where id = $1`, id, status, workerID, workerURL, archiveBytes, touch)
	return err
}

// DeleteBrowserProfile deletes a profile row (and cascades its sessions).
func (s *Store) DeleteBrowserProfile(ctx context.Context, id string) error {
	_, err := exec(ctx, s.db, `delete from browser_profiles where id = $1`, id)
	return err
}

// StartBrowserSession opens a browser_sessions row if none is currently open for profileID.
func (s *Store) StartBrowserSession(ctx context.Context, profileID, orgID, envID string, startedBy *string) error {
	_, err := exec(ctx, s.db, `
		insert into browser_sessions (id, profile_id, org_id, env_id, started_by)
		select $1, $2, $3, $4, $5
		where not exists (select 1 from browser_sessions where profile_id = $2 and ended_at is null)`,
		ids.NewString(), profileID, orgID, envID, startedBy)
	return err
}

// CloseBrowserSession closes any open session row for profileID and records active_seconds.
func (s *Store) CloseBrowserSession(ctx context.Context, profileID string, activeSeconds int, reason string) error {
	if activeSeconds < 1 {
		activeSeconds = 1
	}
	_, err := exec(ctx, s.db, `
		update browser_sessions
		set ended_at = now(),
		    active_seconds = greatest(active_seconds, $2),
		    end_reason = $3
		where profile_id = $1 and ended_at is null`, profileID, activeSeconds, reason)
	return err
}

// OrgBrowserMonthlySeconds returns the total active browser seconds used by orgID
// in the current UTC calendar month (closed sessions + elapsed time of open sessions).
func (s *Store) OrgBrowserMonthlySeconds(ctx context.Context, orgID string, now time.Time) (int64, error) {
	monthStart := time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	var total int64
	err := s.db.QueryRow(ctx, `
		select coalesce(sum(
			case when ended_at is not null then active_seconds
			     else greatest(0, extract(epoch from (now() - started_at))::int)
			end
		), 0)
		from browser_sessions
		where org_id = $1 and started_at >= $2`, orgID, monthStart).Scan(&total)
	return total, err
}

// AdminBrowserProfileRow joins profile info with org, env and user names for staff back-office.
type AdminBrowserProfileRow struct {
	model.BrowserProfile
	OrgName   string  `db:"org_name" json:"orgName"`
	EnvName   string  `db:"env_name" json:"envName"`
	EnvSlug   string  `db:"env_slug" json:"envSlug"`
	UserEmail *string `db:"user_email" json:"userEmail,omitempty"`
}

// AdminBrowserProfiles lists all isolated browser profiles for staff back-office.
func (s *Store) AdminBrowserProfiles(ctx context.Context, limit int) ([]AdminBrowserProfileRow, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	return many[AdminBrowserProfileRow](ctx, s.db, `
		select bp.`+colsWithPrefix(browserProfileCols, "bp.")+`,
		       o.name as org_name,
		       e.name as env_name,
		       e.slug as env_slug,
		       u.email as user_email
		from browser_profiles bp
		join orgs o on o.id = bp.org_id
		join environments e on e.id = bp.env_id
		left join users u on u.id = bp.user_id
		order by bp.updated_at desc
		limit $1`, limit)
}
