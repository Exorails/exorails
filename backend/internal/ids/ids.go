// Package ids generates identifiers and opaque tokens, and hashes tokens for
// storage. Tokens carry a recognizable prefix so secret scanners can flag them.
package ids

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

const (
	// EnvKeyPrefix prefixes environment URL tokens: k_<32 hex>.
	EnvKeyPrefix = "k_"
	// PATPrefix prefixes personal API tokens: exo_pat_<32 hex>.
	PATPrefix = "exo_pat_"
	// GatewayTokenPrefix prefixes OAuth access tokens minted by the gateway.
	GatewayTokenPrefix = "exo_at_"
)

// New returns a UUIDv7 (time-ordered), generated application-side.
func New() uuid.UUID {
	id, err := uuid.NewV7()
	if err != nil {
		// NewV7 only fails when the random source does; that is fatal.
		panic(err)
	}
	return id
}

// NewString returns a UUIDv7 as a string.
func NewString() string { return New().String() }

// Valid reports whether s is a UUID, as ids are: what a client names by id
// is checked before it reaches a query.
func Valid(s string) bool {
	_, err := uuid.Parse(s)
	return err == nil && len(s) == 36
}

// randomHex returns n random bytes hex-encoded.
func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// RandomBytes returns n cryptographically random bytes.
func RandomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// NewEnvKeyToken returns a fresh environment URL token (k_ + 128 bits).
func NewEnvKeyToken() string { return EnvKeyPrefix + randomHex(16) }

// NewPAT returns a fresh personal API token.
func NewPAT() string { return PATPrefix + randomHex(16) }

// NewGatewayAccessToken returns a fresh OAuth access token for MCP clients.
func NewGatewayAccessToken() string { return GatewayTokenPrefix + randomHex(24) }

// NewOpaque returns a URL-safe opaque token (sessions, magic links, invites).
func NewOpaque() string {
	return base64.RawURLEncoding.EncodeToString(RandomBytes(32))
}

// Hash returns the hex SHA-256 of a token; only hashes are stored.
func Hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Prefix returns the displayable prefix of a token (never enough to use it).
func Prefix(token string) string {
	if len(token) <= 12 {
		return token
	}
	return token[:12] + "…"
}

// Equal compares two strings in constant time.
func Equal(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

// Slugify turns a free-form name into a URL slug: lowercase, [a-z0-9-].
func Slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = slugRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 48 {
		s = strings.Trim(s[:48], "-")
	}
	return s
}

var secretNameRe = regexp.MustCompile(`[^A-Z0-9]+`)

// SecretName normalizes a secret name to ENV_STYLE.
func SecretName(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	s = secretNameRe.ReplaceAllString(s, "_")
	return strings.Trim(s, "_")
}
