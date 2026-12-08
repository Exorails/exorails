package redact

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Limits on user-supplied DLP patterns. Go's regexp package uses RE2
// (guaranteed linear time), so catastrophic backtracking is impossible;
// these limits keep compilation and scanning bounded.
const (
	MaxCustomPatterns  = 20
	MaxPatternLength   = 256
	MaxDLPScanBytes    = 2 << 20 // 2 MiB per text block
)

// DLPMode controls what happens when a DLP rule matches tool output.
const (
	DLPModeRedact = "redact"
	DLPModeBlock  = "block"
)

// DLPPolicy describes what categories of sensitive data to scrub or block.
type DLPPolicy struct {
	Secrets        bool     `json:"secrets"`
	CreditCards    bool     `json:"creditCards"`
	IBANs          bool     `json:"ibans"`
	Emails         bool     `json:"emails"`
	CustomPatterns []string `json:"customPatterns,omitempty"`
	Mode           string   `json:"mode,omitempty"` // redact (default) | block
}

// DefaultDLPPolicy returns the default settings used when DLP is turned on
// without explicit per-category overrides.
func DefaultDLPPolicy() DLPPolicy {
	return DLPPolicy{
		Secrets:     true,
		CreditCards: true,
		IBANs:       true,
		Emails:      false,
		Mode:        DLPModeRedact,
	}
}

// NormalizeDLP validates and canonicalizes a DLP policy.
func NormalizeDLP(p DLPPolicy) (DLPPolicy, error) {
	mode := strings.ToLower(strings.TrimSpace(p.Mode))
	switch mode {
	case "", DLPModeRedact:
		p.Mode = DLPModeRedact
	case DLPModeBlock:
		p.Mode = DLPModeBlock
	default:
		return p, fmt.Errorf("mode must be %q or %q", DLPModeRedact, DLPModeBlock)
	}
	if len(p.CustomPatterns) > MaxCustomPatterns {
		return p, fmt.Errorf("at most %d custom patterns are allowed", MaxCustomPatterns)
	}
	clean := make([]string, 0, len(p.CustomPatterns))
	for _, raw := range p.CustomPatterns {
		pat := strings.TrimSpace(raw)
		if pat == "" {
			continue
		}
		if len(pat) > MaxPatternLength {
			return p, fmt.Errorf("custom pattern exceeds %d characters", MaxPatternLength)
		}
		if _, err := regexp.Compile(pat); err != nil {
			return p, fmt.Errorf("invalid regex %q: %w", pat, err)
		}
		clean = append(clean, pat)
	}
	p.CustomPatterns = clean
	return p, nil
}

// DLPResult is the outcome of running DLP over one text payload.
type DLPResult struct {
	Text       string
	Redactions int
	Blocked    bool
	Categories []string
}

var (
	// Credit card candidate: 13–19 digits with optional single space or hyphen
	// separators, bounded away from longer digit sequences.
	ccCandidateRe = regexp.MustCompile(`(?:^|[^0-9A-Za-z])([0-9](?:[ -]?[0-9]){12,18})(?:$|[^0-9A-Za-z])`)
	// IBAN candidate: 2-letter country code + 2 check digits + 11-30 alphanumeric
	// BBAN characters (optionally grouped with spaces).
	ibanCandidateRe = regexp.MustCompile(`\b([A-Z]{2}[0-9]{2}(?:[ ]?[A-Z0-9]{2,4}){3,8})\b`)
	// Standard email address.
	emailRe = regexp.MustCompile(`\b[A-Za-z0-9._%+\-]{1,64}@[A-Za-z0-9.\-]{1,253}\.[A-Za-z]{2,24}\b`)
)

// ApplyDLP runs the configured DLP policy on input text.
func ApplyDLP(text string, p DLPPolicy) DLPResult {
	if text == "" {
		return DLPResult{Text: text}
	}
	// Bound extremely large outputs: scan prefix, keep suffix untouched only
	// if it fits; for block mode we still inspect the scanned prefix.
	work := text
	tail := ""
	if len(work) > MaxDLPScanBytes {
		work, tail = work[:MaxDLPScanBytes], work[MaxDLPScanBytes:]
	}

	var (
		total int
		cats  []string
	)
	addCat := func(name string, n int) {
		if n <= 0 {
			return
		}
		total += n
		for _, c := range cats {
			if c == name {
				return
			}
		}
		cats = append(cats, name)
	}

	// 1. Secrets & credentials (reuse core redaction rules with match counting).
	if p.Secrets {
		n := 0
		for _, r := range rules {
			matches := r.re.FindAllStringIndex(work, -1)
			if len(matches) > 0 {
				work = r.re.ReplaceAllString(work, r.with)
				n += len(matches)
			}
		}
		addCat("secrets", n)
	}

	// 2. Credit cards (Luhn-verified to avoid false positives on IDs/timestamps).
	if p.CreditCards {
		var n int
		work, n = replaceCreditCards(work)
		addCat("credit_cards", n)
	}

	// 3. IBANs (ISO 7064 Mod-97-10 verified).
	if p.IBANs {
		var n int
		work, n = replaceIBANs(work)
		addCat("ibans", n)
	}

	// 4. Emails (opt-in).
	if p.Emails {
		matches := emailRe.FindAllStringIndex(work, -1)
		if len(matches) > 0 {
			work = emailRe.ReplaceAllString(work, "[redacted email]")
			addCat("emails", len(matches))
		}
	}

	// 5. Custom RE2 patterns.
	if len(p.CustomPatterns) > 0 {
		n := 0
		for _, pat := range p.CustomPatterns {
			re, err := regexp.Compile(pat)
			if err != nil {
				continue
			}
			matches := re.FindAllStringIndex(work, -1)
			if len(matches) > 0 {
				work = re.ReplaceAllString(work, "[redacted]")
				n += len(matches)
			}
		}
		addCat("custom", n)
	}

	if total > 0 && p.Mode == DLPModeBlock {
		return DLPResult{
			Text:       "",
			Redactions: total,
			Blocked:    true,
			Categories: cats,
		}
	}
	return DLPResult{
		Text:       work + tail,
		Redactions: total,
		Blocked:    false,
		Categories: cats,
	}
}

func replaceCreditCards(s string) (string, int) {
	// Iterate manually so overlapping boundary characters (like comma-separated
	// numbers) are all checked accurately.
	var out strings.Builder
	count := 0
	pos := 0
	for pos < len(s) {
		loc := ccCandidateRe.FindStringSubmatchIndex(s[pos:])
		if loc == nil {
			out.WriteString(s[pos:])
			break
		}
		// Group 1 holds the card number itself.
		gStart := pos + loc[2]
		gEnd := pos + loc[3]
		candidate := s[gStart:gEnd]
		digits := stripNonDigits(candidate)
		if isValidCardNumber(digits) {
			out.WriteString(s[pos:gStart])
			out.WriteString("[redacted credit card]")
			count++
			pos = gEnd
		} else {
			out.WriteString(s[pos:gEnd])
			pos = gEnd
		}
	}
	if count == 0 {
		return s, 0
	}
	return out.String(), count
}

func stripNonDigits(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// isValidCardNumber checks length (13..19), known major IIN prefixes (Visa,
// Mastercard, Amex, Discover, JCB, UnionPay, Diners), non-trivial digits, and
// the Luhn checksum.
func isValidCardNumber(digits string) bool {
	n := len(digits)
	if n < 13 || n > 19 {
		return false
	}
	// Reject all-same digit strings like 0000000000000000.
	same := true
	for i := 1; i < n; i++ {
		if digits[i] != digits[0] {
			same = false
			break
		}
	}
	if same {
		return false
	}
	// Major payment card networks start with 3, 4, 5, or 6.
	if digits[0] < '3' || digits[0] > '6' {
		return false
	}
	return luhnValid(digits)
}

func luhnValid(digits string) bool {
	sum := 0
	alt := false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if alt {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		alt = !alt
	}
	return sum%10 == 0
}

func replaceIBANs(s string) (string, int) {
	count := 0
	out := ibanCandidateRe.ReplaceAllStringFunc(s, func(m string) string {
		compact := strings.ReplaceAll(m, " ", "")
		if isValidIBAN(compact) {
			count++
			return "[redacted iban]"
		}
		return m
	})
	return out, count
}

// isValidIBAN checks basic length (15..34) and ISO 7064 Mod-97-10 == 1.
func isValidIBAN(iban string) bool {
	if len(iban) < 15 || len(iban) > 34 {
		return false
	}
	// Rearrange: move first 4 chars to end.
	rearranged := iban[4:] + iban[:4]
	rem := 0
	for i := 0; i < len(rearranged); i++ {
		c := rearranged[i]
		switch {
		case c >= '0' && c <= '9':
			rem = (rem*10 + int(c-'0')) % 97
		case c >= 'A' && c <= 'Z':
			val := int(c-'A') + 10
			rem = (rem*100 + val) % 97
		default:
			return false
		}
	}
	return rem == 1
}

// ErrInvalidDLP is returned when a policy fails validation.
var ErrInvalidDLP = errors.New("invalid DLP policy")
