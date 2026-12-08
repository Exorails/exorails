package browserd

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

//go:embed viewer_assets
var viewerAssetsFS embed.FS

const (
	viewerCookieName = "exo_browser_sess"
	viewerSessionTTL = 2 * time.Hour
)

type viewerCookieSession struct {
	ProfileID string
	UserID    string
	Label     string
	CanReset  bool
	ExpiresAt time.Time
}

func validProfileID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// ViewerServer serves the isolated live browser UI and noVNC WebSocket bridge
// on a dedicated origin (browser.exorails.net, never app.exorails.net).
type ViewerServer struct {
	Manager *Manager
	PubKey  ed25519.PublicKey
	Secure  bool // true in prod (HTTPS), false allowed in local tests
	Now     func() time.Time

	replay *replayGuard
	mu     sync.Mutex
	cookies map[string]viewerCookieSession
	mux    *http.ServeMux
}

// NewViewerServer builds the isolated viewer HTTP/WebSocket server.
func NewViewerServer(mgr *Manager, pub ed25519.PublicKey, secureCookie bool) *ViewerServer {
	v := &ViewerServer{
		Manager: mgr,
		PubKey:  pub,
		Secure:  secureCookie,
		Now:     time.Now,
		replay:  newReplayGuard(),
		cookies: map[string]viewerCookieSession{},
		mux:     http.NewServeMux(),
	}
	sub, _ := fs.Sub(viewerAssetsFS, "viewer_assets")
	v.mux.Handle("GET /assets/", http.StripPrefix("/assets/", http.FileServer(http.FS(sub))))
	v.mux.HandleFunc("GET /s/{id}", v.handlePage)
	v.mux.HandleFunc("GET /s/{id}/ws", v.handleWS)
	v.mux.HandleFunc("POST /s/{id}/control", v.handleControl)
	return v
}

func (v *ViewerServer) now() time.Time {
	if v.Now != nil {
		return v.Now()
	}
	return time.Now()
}

func (v *ViewerServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	v.mux.ServeHTTP(w, r)
}

func (v *ViewerServer) authCookie(r *http.Request, profileID string) (viewerCookieSession, bool) {
	c, err := r.Cookie(viewerCookieName)
	if err != nil || c.Value == "" {
		return viewerCookieSession{}, false
	}
	now := v.now()
	v.mu.Lock()
	defer v.mu.Unlock()
	for k, s := range v.cookies {
		if now.After(s.ExpiresAt) {
			delete(v.cookies, k)
		}
	}
	s, ok := v.cookies[c.Value]
	if !ok || s.ProfileID != profileID || now.After(s.ExpiresAt) {
		return viewerCookieSession{}, false
	}
	return s, true
}

func (v *ViewerServer) handlePage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validProfileID(id) {
		http.Error(w, "invalid browser profile", http.StatusBadRequest)
		return
	}
	if tok := r.URL.Query().Get("t"); tok != "" {
		claims, err := VerifyViewerToken(v.PubKey, tok, v.now())
		if err != nil || claims.Profile != id {
			http.Error(w, "invalid or expired browser link", http.StatusUnauthorized)
			return
		}
		if !v.replay.consume(claims.Jti, claims.Exp, v.now()) {
			http.Error(w, "this browser link was already used; open a new one from the console", http.StatusUnauthorized)
			return
		}
		var sid [24]byte
		_, _ = rand.Read(sid[:])
		token := hex.EncodeToString(sid[:])
		v.mu.Lock()
		v.cookies[token] = viewerCookieSession{
			ProfileID: claims.Profile,
			UserID:    claims.Sub,
			Label:     claims.Label,
			CanReset:  claims.CanReset,
			ExpiresAt: v.now().Add(viewerSessionTTL),
		}
		v.mu.Unlock()
		http.SetCookie(w, &http.Cookie{
			Name:     viewerCookieName,
			Value:    token,
			Path:     "/s/" + id,
			HttpOnly: true,
			Secure:   v.Secure,
			SameSite: http.SameSiteStrictMode,
			MaxAge:   int(viewerSessionTTL.Seconds()),
		})
		http.Redirect(w, r, "/s/"+id, http.StatusSeeOther)
		return
	}

	cs, ok := v.authCookie(r, id)
	if !ok {
		http.Error(w, "unauthorized — reopen this browser from the Exorails console", http.StatusUnauthorized)
		return
	}
	info, active := v.Manager.Get(id)
	if !active {
		http.Error(w, "browser session is sleeping — reopen it from the Exorails console", http.StatusGone)
		return
	}
	label := info.Label
	if label == "" {
		label = cs.Label
	}
	cfgJSON, _ := json.Marshal(map[string]any{
		"profileId":    id,
		"label":        label,
		"wsPath":       "/s/" + id + "/ws",
		"controlUrl":   "/s/" + id + "/control",
		"vncPass":      info.VNCPass,
		"agentsPaused": info.AgentsPaused,
		"canReset":     cs.CanReset,
	})
	rawHTML, err := viewerAssetsFS.ReadFile("viewer_assets/index.html")
	if err != nil {
		http.Error(w, "viewer template missing", http.StatusInternalServerError)
		return
	}
	var nonceBytes [16]byte
	_, _ = rand.Read(nonceBytes[:])
	nonce := hex.EncodeToString(nonceBytes[:])

	inject := "<script nonce=\"" + nonce + "\">window.__EXORAILS_BROWSER__=" + string(cfgJSON) + ";</script></head>"
	page := strings.Replace(string(rawHTML), "</head>", inject, 1)
	page = strings.Replace(page, `<script type="module">`, `<script type="module" nonce="`+nonce+`">`, 1)
	w.Header().Set("Content-Security-Policy",
		"default-src 'none'; script-src 'self' 'nonce-"+nonce+"'; style-src 'unsafe-inline'; connect-src 'self' wss: ws:; img-src 'self' data: blob:; font-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, page)
}

func (v *ViewerServer) handleControl(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validProfileID(id) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid browser profile"})
		return
	}
	if r.Header.Get("X-Requested-With") != "exorails-browser" {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "missing csrf header"})
		return
	}
	cs, ok := v.authCookie(r, id)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return
	}
	var body struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	switch body.Action {
	case "pause":
		info, err := v.Manager.SetAgentsPaused(id, true)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, info)
	case "resume":
		info, err := v.Manager.SetAgentsPaused(id, false)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, info)
	case "hibernate":
		res, err := v.Manager.Hibernate(r.Context(), id)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	case "reset":
		if !cs.CanReset {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "only admins can reset a shared browser"})
			return
		}
		if err := v.Manager.Reset(r.Context(), id, ""); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unknown action"})
	}
}

func (v *ViewerServer) handleWS(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validProfileID(id) {
		http.Error(w, "invalid browser profile", http.StatusBadRequest)
		return
	}
	if _, ok := v.authCookie(r, id); !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	info, err := v.Manager.AcquireHuman(id)
	if err != nil {
		http.Error(w, "session not active", http.StatusGone)
		return
	}
	defer v.Manager.ReleaseHuman(id)

	vncConn, err := net.DialTimeout("tcp", info.VNCAddr, 5*time.Second)
	if err != nil {
		http.Error(w, "could not reach browser display", http.StatusBadGateway)
		return
	}
	defer vncConn.Close()

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols: []string{"binary"},
	})
	if err != nil {
		slog.Warn("browserd: viewer websocket accept failed", "profile", id, "err", err)
		return
	}
	defer ws.Close(websocket.StatusNormalClosure, "")
	ws.SetReadLimit(16 * 1024 * 1024)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// Pump VNC TCP -> WebSocket binary frames
	go func() {
		defer cancel()
		buf := make([]byte, 32*1024)
		for {
			n, err := vncConn.Read(buf)
			if n > 0 {
				if werr := ws.Write(ctx, websocket.MessageBinary, buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()

	// Pump WebSocket binary frames -> VNC TCP
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				_ = vncConn.Close()
			}
			return
		}
		v.Manager.Touch(id)
		if _, err := vncConn.Write(data); err != nil {
			return
		}
	}
}
