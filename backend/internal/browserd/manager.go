package browserd

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Exorails/exorails/backend/internal/vault"
)

var (
	ErrSessionNotFound  = errors.New("browser session is not active")
	ErrHumanInControl   = errors.New("a human is currently controlling this browser; retry once they finish")
	ErrSessionCapacity  = errors.New("worker browser capacity reached")
	ErrProfileBusy      = errors.New("profile is starting or hibernating; retry shortly")
	ErrUnknownTool      = errors.New("unknown browser tool")
)

// WakeRequest starts or returns an active session for profileID.
type WakeRequest struct {
	ProfileID  string
	StorageKey string
	DEK        []byte // 32 bytes; Manager makes a private copy and zeroes it on hibernate
	Policy     DomainPolicy
	Label      string // display label for viewer toolbar (e.g. "Production · Personal")
}

// SessionInfo is the read-only status of an active browser session.
type SessionInfo struct {
	ProfileID     string       `json:"profileId"`
	Label         string       `json:"label,omitempty"`
	Status        string       `json:"status"`
	StartedAt     time.Time    `json:"startedAt"`
	LastActiveAt  time.Time    `json:"lastActiveAt"`
	ActiveSeconds int64        `json:"activeSeconds"`
	HumanActive   bool         `json:"humanActive"`
	AgentsPaused  bool         `json:"agentsPaused"`
	Policy        DomainPolicy `json:"policy"`
	VNCAddr       string       `json:"-"`
	VNCPass       string       `json:"-"`
}

// HibernateResult reports what hibernation saved and how long the session ran.
type HibernateResult struct {
	ProfileID     string `json:"profileId"`
	StorageKey    string `json:"storageKey"`
	ArchiveBytes  int64  `json:"archiveBytes"`
	ActiveSeconds int64  `json:"activeSeconds"`
}

// ExecRequest is one semantic tool call from exorails-gateway.
type ExecRequest struct {
	Tool string         `json:"tool"`
	Args map[string]any `json:"args,omitempty"`
}

// ExecResult is returned to exorails-gateway for one semantic tool call.
type ExecResult struct {
	OK          bool              `json:"ok"`
	NeedsHuman  bool              `json:"needsHuman,omitempty"`
	Text        string            `json:"text,omitempty"`
	Snapshot    *SnapshotResult   `json:"snapshot,omitempty"`
	Screenshot  *ScreenshotResult `json:"screenshot,omitempty"`
	Tabs        []TabInfo         `json:"tabs,omitempty"`
	CurrentURL  string            `json:"currentUrl,omitempty"`
	Title       string            `json:"title,omitempty"`
}

type activeSession struct {
	profileID    string
	storageKey   string
	label        string
	dek          []byte // zeroed on stop/hibernate
	profileDir   string
	policy       DomainPolicy
	inst         *Instance
	vncPass      string
	startedAt    time.Time
	lastActiveAt time.Time
	humanConns   int
	agentsPaused bool // explicit user toggle in viewer

	opMu sync.Mutex // serializes MCP operations & hibernation on this profile
}

// Manager coordinates active isolated browser sandboxes, idle hibernation,
// human-in-control locking and encrypted profile persistence.
type Manager struct {
	Runtime     Runtime
	Store       ProfileStore
	Proxy       *EgressProxy
	WorkDir     string        // base directory for ephemeral decrypted profiles
	IdleTimeout time.Duration // default 15m
	MaxSessions int           // default 32
	Now         func() time.Time

	mu       sync.Mutex
	sessions map[string]*activeSession
	starting map[string]bool
	proxyURL string
}

// NewManager creates a session Manager.
func NewManager(rt Runtime, st ProfileStore, proxy *EgressProxy, workDir string) *Manager {
	if workDir == "" {
		workDir = filepath.Join(os.TempDir(), "exorails-browserd")
	}
	return &Manager{
		Runtime:     rt,
		Store:       st,
		Proxy:       proxy,
		WorkDir:     workDir,
		IdleTimeout: 15 * time.Minute,
		MaxSessions: 32,
		Now:         time.Now,
		sessions:    map[string]*activeSession{},
		starting:    map[string]bool{},
	}
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// SetProxyURL sets the proxy URL passed to browser containers (e.g. "http://172.30.0.1:18080").
func (m *Manager) SetProxyURL(u string) {
	m.mu.Lock()
	m.proxyURL = u
	m.mu.Unlock()
}

// Wake ensures profileID has a running isolated browser sandbox, restoring its
// encrypted profile from Store when one exists.
func (m *Manager) Wake(ctx context.Context, req WakeRequest) (SessionInfo, error) {
	if req.ProfileID == "" {
		return SessionInfo{}, errors.New("profileId is required")
	}
	if len(req.DEK) != dekLen {
		return SessionInfo{}, ErrBadDEK
	}
	pol, err := req.Policy.Normalize()
	if err != nil {
		return SessionInfo{}, err
	}
	if req.StorageKey == "" {
		req.StorageKey = "profiles/" + req.ProfileID + ".enc"
	}

	m.mu.Lock()
	if s, ok := m.sessions[req.ProfileID]; ok {
		s.lastActiveAt = m.now()
		s.policy = pol
		if req.Label != "" {
			s.label = req.Label
		}
		if m.Proxy != nil {
			m.Proxy.UpdatePolicy(req.ProfileID, pol)
		}
		info := m.infoLocked(s)
		m.mu.Unlock()
		return info, nil
	}
	if m.starting[req.ProfileID] {
		m.mu.Unlock()
		return SessionInfo{}, ErrProfileBusy
	}
	if m.MaxSessions > 0 && len(m.sessions)+len(m.starting) >= m.MaxSessions {
		m.mu.Unlock()
		return SessionInfo{}, ErrSessionCapacity
	}
	m.starting[req.ProfileID] = true
	proxyURL := m.proxyURL
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		delete(m.starting, req.ProfileID)
		m.mu.Unlock()
	}()

	dekCopy := make([]byte, len(req.DEK))
	copy(dekCopy, req.DEK)
	failed := true
	defer func() {
		if failed {
			vault.Zero(dekCopy)
		}
	}()

	if err := os.MkdirAll(m.WorkDir, 0o700); err != nil {
		return SessionInfo{}, err
	}
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	profDir := filepath.Join(m.WorkDir, sanitizeName(req.ProfileID)+"-"+hex.EncodeToString(rnd[:]))
	if err := os.MkdirAll(profDir, 0o700); err != nil {
		return SessionInfo{}, err
	}
	defer func() {
		if failed {
			_ = os.RemoveAll(profDir)
		}
	}()

	// Restore encrypted profile if present; ignore ErrProfileNotFound (fresh browser).
	if m.Store != nil {
		blob, err := m.Store.Get(ctx, req.StorageKey)
		if err != nil && !errors.Is(err, ErrProfileNotFound) {
			return SessionInfo{}, fmt.Errorf("load profile archive: %w", err)
		}
		if err == nil && len(blob) > 0 {
			if err := DecryptAndUnpack(blob, profDir, req.ProfileID, dekCopy); err != nil {
				return SessionInfo{}, fmt.Errorf("decrypt profile archive: %w", err)
			}
		} else {
			if err := EnsureRestorePrefs(profDir); err != nil {
				return SessionInfo{}, err
			}
		}
	}

	var vncRnd [12]byte
	_, _ = rand.Read(vncRnd[:])
	vncPass := hex.EncodeToString(vncRnd[:])

	inst, err := m.Runtime.Start(ctx, StartSpec{
		ProfileID:  req.ProfileID,
		ProfileDir: profDir,
		ProxyURL:   proxyURL,
		VNCPass:    vncPass,
		Width:      1280,
		Height:     800,
	})
	if err != nil {
		return SessionInfo{}, err
	}

	if m.Proxy != nil {
		m.Proxy.Register(EgressSession{
			ProfileID:   req.ProfileID,
			ContainerIP: inst.ContainerIP,
			Policy:      pol,
		})
	}

	now := m.now()
	sess := &activeSession{
		profileID:    req.ProfileID,
		storageKey:   req.StorageKey,
		label:        req.Label,
		dek:          dekCopy,
		profileDir:   profDir,
		policy:       pol,
		inst:         inst,
		vncPass:      vncPass,
		startedAt:    now,
		lastActiveAt: now,
	}

	m.mu.Lock()
	m.sessions[req.ProfileID] = sess
	info := m.infoLocked(sess)
	m.mu.Unlock()
	failed = false
	slog.Info("browserd: session awake", "profile", req.ProfileID, "ip", inst.ContainerIP)
	return info, nil
}

// Get returns the status of an active session.
func (m *Manager) Get(profileID string) (SessionInfo, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[profileID]
	if !ok {
		return SessionInfo{}, false
	}
	return m.infoLocked(s), true
}

// List returns all currently active sessions.
func (m *Manager) List() []SessionInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]SessionInfo, 0, len(m.sessions))
	for _, s := range m.sessions {
		out = append(out, m.infoLocked(s))
	}
	return out
}

func (m *Manager) infoLocked(s *activeSession) SessionInfo {
	return SessionInfo{
		ProfileID:     s.profileID,
		Label:         s.label,
		Status:        "running",
		StartedAt:     s.startedAt,
		LastActiveAt:  s.lastActiveAt,
		ActiveSeconds: int64(m.now().Sub(s.startedAt).Seconds()),
		HumanActive:   s.humanConns > 0,
		AgentsPaused:  s.humanConns > 0 || s.agentsPaused,
		Policy:        s.policy,
		VNCAddr:       s.inst.VNCAddr,
		VNCPass:       s.vncPass,
	}
}

// UpdatePolicy updates an active session's allowlist/blacklist immediately.
func (m *Manager) UpdatePolicy(profileID string, pol DomainPolicy) error {
	norm, err := pol.Normalize()
	if err != nil {
		return err
	}
	m.mu.Lock()
	s, ok := m.sessions[profileID]
	if ok {
		s.policy = norm
	}
	m.mu.Unlock()
	if !ok {
		return ErrSessionNotFound
	}
	if m.Proxy != nil {
		m.Proxy.UpdatePolicy(profileID, norm)
	}
	return nil
}

// AcquireHuman marks a live noVNC viewer connection active on profileID,
// pausing MCP agents while the human interacts with the browser.
func (m *Manager) AcquireHuman(profileID string) (SessionInfo, error) {
	m.mu.Lock()
	s, ok := m.sessions[profileID]
	if !ok {
		m.mu.Unlock()
		return SessionInfo{}, ErrSessionNotFound
	}
	s.humanConns++
	s.lastActiveAt = m.now()
	info := m.infoLocked(s)
	m.mu.Unlock()
	if m.Proxy != nil {
		m.Proxy.SetHumanActive(profileID, true)
	}
	return info, nil
}

// ReleaseHuman decrements the live viewer count on profileID.
func (m *Manager) ReleaseHuman(profileID string) {
	m.mu.Lock()
	s, ok := m.sessions[profileID]
	stillActive := false
	if ok {
		if s.humanConns > 0 {
			s.humanConns--
		}
		s.lastActiveAt = m.now()
		stillActive = s.humanConns > 0
	}
	m.mu.Unlock()
	if ok && m.Proxy != nil {
		m.Proxy.SetHumanActive(profileID, stillActive)
	}
}

// SetAgentsPaused lets the user explicitly pause/resume MCP calls from the viewer bar.
func (m *Manager) SetAgentsPaused(profileID string, paused bool) (SessionInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[profileID]
	if !ok {
		return SessionInfo{}, ErrSessionNotFound
	}
	s.agentsPaused = paused
	s.lastActiveAt = m.now()
	return m.infoLocked(s), nil
}

// Touch refreshes the idle timer (e.g. on human mouse/key activity).
func (m *Manager) Touch(profileID string) {
	m.mu.Lock()
	if s, ok := m.sessions[profileID]; ok {
		s.lastActiveAt = m.now()
	}
	m.mu.Unlock()
}

// Exec executes one semantic MCP tool on profileID, refusing while a human
// controls the browser and serializing concurrent tool calls on the same profile.
func (m *Manager) Exec(ctx context.Context, profileID string, req ExecRequest) (ExecResult, error) {
	m.mu.Lock()
	s, ok := m.sessions[profileID]
	if !ok {
		m.mu.Unlock()
		return ExecResult{}, ErrSessionNotFound
	}
	if s.humanConns > 0 || s.agentsPaused {
		m.mu.Unlock()
		return ExecResult{}, ErrHumanInControl
	}
	pol := s.policy
	s.lastActiveAt = m.now()
	m.mu.Unlock()

	s.opMu.Lock()
	defer s.opMu.Unlock()

	// Re-check human lock after waiting on opMu.
	m.mu.Lock()
	if _, still := m.sessions[profileID]; !still {
		m.mu.Unlock()
		return ExecResult{}, ErrSessionNotFound
	}
	if s.humanConns > 0 || s.agentsPaused {
		m.mu.Unlock()
		return ExecResult{}, ErrHumanInControl
	}
	pol = s.policy
	s.lastActiveAt = m.now()
	m.mu.Unlock()

	drv := s.inst.Driver
	tool := strings.ToLower(strings.TrimSpace(req.Tool))
	args := req.Args

	switch tool {
	case "navigate", "browser_navigate":
		snap, err := drv.Navigate(ctx, strArg(args, "url"), pol)
		if err != nil {
			return ExecResult{}, err
		}
		return ExecResult{OK: true, Snapshot: &snap, CurrentURL: snap.URL, Title: snap.Title}, nil

	case "snapshot", "browser_snapshot":
		snap, err := drv.Snapshot(ctx, intArg(args, "maxBytes", MaxSnapshotBytes))
		if err != nil {
			return ExecResult{}, err
		}
		return ExecResult{OK: true, Snapshot: &snap, CurrentURL: snap.URL, Title: snap.Title}, nil

	case "click", "browser_click":
		msg, err := drv.Click(ctx, strArg(args, "ref"))
		if err != nil {
			return ExecResult{}, err
		}
		u, title, _ := drv.CurrentURL(ctx)
		return ExecResult{OK: true, Text: msg, CurrentURL: u, Title: title}, nil

	case "type", "browser_type":
		msg, err := drv.Type(ctx, strArg(args, "ref"), strArg(args, "text"), boolArg(args, "clear"), boolArg(args, "submit"))
		if err != nil {
			return ExecResult{}, err
		}
		u, title, _ := drv.CurrentURL(ctx)
		return ExecResult{OK: true, Text: msg, CurrentURL: u, Title: title}, nil

	case "select", "browser_select":
		chosen, err := drv.Select(ctx, strArg(args, "ref"), strArg(args, "value"))
		if err != nil {
			return ExecResult{}, err
		}
		return ExecResult{OK: true, Text: "selected " + chosen}, nil

	case "press", "browser_press":
		if err := drv.Press(ctx, strArg(args, "key")); err != nil {
			return ExecResult{}, err
		}
		return ExecResult{OK: true, Text: "pressed " + strArg(args, "key")}, nil

	case "scroll", "browser_scroll":
		if err := drv.Scroll(ctx, strArg(args, "direction"), intArg(args, "amount", 500)); err != nil {
			return ExecResult{}, err
		}
		return ExecResult{OK: true, Text: "scrolled"}, nil

	case "wait", "browser_wait":
		msg, err := drv.Wait(ctx, strArg(args, "text"), intArg(args, "ms", 0))
		if err != nil {
			return ExecResult{}, err
		}
		return ExecResult{OK: true, Text: msg}, nil

	case "screenshot", "browser_screenshot":
		shot, err := drv.Screenshot(ctx)
		if err != nil {
			return ExecResult{}, err
		}
		return ExecResult{OK: true, Screenshot: &shot, CurrentURL: shot.URL, Title: shot.Title}, nil

	case "tabs", "browser_tabs":
		tabs, err := drv.Tabs(ctx, strArg(args, "action"), strArg(args, "targetId"), strArg(args, "url"), pol)
		if err != nil {
			return ExecResult{}, err
		}
		return ExecResult{OK: true, Tabs: tabs}, nil

	case "back", "browser_back":
		if err := drv.Back(ctx); err != nil {
			return ExecResult{}, err
		}
		return ExecResult{OK: true, Text: "navigated back"}, nil

	case "forward", "browser_forward":
		if err := drv.Forward(ctx); err != nil {
			return ExecResult{}, err
		}
		return ExecResult{OK: true, Text: "navigated forward"}, nil

	case "request_human", "browser_request_human":
		reason := strArg(args, "reason")
		if reason == "" {
			reason = "Human sign-in, 2FA, or confirmation is required."
		}
		u, title, _ := drv.CurrentURL(ctx)
		return ExecResult{OK: true, NeedsHuman: true, Text: reason, CurrentURL: u, Title: title}, nil

	default:
		return ExecResult{}, fmt.Errorf("%w: %s", ErrUnknownTool, req.Tool)
	}
}

// Hibernate gracefully stops Chromium (flushing cookies and tabs), encrypts
// the session archive with the profile DEK, uploads it to Store, wipes the
// ephemeral local directory and zeroes the DEK in memory.
func (m *Manager) Hibernate(ctx context.Context, profileID string) (HibernateResult, error) {
	m.mu.Lock()
	s, ok := m.sessions[profileID]
	if !ok {
		m.mu.Unlock()
		return HibernateResult{}, ErrSessionNotFound
	}
	delete(m.sessions, profileID)
	m.mu.Unlock()

	s.opMu.Lock()
	defer s.opMu.Unlock()
	defer vault.Zero(s.dek)
	defer os.RemoveAll(s.profileDir)

	if m.Proxy != nil {
		m.Proxy.Unregister(profileID)
	}
	stopErr := m.Runtime.Stop(ctx, s.inst)

	activeSec := int64(m.now().Sub(s.startedAt).Seconds())
	if activeSec < 1 {
		activeSec = 1
	}

	var archiveSize int64
	if m.Store != nil {
		blob, err := PackAndEncrypt(s.profileDir, s.profileID, s.dek)
		if err != nil {
			return HibernateResult{}, fmt.Errorf("pack/encrypt profile: %w", err)
		}
		if err := m.Store.Put(ctx, s.storageKey, blob); err != nil {
			return HibernateResult{}, fmt.Errorf("store profile: %w", err)
		}
		archiveSize = int64(len(blob))
	}
	if stopErr != nil {
		slog.Warn("browserd: container stop warning during hibernate", "profile", profileID, "err", stopErr)
	}
	slog.Info("browserd: session hibernated", "profile", profileID, "bytes", archiveSize, "activeSec", activeSec)
	return HibernateResult{
		ProfileID:     profileID,
		StorageKey:    s.storageKey,
		ArchiveBytes:  archiveSize,
		ActiveSeconds: activeSec,
	}, nil
}

// Reset kills any active container for profileID without saving its state and
// deletes its encrypted archive from Store (full session/cookie wipe).
func (m *Manager) Reset(ctx context.Context, profileID, storageKey string) error {
	m.mu.Lock()
	s, ok := m.sessions[profileID]
	if ok {
		delete(m.sessions, profileID)
	}
	m.mu.Unlock()

	if ok {
		s.opMu.Lock()
		if storageKey == "" {
			storageKey = s.storageKey
		}
		if m.Proxy != nil {
			m.Proxy.Unregister(profileID)
		}
		_ = m.Runtime.Stop(ctx, s.inst)
		vault.Zero(s.dek)
		_ = os.RemoveAll(s.profileDir)
		s.opMu.Unlock()
	}
	if storageKey == "" {
		storageKey = "profiles/" + profileID + ".enc"
	}
	if m.Store != nil {
		if err := m.Store.Delete(ctx, storageKey); err != nil {
			return err
		}
	}
	slog.Info("browserd: session wiped", "profile", profileID)
	return nil
}

// ReapIdle hibernates every session idle longer than IdleTimeout.
func (m *Manager) ReapIdle(ctx context.Context) int {
	timeout := m.IdleTimeout
	if timeout <= 0 {
		timeout = 15 * time.Minute
	}
	now := m.now()
	var due []string
	m.mu.Lock()
	for id, s := range m.sessions {
		if s.humanConns == 0 && now.Sub(s.lastActiveAt) >= timeout {
			due = append(due, id)
		}
	}
	m.mu.Unlock()

	reaped := 0
	for _, id := range due {
		if _, err := m.Hibernate(ctx, id); err == nil {
			reaped++
		} else if !errors.Is(err, ErrSessionNotFound) {
			slog.Warn("browserd: idle hibernate failed", "profile", id, "err", err)
		}
	}
	return reaped
}

// Shutdown hibernates every active session cleanly on worker exit.
func (m *Manager) Shutdown(ctx context.Context) {
	m.mu.Lock()
	ids := make([]string, 0, len(m.sessions))
	for id := range m.sessions {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		if _, err := m.Hibernate(ctx, id); err != nil && !errors.Is(err, ErrSessionNotFound) {
			slog.Warn("browserd: shutdown hibernate failed", "profile", id, "err", err)
		}
	}
}

func strArg(m map[string]any, k string) string {
	if m == nil {
		return ""
	}
	v, _ := m[k].(string)
	return v
}

func boolArg(m map[string]any, k string) bool {
	if m == nil {
		return false
	}
	v, _ := m[k].(bool)
	return v
}

func intArg(m map[string]any, k string, def int) int {
	if m == nil {
		return def
	}
	switch x := m[k].(type) {
	case float64:
		return int(x)
	case int:
		return x
	case int64:
		return int(x)
	default:
		return def
	}
}
