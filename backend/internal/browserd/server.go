package browserd

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// ControlServer exposes the internal-only worker API used by exorails-api and
// exorails-gateway. It must never be exposed on the public Internet.
type ControlServer struct {
	Manager *Manager
	Secret  string
	mux     *http.ServeMux
}

// NewControlServer creates an authenticated internal control server.
func NewControlServer(mgr *Manager, secret string) *ControlServer {
	s := &ControlServer{Manager: mgr, Secret: secret, mux: http.NewServeMux()}
	s.mux.HandleFunc("GET /internal/health", s.handleHealth)
	s.mux.HandleFunc("GET /internal/sessions", s.handleList)
	s.mux.HandleFunc("POST /internal/sessions/{id}/wake", s.handleWake)
	s.mux.HandleFunc("POST /internal/sessions/{id}/exec", s.handleExec)
	s.mux.HandleFunc("POST /internal/sessions/{id}/policy", s.handlePolicy)
	s.mux.HandleFunc("POST /internal/sessions/{id}/hibernate", s.handleHibernate)
	s.mux.HandleFunc("DELETE /internal/sessions/{id}", s.handleReset)
	return s
}

func (s *ControlServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.Secret != "" {
		want := "Bearer " + s.Secret
		got := r.Header.Get("Authorization")
		if len(got) != len(want) || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}

func (s *ControlServer) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"sessions": len(s.Manager.List()),
	})
}

func (s *ControlServer) handleList(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"sessions": s.Manager.List()})
}

func (s *ControlServer) handleWake(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		StorageKey string       `json:"storageKey"`
		DEKBase64  string       `json:"dekBase64"`
		Policy     DomainPolicy `json:"policy"`
		Label      string       `json:"label"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	dek, err := base64.StdEncoding.DecodeString(body.DEKBase64)
	if err != nil || len(dek) != dekLen {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid dekBase64"})
		return
	}
	info, err := s.Manager.Wake(r.Context(), WakeRequest{
		ProfileID:  id,
		StorageKey: body.StorageKey,
		DEK:        dek,
		Policy:     body.Policy,
		Label:      body.Label,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *ControlServer) handleExec(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req ExecRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	res, err := s.Manager.Exec(r.Context(), id, req)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *ControlServer) handlePolicy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var pol DomainPolicy
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&pol); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	if err := s.Manager.UpdatePolicy(id, pol); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *ControlServer) handleHibernate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	res, err := s.Manager.Hibernate(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *ControlServer) handleReset(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	storageKey := r.URL.Query().Get("storageKey")
	if err := s.Manager.Reset(r.Context(), id, storageKey); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func writeErr(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	code := "internal_error"
	switch {
	case errors.Is(err, ErrSessionNotFound):
		status, code = http.StatusNotFound, "session_not_found"
	case errors.Is(err, ErrHumanInControl):
		status, code = http.StatusConflict, "human_in_control"
	case errors.Is(err, ErrProfileBusy):
		status, code = http.StatusConflict, "profile_busy"
	case errors.Is(err, ErrSessionCapacity):
		status, code = http.StatusServiceUnavailable, "capacity_reached"
	case errors.Is(err, ErrSchemeBlocked):
		status, code = http.StatusForbidden, "scheme_blocked"
	case errors.Is(err, ErrDomainBlocked):
		status, code = http.StatusForbidden, "domain_blocked"
	case errors.Is(err, ErrInvalidURL), errors.Is(err, ErrUnknownTool), errors.Is(err, ErrBadDEK):
		status, code = http.StatusBadRequest, "bad_request"
	case strings.Contains(strings.ToLower(err.Error()), "unknown ref"):
		status, code = http.StatusBadRequest, "unknown_ref"
	}
	writeJSON(w, status, map[string]any{"ok": false, "code": code, "error": err.Error()})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
