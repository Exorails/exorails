// Package redact scrubs secret-looking material from anything that gets
// persisted or logged: error messages, optional argument logs, upstream
// responses quoted in errors.
package redact

import (
	"regexp"
	"strings"
)

// rule is a pattern and what replaces a match. Keeping the replacement next
// to the pattern matters: the list used to carry it in a switch on the
// index, so inserting a rule silently changed how two others redacted.
type rule struct {
	re   *regexp.Regexp
	with string
}

var rules = []rule{
	// Authorization headers and the credential schemes that follow them.
	{regexp.MustCompile(`(?i)(authorization\s*[:=]\s*)(bearer\s+)?[A-Za-z0-9._\-+/=]{8,}`), "${1}[redacted]"},
	{regexp.MustCompile(`(?i)\b(bearer|apikey|basic|token)\s+[A-Za-z0-9._\-+/=]{8,}`), "${1} [redacted]"},
	// Well-known token shapes.
	{regexp.MustCompile(`\b(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`), "[redacted]"},
	{regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`), "[redacted]"},
	{regexp.MustCompile(`\b(sk|rk|pk)_(live|test)_[A-Za-z0-9]{10,}\b`), "[redacted]"},
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}\b`), "[redacted]"},
	{regexp.MustCompile(`\bhf_[A-Za-z0-9]{20,}\b`), "[redacted]"},
	{regexp.MustCompile(`\bsbp_[A-Za-z0-9]{20,}\b`), "[redacted]"},
	// An access key alone, and the pair form the S3 connector accepts.
	{regexp.MustCompile(`\bAKIA[0-9A-Z]{16}:[A-Za-z0-9/+=]{30,}`), "[redacted]"},
	{regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`), "[redacted]"},
	{regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{30,}\b`), "[redacted]"},
	{regexp.MustCompile(`\bk_[0-9a-f]{32}\b`), "[redacted]"},
	{regexp.MustCompile(`\bex[me]_[0-9a-f]{32}\b`), "[redacted]"},
	{regexp.MustCompile(`\bexo_(pat|at|rt)_[0-9a-f]{20,}\b`), "[redacted]"},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\b`), "[redacted]"},
	// A private key, whether or not its line breaks survived.
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`), "[redacted private key]"},
	// Connection strings with a password: the URL form, and the driver form
	// a MySQL DSN takes, which carries no scheme at all.
	{regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.\-]*://[^:/\s]+:)[^@\s]+@`), "${1}[redacted]@"},
	{regexp.MustCompile(`\b([A-Za-z0-9_.\-]+:)[^@\s]+(@(tcp|unix)\()`), "${1}[redacted]${2}"},
	// Generic key=value assignments.
	{regexp.MustCompile(`(?i)\b(api[_-]?key|secret|token|password|passwd|pwd)(\s*[:=]\s*["\']?)[^\s"\',;]{6,}`), "${1}${2}[redacted]"},
}

// String replaces secret-looking substrings with a marker.
func String(s string) string {
	if s == "" {
		return s
	}
	for _, r := range rules {
		s = r.re.ReplaceAllString(s, r.with)
	}
	return s
}

// Values removes every occurrence of the given secret values, whatever the
// context, then applies the pattern pass. Used when the actual values are
// known (a call's injected credentials).
func Values(s string, values []string) string {
	for _, v := range values {
		if len(v) >= 4 {
			s = strings.ReplaceAll(s, v, "[redacted]")
		}
	}
	return String(s)
}

// Truncate bounds a string for storage.
func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
