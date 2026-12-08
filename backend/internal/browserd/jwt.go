package browserd

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
)

const ViewerTokenTTL = 5 * time.Minute

// ViewerClaims are signed by exorails-api when a user clicks "Open browser".
type ViewerClaims struct {
	Sub      string `json:"sub"`     // user id
	Org      string `json:"org"`     // org id
	Env      string `json:"env"`     // gateway/env id
	Profile  string `json:"profile"` // browser profile id
	Label    string `json:"label,omitempty"`
	CanReset bool   `json:"cr,omitempty"` // true for personal owner or admin on shared browser
	Iat      int64  `json:"iat"`
	Exp      int64  `json:"exp"`
	Jti      string `json:"jti"` // single-use nonce
}

// SignViewerToken signs a short-lived Ed25519 token for opening the live viewer.
func SignViewerToken(priv ed25519.PrivateKey, c ViewerClaims) (string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", errors.New("invalid Ed25519 private key")
	}
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"EdDSA","typ":"JWT"}`))
	body, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	pl := base64.RawURLEncoding.EncodeToString(body)
	signing := hdr + "." + pl
	sig := base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, []byte(signing)))
	return signing + "." + sig, nil
}

// VerifyViewerToken verifies signature and expiration of a viewer JWT.
func VerifyViewerToken(pub ed25519.PublicKey, token string, now time.Time) (*ViewerClaims, error) {
	if len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("invalid Ed25519 public key")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("malformed token")
	}
	hdrRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("bad header encoding")
	}
	var hdr struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
	}
	if err := json.Unmarshal(hdrRaw, &hdr); err != nil || hdr.Alg != "EdDSA" || (hdr.Typ != "" && hdr.Typ != "JWT") {
		return nil, errors.New("unsupported token header")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, errors.New("bad signature encoding")
	}
	if !ed25519.Verify(pub, []byte(parts[0]+"."+parts[1]), sig) {
		return nil, errors.New("invalid token signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("bad payload encoding")
	}
	var c ViewerClaims
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, errors.New("invalid token claims")
	}
	if c.Profile == "" || c.Sub == "" || c.Jti == "" {
		return nil, errors.New("incomplete token claims")
	}
	if c.Iat > now.Unix()+60 || now.Unix() > c.Exp || c.Exp-c.Iat > int64((10*time.Minute).Seconds()) {
		return nil, errors.New("token expired")
	}
	return &c, nil
}

// replayGuard tracks used JTIs until their expiration so every viewer link works once.
type replayGuard struct {
	mu   sync.Mutex
	used map[string]int64
}

func newReplayGuard() *replayGuard {
	return &replayGuard{used: map[string]int64{}}
}

func (g *replayGuard) consume(jti string, exp int64, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	nowUnix := now.Unix()
	for k, e := range g.used {
		if e < nowUnix {
			delete(g.used, k)
		}
	}
	if _, exists := g.used[jti]; exists {
		return false
	}
	g.used[jti] = exp
	return true
}
