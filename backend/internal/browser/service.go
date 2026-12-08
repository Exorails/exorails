// Package browser implements the control-plane use cases for isolated browsers
// attached to Exorails gateways.
package browser

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Exorails/exorails/backend/internal/browserd"
	"github.com/Exorails/exorails/backend/internal/config"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/vault"
)

// Entitlement describes what the organization's plan + Pro add-on allows.
type Entitlement struct {
	WorkerConfigured bool       `json:"workerConfigured"`
	Available        bool       `json:"available"`
	IncludedInPlan   bool       `json:"includedInPlan"`
	AddonAvailable   bool       `json:"addonAvailable"`
	AddonActive      bool       `json:"addonActive"`
	AddonStatus      string     `json:"addonStatus"`
	AddonPriceCents  int        `json:"addonPriceCents"`
	AddonPeriodEnd   *time.Time `json:"addonPeriodEnd,omitempty"`
	AddonCancelAt    *time.Time `json:"addonCancelAt,omitempty"`
	Currency         string     `json:"currency"`
	SharedAllowed    bool       `json:"sharedAllowed"`
	MonthlyMinutes   int        `json:"monthlyMinutes"` // -1 = unlimited
	UsedMinutes      int        `json:"usedMinutes"`
	MaxConcurrent    int        `json:"maxConcurrent"`
}

// ProfileView is the caller's isolated browser profile state on a gateway.
type ProfileView struct {
	ID            string     `json:"id"`
	Mode          string     `json:"mode"`
	Status        string     `json:"status"` // idle | running
	HumanActive   bool       `json:"humanActive"`
	AgentsPaused  bool       `json:"agentsPaused"`
	ArchiveBytes  int64      `json:"archiveBytes"`
	LastActiveAt  *time.Time `json:"lastActiveAt,omitempty"`
	ActiveSeconds int64      `json:"activeSeconds"`
}

// EnvStatusView is GET /v1/environments/:env/browser.
type EnvStatusView struct {
	Entitlement Entitlement              `json:"entitlement"`
	Settings    model.EnvBrowserSettings `json:"settings"`
	Profile     *ProfileView             `json:"profile,omitempty"`
	CanOpen     bool                     `json:"canOpen"`
	CanManage   bool                     `json:"canManage"`
	CanReset    bool                     `json:"canReset"`
}

// UpdateSettingsInput is PUT /v1/environments/:env/browser.
type UpdateSettingsInput struct {
	Enabled            *bool     `json:"enabled"`
	Mode               *string   `json:"mode"`
	SharedViewerAccess *string   `json:"sharedViewerAccess"`
	PolicyMode         *string   `json:"policyMode"`
	PolicyDomains      *[]string `json:"policyDomains"`
}

// OpenResult is POST /v1/environments/:env/browser/open.
type OpenResult struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expiresAt"`
	ProfileID string    `json:"profileId"`
}

// AdminWorkerView describes one worker server in the browser pool with live health.
type AdminWorkerView struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Region         string    `json:"region"`
	ControlURL     string    `json:"controlUrl"`
	ViewerURL      string    `json:"viewerUrl"`
	MaxSessions    int       `json:"maxSessions"`
	Enabled        bool      `json:"enabled"`
	Draining       bool      `json:"draining"`
	FromEnv        bool      `json:"fromEnv"`
	Healthy        bool      `json:"healthy"`
	ActiveSessions int       `json:"activeSessions"`
	Error          string    `json:"error,omitempty"`
	CreatedAt      time.Time `json:"createdAt"`
}

// AdminSessionInfo enriches browserd.SessionInfo with the hosting worker name.
type AdminSessionInfo struct {
	browserd.SessionInfo
	WorkerID   string `json:"workerId"`
	WorkerName string `json:"workerName"`
}

// AdminOverview is GET /v1/admin/browsers.
type AdminOverview struct {
	WorkerConfigured bool                           `json:"workerConfigured"`
	WorkerHealthy    bool                           `json:"workerHealthy"`
	WorkerURL        string                         `json:"workerUrl,omitempty"`
	JWTPublicKey     string                         `json:"jwtPublicKey,omitempty"`
	Workers          []AdminWorkerView              `json:"workers"`
	ActiveSessions   []AdminSessionInfo             `json:"activeSessions"`
	Profiles         []store.AdminBrowserProfileRow `json:"profiles"`
}

// CreateWorkerInput is POST /v1/admin/browsers/workers.
type CreateWorkerInput struct {
	Name          string `json:"name"`
	Region        string `json:"region"`
	ControlURL    string `json:"controlUrl"`
	ViewerURL     string `json:"viewerUrl"`
	ControlSecret string `json:"controlSecret"`
	MaxSessions   int    `json:"maxSessions"`
}

// UpdateWorkerInput is PATCH /v1/admin/browsers/workers/:id.
type UpdateWorkerInput struct {
	Name          *string `json:"name"`
	Region        *string `json:"region"`
	ControlURL    *string `json:"controlUrl"`
	ViewerURL     *string `json:"viewerUrl"`
	ControlSecret *string `json:"controlSecret"`
	MaxSessions   *int    `json:"maxSessions"`
	Enabled       *bool   `json:"enabled"`
	Draining      *bool   `json:"draining"`
}

type resolvedWorker struct {
	ID          string
	Name        string
	Region      string
	ControlURL  string
	ViewerURL   string
	MaxSessions int
	Enabled     bool
	Draining    bool
	FromEnv     bool
	CreatedAt   time.Time
	Client      *Client
}

// Service coordinates browser profiles, encryption DEKs, quotas, multi-worker
// placement and cache invalidation.
type Service struct {
	cfg          *config.Config
	st           *store.Store
	rdb          *redis.Client
	vault        *vault.Vault
	client       *Client // optional env/test fallback worker
	onInvalidate func(ctx context.Context, envID string)
	now          func() time.Time

	poolMu      sync.Mutex
	poolChecked time.Time
	poolHasDB   bool
}

// New creates a browser Service. onInvalidate is called whenever gateway
// browser settings change so the gateway rebuilds its MCP tool list.
func New(cfg *config.Config, st *store.Store, rdb *redis.Client, v *vault.Vault, onInvalidate func(ctx context.Context, envID string)) *Service {
	var cl *Client
	if cfg.BrowserEnabled() {
		cl = NewClient(cfg.BrowserWorkerURL, cfg.BrowserControlSecret)
	}
	return &Service{
		cfg:          cfg,
		st:           st,
		rdb:          rdb,
		vault:        v,
		client:       cl,
		onInvalidate: onInvalidate,
		now:          time.Now,
	}
}

// Enabled reports whether at least one browser worker is configured (via DB pool or env).
func (s *Service) Enabled() bool {
	if s.client != nil && s.cfg.BrowserEnabled() {
		return true
	}
	if s.st == nil {
		return false
	}
	s.poolMu.Lock()
	if time.Since(s.poolChecked) < 10*time.Second {
		has := s.poolHasDB
		s.poolMu.Unlock()
		return has
	}
	s.poolMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	n, err := s.st.CountEnabledBrowserWorkers(ctx)
	has := err == nil && n > 0
	s.poolMu.Lock()
	s.poolHasDB = has
	s.poolChecked = time.Now()
	s.poolMu.Unlock()
	return has
}

func (s *Service) invalidateWorkerCache() {
	s.poolMu.Lock()
	s.poolChecked = time.Time{}
	s.poolMu.Unlock()
}

// SetClient overrides the fallback worker client (tests).
func (s *Service) SetClient(c *Client) { s.client = c }

func (s *Service) invalidateEnv(ctx context.Context, envID string) {
	if s.onInvalidate != nil {
		s.onInvalidate(ctx, envID)
	}
}

// workers returns every configured worker (DB pool + optional env fallback).
func (s *Service) workers(ctx context.Context) ([]resolvedWorker, error) {
	var out []resolvedWorker
	seenURL := map[string]bool{}
	if s.st != nil {
		rows, err := s.st.BrowserWorkers(ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			secret := ""
			if len(r.ControlSecretCiphertext) > 0 && s.vault != nil {
				plain, err := s.vault.OpenSystem("browser-worker:"+r.ID, r.ControlSecretCiphertext)
				if err != nil {
					slog.Warn("browser: failed to decrypt worker secret", "worker", r.ID, "err", err)
					continue
				}
				secret = string(plain)
				vault.Zero(plain)
			}
			ctrl := strings.TrimRight(r.ControlURL, "/")
			view := strings.TrimRight(r.ViewerURL, "/")
			seenURL[ctrl] = true
			out = append(out, resolvedWorker{
				ID:          r.ID,
				Name:        r.Name,
				Region:      r.Region,
				ControlURL:  ctrl,
				ViewerURL:   view,
				MaxSessions: r.MaxSessions,
				Enabled:     r.Enabled,
				Draining:    r.Draining,
				CreatedAt:   r.CreatedAt,
				Client:      NewClient(ctrl, secret),
			})
		}
	}
	if s.client != nil && s.cfg.BrowserEnabled() {
		ctrl := strings.TrimRight(s.cfg.BrowserWorkerURL, "/")
		if !seenURL[ctrl] {
			out = append(out, resolvedWorker{
				ID:          "env-default",
				Name:        "default (env)",
				Region:      "eu",
				ControlURL:  ctrl,
				ViewerURL:   strings.TrimRight(s.cfg.BrowserViewerURL, "/"),
				MaxSessions: 32,
				Enabled:     true,
				FromEnv:     true,
				Client:      s.client,
			})
		}
	}
	return out, nil
}

func (s *Service) enabledWorkers(ctx context.Context) ([]resolvedWorker, error) {
	all, err := s.workers(ctx)
	if err != nil {
		return nil, err
	}
	var out []resolvedWorker
	for _, w := range all {
		if w.Enabled {
			out = append(out, w)
		}
	}
	return out, nil
}

// workerForProfile resolves the worker currently hosting prof (or nil if unassigned).
func (s *Service) workerForProfile(workers []resolvedWorker, prof *model.BrowserProfile) *resolvedWorker {
	if prof.WorkerID != nil && *prof.WorkerID != "" {
		for i := range workers {
			if workers[i].ID == *prof.WorkerID {
				return &workers[i]
			}
		}
	}
	if prof.WorkerURL != nil && *prof.WorkerURL != "" {
		want := strings.TrimRight(*prof.WorkerURL, "/")
		for i := range workers {
			if workers[i].ControlURL == want {
				return &workers[i]
			}
		}
	}
	return nil
}

// probeAll queries health and active sessions across all provided workers concurrently.
type workerProbe struct {
	worker   resolvedWorker
	healthy  bool
	sessions []browserd.SessionInfo
	errMsg   string
}

func (s *Service) probeAll(ctx context.Context, workers []resolvedWorker) []workerProbe {
	res := make([]workerProbe, len(workers))
	var wg sync.WaitGroup
	for i, w := range workers {
		wg.Add(1)
		go func(idx int, wk resolvedWorker) {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			ok, _, err := wk.Client.Health(pctx)
			if err != nil || !ok {
				msg := "unreachable"
				if err != nil {
					msg = err.Error()
				}
				res[idx] = workerProbe{worker: wk, healthy: false, errMsg: msg}
				return
			}
			list, err := wk.Client.ListSessions(pctx)
			if err != nil {
				res[idx] = workerProbe{worker: wk, healthy: true, errMsg: err.Error()}
				return
			}
			res[idx] = workerProbe{worker: wk, healthy: true, sessions: list}
		}(i, w)
	}
	wg.Wait()
	return res
}

// Entitlement returns the organization's effective isolated browser entitlement and monthly usage.
func (s *Service) Entitlement(ctx context.Context, org *model.Org) (Entitlement, error) {
	if s.cfg.SelfHosted {
		usedSec, _ := s.st.OrgBrowserMonthlySeconds(ctx, org.ID, s.now())
		return Entitlement{
			WorkerConfigured: s.Enabled(),
			Available:        true,
			IncludedInPlan:   true,
			AddonAvailable:   false,
			Currency:         "eur",
			SharedAllowed:    true,
			MonthlyMinutes:   -1,
			UsedMinutes:      int((usedSec + 59) / 60),
			MaxConcurrent:    32,
		}, nil
	}
	plan, err := s.st.Plan(ctx, org.PlanCode)
	if err != nil {
		return Entitlement{}, err
	}
	f := plan.FeatureSet()
	cur := org.BillingCurrency
	if cur == "" {
		cur = "eur"
	}
	addonActive := org.BrowserAddonStatus == model.BrowserAddonActive
	available := f.Browser || addonActive
	usedSec, err := s.st.OrgBrowserMonthlySeconds(ctx, org.ID, s.now())
	if err != nil {
		return Entitlement{}, err
	}
	return Entitlement{
		WorkerConfigured: s.Enabled(),
		Available:        available,
		IncludedInPlan:   f.Browser,
		AddonAvailable:   !f.Browser && plan.BrowserAddonCents > 0,
		AddonActive:      addonActive,
		AddonStatus:      org.BrowserAddonStatus,
		AddonPriceCents:  plan.BrowserAddonCents,
		AddonPeriodEnd:   org.BrowserAddonPeriodEnd,
		AddonCancelAt:    org.BrowserAddonCancelAt,
		Currency:         cur,
		SharedAllowed:    f.BrowserShared,
		MonthlyMinutes:   plan.BrowserMinutesMonthly,
		UsedMinutes:      int((usedSec + 59) / 60),
		MaxConcurrent:    plan.BrowserMaxConcurrent,
	}, nil
}

// EnvStatus returns the browser configuration, entitlement and caller's profile on env.
func (s *Service) EnvStatus(ctx context.Context, org *model.Org, env *model.Environment, user *model.User, role string) (*EnvStatusView, error) {
	ent, err := s.Entitlement(ctx, org)
	if err != nil {
		return nil, err
	}
	cfg, err := s.st.EnvBrowserSettings(ctx, env.ID)
	if err != nil {
		return nil, err
	}
	isAdmin := role == model.RoleOwner || role == model.RoleAdmin
	canOpen := ent.WorkerConfigured && ent.Available && cfg.Enabled &&
		(cfg.Mode == model.BrowserModePersonal || isAdmin || cfg.SharedViewerAccess == model.BrowserAccessMembers)

	var targetUser *string
	if cfg.Mode == model.BrowserModePersonal {
		uid := user.ID
		targetUser = &uid
	}
	var pv *ProfileView
	if prof, err := s.st.BrowserProfileByEnvUser(ctx, env.ID, targetUser); err == nil {
		pv = &ProfileView{
			ID:           prof.ID,
			Mode:         prof.Mode,
			Status:       "idle",
			ArchiveBytes: prof.ArchiveBytes,
			LastActiveAt: prof.LastActiveAt,
		}
		if live := s.findLiveSession(ctx, prof); live != nil {
			pv.Status = "running"
			pv.HumanActive = live.HumanActive
			pv.AgentsPaused = live.AgentsPaused
			pv.ActiveSeconds = live.ActiveSeconds
			pv.LastActiveAt = &live.LastActiveAt
		}
	}
	return &EnvStatusView{
		Entitlement: ent,
		Settings:    *cfg,
		Profile:     pv,
		CanOpen:     canOpen,
		CanManage:   isAdmin,
		CanReset:    cfg.Mode == model.BrowserModePersonal || isAdmin,
	}, nil
}

func (s *Service) findLiveSession(ctx context.Context, prof *model.BrowserProfile) *browserd.SessionInfo {
	workers, err := s.enabledWorkers(ctx)
	if err != nil || len(workers) == 0 {
		return nil
	}
	// Check assigned worker first if known.
	if w := s.workerForProfile(workers, prof); w != nil {
		pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		list, err := w.Client.ListSessions(pctx)
		cancel()
		if err == nil {
			for i := range list {
				if list[i].ProfileID == prof.ID {
					return &list[i]
				}
			}
			return nil
		}
	}
	// Fallback: check remaining workers.
	probes := s.probeAll(ctx, workers)
	for _, p := range probes {
		for i := range p.sessions {
			if p.sessions[i].ProfileID == prof.ID {
				return &p.sessions[i]
			}
		}
	}
	return nil
}

// UpdateEnvSettings updates the gateway's isolated browser configuration.
func (s *Service) UpdateEnvSettings(ctx context.Context, org *model.Org, env *model.Environment, actor *model.User, in UpdateSettingsInput, ip string) (*model.EnvBrowserSettings, error) {
	ent, err := s.Entitlement(ctx, org)
	if err != nil {
		return nil, err
	}
	cur, err := s.st.EnvBrowserSettings(ctx, env.ID)
	if err != nil {
		return nil, err
	}
	next := *cur
	if in.Enabled != nil {
		if *in.Enabled && !ent.Available {
			return nil, service.Fail(402, "browser_not_in_plan", "Isolated browsers require the Pro Browser add-on or a Team plan.")
		}
		if *in.Enabled && !s.Enabled() {
			return nil, service.Fail(503, "browser_unavailable", "Isolated browser workers are not configured on this deployment yet.")
		}
		next.Enabled = *in.Enabled
	}
	if in.Mode != nil {
		mode := strings.ToLower(strings.TrimSpace(*in.Mode))
		if mode != model.BrowserModePersonal && mode != model.BrowserModeShared {
			return nil, service.FieldError("mode", "Choose personal or shared.")
		}
		if mode == model.BrowserModeShared && !ent.SharedAllowed {
			return nil, service.Fail(402, "shared_browser_team_only", "Shared team browsers are available on the Team and Enterprise plans.")
		}
		next.Mode = mode
	}
	if in.SharedViewerAccess != nil {
		acc := strings.ToLower(strings.TrimSpace(*in.SharedViewerAccess))
		if acc != model.BrowserAccessAdmins && acc != model.BrowserAccessMembers {
			return nil, service.FieldError("sharedViewerAccess", "Choose admins or members.")
		}
		next.SharedViewerAccess = acc
	}
	pol := browserd.DomainPolicy{Mode: browserd.PolicyMode(next.PolicyMode), Domains: next.PolicyDomains}
	if in.PolicyMode != nil {
		pol.Mode = browserd.PolicyMode(strings.ToLower(strings.TrimSpace(*in.PolicyMode)))
	}
	if in.PolicyDomains != nil {
		pol.Domains = *in.PolicyDomains
	}
	norm, err := pol.Normalize()
	if err != nil {
		return nil, service.FieldError("policyMode", err.Error())
	}
	next.PolicyMode = string(norm.Mode)
	next.PolicyDomains = norm.Domains

	saved, err := s.st.UpsertEnvBrowserSettings(ctx, next)
	if err != nil {
		return nil, err
	}
	// Push live policy update (or hibernate if disabled) to active profiles on their hosting workers.
	if workers, err := s.workers(ctx); err == nil && len(workers) > 0 {
		if profiles, err := s.st.BrowserProfilesByEnv(ctx, env.ID); err == nil {
			for i := range profiles {
				p := &profiles[i]
				w := s.workerForProfile(workers, p)
				if w == nil && len(workers) == 1 {
					w = &workers[0]
				}
				if w == nil {
					continue
				}
				if !saved.Enabled {
					_, _ = w.Client.Hibernate(ctx, p.ID)
				} else {
					_ = w.Client.UpdatePolicy(ctx, p.ID, norm)
				}
			}
		}
	}
	s.invalidateEnv(ctx, env.ID)
	s.st.Audit(ctx, org.ID, &actor.ID, "browser.settings", "environment", env.ID, map[string]any{
		"enabled": saved.Enabled, "mode": saved.Mode, "policyMode": saved.PolicyMode, "domains": len(saved.PolicyDomains),
	}, ip)
	return saved, nil
}

// ensureProfile loads or creates the profile row (wrapping a fresh 32-byte DEK via vault).
func (s *Service) ensureProfile(ctx context.Context, org *model.Org, env *model.Environment, mode string, userID *string) (*model.BrowserProfile, error) {
	if prof, err := s.st.BrowserProfileByEnvUser(ctx, env.ID, userID); err == nil {
		return prof, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	id := ids.NewString()
	wrapped, ver, err := s.vault.NewDEK("browser:" + id)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte("exo-browser:" + org.ID + ":" + id))
	// Dedicated browser-profiles/ prefix inside the configured S3-compatible bucket.
	storageKey := "browser-profiles/" + hex.EncodeToString(sum[:]) + ".enc"
	return s.st.CreateBrowserProfile(ctx, model.BrowserProfile{
		ID:            id,
		OrgID:         org.ID,
		EnvID:         env.ID,
		UserID:        userID,
		Mode:          mode,
		StorageKey:    storageKey,
		DEKCiphertext: wrapped,
		DEKKeyVersion: ver,
		Status:        "idle",
	})
}

func (s *Service) wakeProfile(ctx context.Context, org *model.Org, env *model.Environment, cfg *model.EnvBrowserSettings, prof *model.BrowserProfile, startedBy *string, label string) (*resolvedWorker, error) {
	workers, err := s.enabledWorkers(ctx)
	if err != nil {
		return nil, err
	}
	if len(workers) == 0 {
		return nil, service.Fail(503, "browser_unavailable", "Isolated browser workers are not configured on this deployment yet.")
	}
	ent, err := s.Entitlement(ctx, org)
	if err != nil {
		return nil, err
	}
	if !ent.Available {
		return nil, service.Fail(402, "browser_not_in_plan", "Isolated browsers require the Pro Browser add-on or a Team plan.")
	}
	if ent.MonthlyMinutes >= 0 && ent.UsedMinutes >= ent.MonthlyMinutes {
		return nil, service.Fail(429, "browser_quota_exceeded", fmt.Sprintf("Monthly browser allowance reached (%d / %d min).", ent.UsedMinutes, ent.MonthlyMinutes))
	}

	// Probe all enabled workers to find an existing live session, count org concurrency,
	// and pick the least-loaded healthy non-draining worker for placement.
	probes := s.probeAll(ctx, workers)
	liveSet := make(map[string]resolvedWorker)
	var chosen *resolvedWorker
	bestFree := -1
	for i := range probes {
		p := &probes[i]
		if !p.healthy {
			continue
		}
		for _, sess := range p.sessions {
			liveSet[sess.ProfileID] = p.worker
		}
		if p.worker.Draining {
			continue
		}
		free := p.worker.MaxSessions - len(p.sessions)
		if free > 0 && free > bestFree {
			bestFree = free
			w := p.worker
			chosen = &w
		}
	}

	// If already running on any healthy worker, reuse that worker directly.
	if existing, already := liveSet[prof.ID]; already {
		chosen = &existing
	} else {
		// Enforce org-wide concurrent session ceiling across the whole worker pool.
		if ent.MaxConcurrent > 0 {
			if orgProfs, err := s.st.BrowserProfilesByOrg(ctx, org.ID); err == nil {
				running := 0
				for _, op := range orgProfs {
					if _, ok := liveSet[op.ID]; ok {
						running++
					}
				}
				if running >= ent.MaxConcurrent {
					return nil, service.Fail(429, "browser_concurrent_limit", fmt.Sprintf("Your plan allows at most %d active browser session(s) at a time. Put another browser to sleep first.", ent.MaxConcurrent))
				}
			}
		}
	}
	if chosen == nil {
		return nil, service.Fail(503, "browser_capacity_full", "No healthy browser worker currently has free capacity. Try again shortly or add a worker server.")
	}

	dek, err := s.vault.UnwrapDEK("browser:"+prof.ID, prof.DEKCiphertext, prof.DEKKeyVersion)
	if err != nil {
		return nil, err
	}
	defer vault.Zero(dek)

	pol := browserd.DomainPolicy{Mode: browserd.PolicyMode(cfg.PolicyMode), Domains: cfg.PolicyDomains}
	if _, err := chosen.Client.Wake(ctx, prof.ID, prof.StorageKey, dek, pol, label); err != nil {
		return nil, mapWorkerErr(err)
	}
	var wid *string
	if !chosen.FromEnv {
		id := chosen.ID
		wid = &id
	}
	wurl := chosen.ControlURL
	prof.WorkerID = wid
	prof.WorkerURL = &wurl
	_ = s.st.UpdateBrowserProfileState(ctx, prof.ID, "running", wid, &wurl, nil, true)
	_ = s.st.StartBrowserSession(ctx, prof.ID, org.ID, env.ID, startedBy)
	return chosen, nil
}

// OpenViewer wakes the caller's isolated browser and mints a single-use 5-min Ed25519 JWT link.
func (s *Service) OpenViewer(ctx context.Context, org *model.Org, env *model.Environment, user *model.User, role, ip string) (*OpenResult, error) {
	if !s.Enabled() || s.cfg.BrowserSessionKey == nil {
		return nil, service.Fail(503, "browser_unavailable", "Isolated browser viewer is not configured on this deployment yet.")
	}
	cfg, err := s.st.EnvBrowserSettings(ctx, env.ID)
	if err != nil {
		return nil, err
	}
	if !cfg.Enabled {
		return nil, service.Fail(409, "browser_disabled", "Enable the isolated browser on this gateway first.")
	}
	isAdmin := role == model.RoleOwner || role == model.RoleAdmin
	if cfg.Mode == model.BrowserModeShared && !isAdmin && cfg.SharedViewerAccess != model.BrowserAccessMembers {
		return nil, service.Fail(403, "forbidden", "Only organization admins can open the shared browser.")
	}
	var targetUser *string
	label := env.Name + " · Shared"
	if cfg.Mode == model.BrowserModePersonal {
		uid := user.ID
		targetUser = &uid
		label = env.Name + " · Personal"
	}
	prof, err := s.ensureProfile(ctx, org, env, cfg.Mode, targetUser)
	if err != nil {
		return nil, err
	}
	wk, err := s.wakeProfile(ctx, org, env, cfg, prof, &user.ID, label)
	if err != nil {
		return nil, err
	}
	viewerBase := strings.TrimRight(wk.ViewerURL, "/")
	if viewerBase == "" {
		viewerBase = strings.TrimRight(s.cfg.BrowserViewerURL, "/")
	}
	if viewerBase == "" {
		return nil, service.Fail(503, "browser_unavailable", "Browser viewer URL is not configured on the assigned worker.")
	}
	now := s.now()
	exp := now.Add(browserd.ViewerTokenTTL)
	tok, err := browserd.SignViewerToken(s.cfg.BrowserSessionKey, browserd.ViewerClaims{
		Sub:      user.ID,
		Org:      org.ID,
		Env:      env.ID,
		Profile:  prof.ID,
		Label:    label,
		CanReset: cfg.Mode == model.BrowserModePersonal || isAdmin,
		Iat:      now.Unix(),
		Exp:      exp.Unix(),
		Jti:      hex.EncodeToString(ids.RandomBytes(16)),
	})
	if err != nil {
		return nil, err
	}
	s.st.Audit(ctx, org.ID, &user.ID, "browser.open", "environment", env.ID, map[string]any{"profile": prof.ID, "mode": cfg.Mode, "worker": wk.Name}, ip)
	return &OpenResult{
		URL:       viewerBase + "/s/" + prof.ID + "?t=" + tok,
		ExpiresAt: exp,
		ProfileID: prof.ID,
	}, nil
}

// HibernateProfile saves and sleeps the caller's browser profile on env.
func (s *Service) HibernateProfile(ctx context.Context, org *model.Org, env *model.Environment, user *model.User, role, ip string) (*browserd.HibernateResult, error) {
	prof, err := s.resolveCallerProfile(ctx, env, user, role, false)
	if err != nil {
		return nil, err
	}
	res, err := s.hibernateByID(ctx, prof, "user_stop")
	if err != nil {
		return nil, err
	}
	s.st.Audit(ctx, org.ID, &user.ID, "browser.hibernate", "environment", env.ID, map[string]any{"profile": prof.ID}, ip)
	return res, nil
}

// ResetProfile kills any active container and deletes the encrypted profile archive.
func (s *Service) ResetProfile(ctx context.Context, org *model.Org, env *model.Environment, user *model.User, role, ip string) error {
	prof, err := s.resolveCallerProfile(ctx, env, user, role, true)
	if err != nil {
		return err
	}
	if err := s.resetByID(ctx, prof, "reset"); err != nil {
		return err
	}
	s.st.Audit(ctx, org.ID, &user.ID, "browser.reset", "environment", env.ID, map[string]any{"profile": prof.ID}, ip)
	return nil
}

func (s *Service) resolveCallerProfile(ctx context.Context, env *model.Environment, user *model.User, role string, adminOnlyShared bool) (*model.BrowserProfile, error) {
	cfg, err := s.st.EnvBrowserSettings(ctx, env.ID)
	if err != nil {
		return nil, err
	}
	isAdmin := role == model.RoleOwner || role == model.RoleAdmin
	var targetUser *string
	if cfg.Mode == model.BrowserModePersonal {
		uid := user.ID
		targetUser = &uid
	} else if !isAdmin && (adminOnlyShared || cfg.SharedViewerAccess != model.BrowserAccessMembers) {
		return nil, service.Fail(403, "forbidden", "Only organization admins can manage the shared browser.")
	}
	prof, err := s.st.BrowserProfileByEnvUser(ctx, env.ID, targetUser)
	if errors.Is(err, store.ErrNotFound) {
		return nil, service.Fail(404, "not_found", "No browser session exists on this gateway yet.")
	}
	return prof, err
}

func (s *Service) hibernateByID(ctx context.Context, prof *model.BrowserProfile, reason string) (*browserd.HibernateResult, error) {
	var res browserd.HibernateResult
	workers, _ := s.workers(ctx)
	target := s.workerForProfile(workers, prof)
	if target == nil && len(workers) == 1 {
		target = &workers[0]
	}
	if target != nil {
		r, err := target.Client.Hibernate(ctx, prof.ID)
		if err != nil {
			var we *WorkerError
			if !errors.As(err, &we) || we.Status != 404 {
				return nil, mapWorkerErr(err)
			}
		} else {
			res = r
		}
	} else if len(workers) > 1 {
		for _, w := range workers {
			if r, err := w.Client.Hibernate(ctx, prof.ID); err == nil {
				res = r
				break
			}
		}
	}
	sz := res.ArchiveBytes
	_ = s.st.UpdateBrowserProfileState(ctx, prof.ID, "idle", nil, nil, &sz, false)
	_ = s.st.CloseBrowserSession(ctx, prof.ID, int(res.ActiveSeconds), reason)
	return &res, nil
}

func (s *Service) resetByID(ctx context.Context, prof *model.BrowserProfile, reason string) error {
	workers, _ := s.workers(ctx)
	target := s.workerForProfile(workers, prof)
	if target == nil {
		// Profile is idle (unassigned): pick any healthy worker to delete the shared S3 archive.
		for i := range workers {
			if workers[i].Enabled {
				target = &workers[i]
				break
			}
		}
		if target == nil && len(workers) > 0 {
			target = &workers[0]
		}
	}
	if target != nil {
		if err := target.Client.Reset(ctx, prof.ID, prof.StorageKey); err != nil {
			return mapWorkerErr(err)
		}
	}
	zero := int64(0)
	_ = s.st.UpdateBrowserProfileState(ctx, prof.ID, "idle", nil, nil, &zero, false)
	_ = s.st.CloseBrowserSession(ctx, prof.ID, 1, reason)
	return nil
}

// ExecTool runs one semantic MCP browser tool from exorails-gateway.
// Automatically wakes the caller's profile on demand if idle.
func (s *Service) ExecTool(ctx context.Context, org *model.Org, env *model.Environment, userID *string, tool string, args map[string]any) (browserd.ExecResult, error) {
	if !s.Enabled() {
		return browserd.ExecResult{}, service.Fail(503, "browser_unavailable", "Isolated browser workers are not configured.")
	}
	cfg, err := s.st.EnvBrowserSettings(ctx, env.ID)
	if err != nil {
		return browserd.ExecResult{}, err
	}
	if !cfg.Enabled {
		return browserd.ExecResult{}, service.Fail(409, "browser_disabled", "Isolated browser is disabled on this gateway.")
	}
	var targetUser *string
	label := env.Name + " · Shared"
	if cfg.Mode == model.BrowserModePersonal {
		if userID == nil || *userID == "" {
			return browserd.ExecResult{}, service.Fail(403, "personal_key_required", "Personal browser mode requires a personal gateway URL (not an anonymous key).")
		}
		targetUser = userID
		label = env.Name + " · Personal"
	}
	prof, err := s.ensureProfile(ctx, org, env, cfg.Mode, targetUser)
	if err != nil {
		return browserd.ExecResult{}, err
	}

	workers, err := s.enabledWorkers(ctx)
	if err != nil {
		return browserd.ExecResult{}, err
	}
	var res browserd.ExecResult
	needWake := true
	if w := s.workerForProfile(workers, prof); w != nil {
		r, err := w.Client.Exec(ctx, prof.ID, browserd.ExecRequest{Tool: tool, Args: args})
		if err == nil {
			res = r
			needWake = false
		} else {
			var we *WorkerError
			if !errors.As(err, &we) || we.Status != 404 {
				return browserd.ExecResult{}, mapWorkerErr(err)
			}
		}
	}
	if needWake {
		wk, werr := s.wakeProfile(ctx, org, env, cfg, prof, userID, label)
		if werr != nil {
			return browserd.ExecResult{}, werr
		}
		r, err := wk.Client.Exec(ctx, prof.ID, browserd.ExecRequest{Tool: tool, Args: args})
		if err != nil {
			return browserd.ExecResult{}, mapWorkerErr(err)
		}
		res = r
	}
	if res.NeedsHuman {
		consoleURL := strings.TrimRight(s.cfg.PublicAppURL, "/") + "/gateways/" + env.Slug + "/browser"
		res.Text = strings.TrimSpace(res.Text) + "\nOpen the isolated browser in Exorails to complete this step: " + consoleURL
	}
	return res, nil
}

// RevokeMember immediately kills active personal browsers and wipes encrypted
// archives for a member leaving an organization.
func (s *Service) RevokeMember(ctx context.Context, orgID, userID string) {
	profiles, err := s.st.BrowserProfilesByOrgUser(ctx, orgID, userID)
	if err != nil {
		slog.Warn("browser: revoke member list failed", "org", orgID, "user", userID, "err", err)
		return
	}
	for i := range profiles {
		p := &profiles[i]
		if err := s.resetByID(ctx, p, "revoked"); err != nil {
			slog.Warn("browser: revoke member reset failed", "profile", p.ID, "err", err)
		}
		_ = s.st.DeleteBrowserProfile(ctx, p.ID)
	}
}

// RevokeEnv immediately kills and wipes every browser profile belonging to a deleted gateway.
func (s *Service) RevokeEnv(ctx context.Context, envID string) {
	profiles, err := s.st.BrowserProfilesByEnv(ctx, envID)
	if err != nil {
		slog.Warn("browser: revoke env list failed", "env", envID, "err", err)
		return
	}
	for i := range profiles {
		p := &profiles[i]
		if err := s.resetByID(ctx, p, "revoked"); err != nil {
			slog.Warn("browser: revoke env reset failed", "profile", p.ID, "err", err)
		}
	}
}

// JWTPublicKeyBase64 returns the base64 Ed25519 public key corresponding to
// BROWSER_SESSION_PRIVATE_KEY so staff can configure new browserd workers.
func (s *Service) JWTPublicKeyBase64() string {
	if s.cfg.BrowserSessionKey == nil {
		return ""
	}
	pub := s.cfg.BrowserSessionKey.Public().(ed25519.PublicKey)
	return base64.StdEncoding.EncodeToString(pub)
}

// AdminOverview returns worker pool health, aggregated active sessions and all profiles for staff.
func (s *Service) AdminOverview(ctx context.Context) (*AdminOverview, error) {
	profiles, err := s.st.AdminBrowserProfiles(ctx, 200)
	if err != nil {
		return nil, err
	}
	workers, err := s.workers(ctx)
	if err != nil {
		return nil, err
	}
	probes := s.probeAll(ctx, workers)

	out := &AdminOverview{
		WorkerConfigured: len(workers) > 0,
		JWTPublicKey:     s.JWTPublicKeyBase64(),
		Workers:          make([]AdminWorkerView, 0, len(probes)),
		ActiveSessions:   []AdminSessionInfo{},
		Profiles:         profiles,
	}
	for _, p := range probes {
		if p.worker.Enabled && out.WorkerURL == "" {
			out.WorkerURL = p.worker.ControlURL
		}
		if p.worker.Enabled && p.healthy {
			out.WorkerHealthy = true
		}
		out.Workers = append(out.Workers, AdminWorkerView{
			ID:             p.worker.ID,
			Name:           p.worker.Name,
			Region:         p.worker.Region,
			ControlURL:     p.worker.ControlURL,
			ViewerURL:      p.worker.ViewerURL,
			MaxSessions:    p.worker.MaxSessions,
			Enabled:        p.worker.Enabled,
			Draining:       p.worker.Draining,
			FromEnv:        p.worker.FromEnv,
			Healthy:        p.healthy,
			ActiveSessions: len(p.sessions),
			Error:          p.errMsg,
			CreatedAt:      p.worker.CreatedAt,
		})
		for _, sess := range p.sessions {
			out.ActiveSessions = append(out.ActiveSessions, AdminSessionInfo{
				SessionInfo: sess,
				WorkerID:    p.worker.ID,
				WorkerName:  p.worker.Name,
			})
		}
	}
	return out, nil
}

func validateWorkerURL(field, raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", service.FieldError(field, "URL is required.")
	}
	u, err := url.ParseRequestURI(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", service.FieldError(field, "Enter a valid http:// or https:// URL.")
	}
	return raw, nil
}

// AdminCreateWorker registers a new browserd worker node in the pool.
func (s *Service) AdminCreateWorker(ctx context.Context, in CreateWorkerInput) (*AdminWorkerView, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, service.FieldError("name", "Give this worker server a name.")
	}
	ctrlURL, err := validateWorkerURL("controlUrl", in.ControlURL)
	if err != nil {
		return nil, err
	}
	viewerURL, err := validateWorkerURL("viewerUrl", in.ViewerURL)
	if err != nil {
		return nil, err
	}
	secret := strings.TrimSpace(in.ControlSecret)
	if len(secret) < 16 {
		return nil, service.FieldError("controlSecret", "Control secret must be at least 16 characters.")
	}
	region := strings.ToLower(strings.TrimSpace(in.Region))
	if region == "" {
		region = "eu"
	}
	maxSess := in.MaxSessions
	if maxSess <= 0 {
		maxSess = 16
	}
	if maxSess > 256 {
		return nil, service.FieldError("maxSessions", "Max sessions must be between 1 and 256.")
	}

	id := ids.NewString()
	secBytes := []byte(secret)
	sealed, err := s.vault.SealSystem("browser-worker:"+id, secBytes)
	vault.Zero(secBytes)
	if err != nil {
		return nil, err
	}
	row, err := s.st.CreateBrowserWorker(ctx, model.BrowserWorker{
		ID:                      id,
		Name:                    name,
		Region:                  region,
		ControlURL:              ctrlURL,
		ViewerURL:               viewerURL,
		ControlSecretCiphertext: sealed,
		MaxSessions:             maxSess,
		Enabled:                 true,
		Draining:                false,
	})
	if err != nil {
		if strings.Contains(err.Error(), "unique") || strings.Contains(err.Error(), "duplicate") {
			return nil, service.FieldError("controlUrl", "A worker with this control URL already exists.")
		}
		return nil, err
	}
	s.invalidateWorkerCache()

	// Probe live health immediately so the admin sees instant confirmation.
	pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	ok, active, perr := NewClient(ctrlURL, secret).Health(pctx)
	cancel()
	errMsg := ""
	if perr != nil {
		errMsg = perr.Error()
	}
	return &AdminWorkerView{
		ID:             row.ID,
		Name:           row.Name,
		Region:         row.Region,
		ControlURL:     row.ControlURL,
		ViewerURL:      row.ViewerURL,
		MaxSessions:    row.MaxSessions,
		Enabled:        row.Enabled,
		Draining:       row.Draining,
		Healthy:        ok,
		ActiveSessions: active,
		Error:          errMsg,
		CreatedAt:      row.CreatedAt,
	}, nil
}

// AdminUpdateWorker updates a registered worker's settings, drain/enabled flags, or secret.
func (s *Service) AdminUpdateWorker(ctx context.Context, id string, in UpdateWorkerInput) (*model.BrowserWorker, error) {
	if !ids.Valid(id) {
		return nil, service.Fail(404, "not_found", "Browser worker not found.")
	}
	cur, err := s.st.BrowserWorkerByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, service.Fail(404, "not_found", "Browser worker not found.")
	}
	if err != nil {
		return nil, err
	}
	next := *cur
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if n == "" {
			return nil, service.FieldError("name", "Name cannot be empty.")
		}
		next.Name = n
	}
	if in.Region != nil {
		r := strings.ToLower(strings.TrimSpace(*in.Region))
		if r != "" {
			next.Region = r
		}
	}
	if in.ControlURL != nil {
		u, err := validateWorkerURL("controlUrl", *in.ControlURL)
		if err != nil {
			return nil, err
		}
		next.ControlURL = u
	}
	if in.ViewerURL != nil {
		u, err := validateWorkerURL("viewerUrl", *in.ViewerURL)
		if err != nil {
			return nil, err
		}
		next.ViewerURL = u
	}
	if in.ControlSecret != nil && strings.TrimSpace(*in.ControlSecret) != "" {
		sec := strings.TrimSpace(*in.ControlSecret)
		if len(sec) < 16 {
			return nil, service.FieldError("controlSecret", "Control secret must be at least 16 characters.")
		}
		b := []byte(sec)
		sealed, err := s.vault.SealSystem("browser-worker:"+cur.ID, b)
		vault.Zero(b)
		if err != nil {
			return nil, err
		}
		next.ControlSecretCiphertext = sealed
	}
	if in.MaxSessions != nil {
		if *in.MaxSessions <= 0 || *in.MaxSessions > 256 {
			return nil, service.FieldError("maxSessions", "Max sessions must be between 1 and 256.")
		}
		next.MaxSessions = *in.MaxSessions
	}
	if in.Enabled != nil {
		next.Enabled = *in.Enabled
	}
	if in.Draining != nil {
		next.Draining = *in.Draining
	}
	saved, err := s.st.UpdateBrowserWorker(ctx, next)
	if err != nil {
		return nil, err
	}
	s.invalidateWorkerCache()
	return saved, nil
}

// AdminDeleteWorker removes a worker server from the pool.
func (s *Service) AdminDeleteWorker(ctx context.Context, id string) error {
	if id == "env-default" {
		return service.Fail(409, "env_worker", "This worker is defined by environment variables and cannot be deleted from the UI.")
	}
	if !ids.Valid(id) {
		return service.Fail(404, "not_found", "Browser worker not found.")
	}
	if err := s.st.DeleteBrowserWorker(ctx, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return service.Fail(404, "not_found", "Browser worker not found.")
		}
		return err
	}
	s.invalidateWorkerCache()
	return nil
}

// AdminHibernate hibernates any profile from staff back-office.
func (s *Service) AdminHibernate(ctx context.Context, profileID string) (*browserd.HibernateResult, error) {
	if !ids.Valid(profileID) {
		return nil, service.Fail(404, "not_found", "Browser profile not found.")
	}
	prof, err := s.st.BrowserProfileByID(ctx, profileID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, service.Fail(404, "not_found", "Browser profile not found.")
	}
	if err != nil {
		return nil, err
	}
	return s.hibernateByID(ctx, prof, "admin_stop")
}

// AdminReset destroys any profile and its encrypted archive from staff back-office.
func (s *Service) AdminReset(ctx context.Context, profileID string) error {
	if !ids.Valid(profileID) {
		return service.Fail(404, "not_found", "Browser profile not found.")
	}
	prof, err := s.st.BrowserProfileByID(ctx, profileID)
	if errors.Is(err, store.ErrNotFound) {
		return service.Fail(404, "not_found", "Browser profile not found.")
	}
	if err != nil {
		return err
	}
	return s.resetByID(ctx, prof, "admin_reset")
}

func mapWorkerErr(err error) error {
	var we *WorkerError
	if errors.As(err, &we) {
		code := we.Code
		if code == "" {
			code = "browser_worker_error"
		}
		return service.Fail(we.Status, code, we.Msg)
	}
	return service.Fail(502, "browser_worker_unreachable", "Could not reach the isolated browser worker.")
}
