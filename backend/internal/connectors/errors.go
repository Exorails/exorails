package connectors

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Every failure a provider API answers is classified once, here, from the
// status and the structured reason of its error body: the gateway and the
// probe decide on the kind, never on the text.

// ErrKind says what a provider failure means for the caller.
type ErrKind int

const (
	// ErrKindTransient: a 5xx other than 503, or the server could not be
	// reached. Retry later.
	ErrKindTransient ErrKind = iota
	// ErrKindAuth: the credential is refused. A 401, Google's authError and
	// scope errors (insufficientPermissions, ACCESS_TOKEN_SCOPE_INSUFFICIENT),
	// Graph's InvalidAuthenticationToken and Authorization_RequestDenied,
	// and any 403 whose reason is none of those below: Kubernetes,
	// Elasticsearch or a GraphQL API keep today's meaning.
	ErrKindAuth
	// ErrKindThrottle: 429, 503, and the rate-limit reasons
	// (userRateLimitExceeded, rateLimitExceeded, sharingRateLimitExceeded,
	// activityLimitReached). Retry after RetryAfter.
	ErrKindThrottle
	// ErrKindDailyQuota: dailyLimitExceeded. Nothing more today.
	ErrKindDailyQuota
	// ErrKindNotFound: 404, notFound, itemNotFound.
	ErrKindNotFound
	// ErrKindDenied: this account may not read that item: fileNotDownloadable,
	// insufficientFilePermissions, appNotAuthorizedToFile,
	// teamDriveMembershipRequired, Graph accessDenied. The credential is fine.
	ErrKindDenied
	// ErrKindTooLarge: exportSizeLimitExceeded ("too large to be exported").
	ErrKindTooLarge
	// ErrKindPolicy: a 403 domainPolicy: the customer's administrator blocks
	// the app.
	ErrKindPolicy
	// ErrKindInvalid: any other 4xx (and a 3xx that was not followed).
	ErrKindInvalid
	// ErrKindIncomplete: a listing the provider says it could not complete
	// (Drive incompleteSearch). Built by the caller from a 200 answer.
	ErrKindIncomplete
	// ErrKindCursorGone: a change cursor the provider no longer accepts
	// (Graph 410 resyncChanges…): the next sync walks again.
	ErrKindCursorGone
)

var errKindNames = [...]string{"transient", "auth", "throttle", "daily_quota", "not_found", "denied", "too_large", "policy", "invalid", "incomplete", "cursor_gone"}

// String is the kind's code, as a sync records it (never the message).
func (k ErrKind) String() string {
	if k >= 0 && int(k) < len(errKindNames) {
		return errKindNames[k]
	}
	return "kind_" + strconv.Itoa(int(k))
}

// ProviderError is a classified failure of a provider API.
type ProviderError struct {
	Status     int    // HTTP status; 0 when no answer came
	Reason     string // the provider's reason code (Google) or error code (Graph); "" when none
	Kind       ErrKind
	RetryAfter time.Duration // what the provider asked to wait; 0 when it did not say
	Msg        string        // the provider's message, at most 300 bytes, never a URL
}

// Error keeps the texts callers already match: "authentication failed (N)"
// is how the probe and the gateway mark a source needs_auth, so only the
// kinds that must not do so read otherwise.
func (e *ProviderError) Error() string {
	what := "request failed"
	switch e.Kind {
	case ErrKindAuth:
		what = "authentication failed"
	case ErrKindDenied:
		what = "access denied"
	case ErrKindPolicy:
		what = "blocked by the domain policy"
	case ErrKindThrottle, ErrKindDailyQuota:
		// A bare 503 is throttling for retries and scheduling, but its text
		// stays what it was: a service that is down is not a rate limit.
		if e.Status != http.StatusServiceUnavailable || rateLimitReason(e.Reason) {
			what = "rate limited"
		}
	case ErrKindNotFound:
		what = "not found"
	}
	if e.Status == 0 {
		if e.Msg == "" {
			return what
		}
		return what + ": " + e.Msg
	}
	return fmt.Sprintf("%s (%d): %s", what, e.Status, e.Msg)
}

// Code is what a sync may record about the failure: its kind and status,
// never the provider's message (which can name a file).
func (e *ProviderError) Code() string {
	if e.Status == 0 {
		return e.Kind.String()
	}
	return e.Kind.String() + " " + strconv.Itoa(e.Status)
}

// IsKind reports whether err is (or wraps) a provider error of kind k.
func IsKind(err error, k ErrKind) bool {
	var pe *ProviderError
	return errors.As(err, &pe) && pe.Kind == k
}

// IsRateLimited reports a throttle or a used daily quota: the source is
// fine, it must wait.
func IsRateLimited(err error) bool {
	return IsKind(err, ErrKindThrottle) || IsKind(err, ErrKindDailyQuota)
}

// RetryAfter is how long the provider asked to wait, 0 when it did not.
func RetryAfter(err error) time.Duration {
	var pe *ProviderError
	if errors.As(err, &pe) {
		return pe.RetryAfter
	}
	return 0
}

// httpErr classifies a non-2xx answer.
func httpErr(status int, body []byte) error {
	return classify(status, body, nil)
}

// classify reads a provider's error answer. Google's reason is
// error.errors[0].reason, else the first error.details[].reason, else
// error.status; Graph's is error.code. Retry-After comes from the header,
// else from Google's RetryInfo.
func classify(status int, body []byte, hdr http.Header) *ProviderError {
	e := &ProviderError{Status: status, Msg: errorMessage(body)}
	var retry time.Duration
	e.Reason, retry = errorReason(body)
	if hdr != nil {
		e.RetryAfter = parseRetryAfter(hdr.Get("Retry-After"), time.Now())
	}
	if e.RetryAfter == 0 {
		e.RetryAfter = retry
	}
	e.Kind = errorKind(status, e.Reason, e.Msg)
	return e
}

// errorKind: a 401 is always the credential; a recognised reason decides
// for the other 4xx; then the status.
func errorKind(status int, reason, msg string) ErrKind {
	if status == http.StatusUnauthorized {
		return ErrKindAuth
	}
	if status >= 400 && status < 500 {
		switch r := normReason(reason); {
		case rateLimitReason(reason):
			return ErrKindThrottle
		case r == "dailylimitexceeded":
			return ErrKindDailyQuota
		case r == "filenotdownloadable", r == "insufficientfilepermissions", r == "appnotauthorizedtofile",
			r == "teamdrivemembershiprequired", r == "accessdenied":
			return ErrKindDenied
		case r == "domainpolicy":
			return ErrKindPolicy
		case r == "exportsizelimitexceeded":
			return ErrKindTooLarge
		case r == "notfound", r == "itemnotfound":
			return ErrKindNotFound
		case r == "incompletesearch":
			return ErrKindIncomplete
		}
	}
	switch {
	case status == http.StatusForbidden:
		// Scope errors and every 403 nobody recognised: re-authorizing is
		// what the person can do, as it always was.
		return ErrKindAuth
	case status == http.StatusNotFound:
		return ErrKindNotFound
	case status == http.StatusGone:
		return ErrKindCursorGone
	case status == http.StatusTooManyRequests, status == http.StatusServiceUnavailable:
		return ErrKindThrottle
	case status >= 500:
		return ErrKindTransient
	case strings.Contains(strings.ToLower(msg), "too large to be exported"):
		return ErrKindTooLarge
	}
	return ErrKindInvalid
}

// normReason compares reasons whatever their case and underscores:
// Google's legacy reasons are camelCase, its ErrorInfo reasons
// UPPER_SNAKE, Graph's codes either.
func normReason(r string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(r), "_", ""))
}

func rateLimitReason(reason string) bool {
	switch normReason(reason) {
	case "userratelimitexceeded", "ratelimitexceeded", "sharingratelimitexceeded", "activitylimitreached":
		return true
	}
	return false
}

// errorReason extracts the structured reason of a Google or Graph error
// body, and Google's RetryInfo delay when there is one.
func errorReason(body []byte) (string, time.Duration) {
	var m struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &m) != nil || len(m.Error) == 0 {
		return "", 0
	}
	var e struct {
		Code   any    `json:"code"`   // Google: the status number; Graph: the error code
		Status string `json:"status"` // Google: PERMISSION_DENIED, RESOURCE_EXHAUSTED…
		Errors []struct {
			Reason string `json:"reason"`
		} `json:"errors"`
		Details []struct {
			Type       string `json:"@type"`
			Reason     string `json:"reason"`
			RetryDelay string `json:"retryDelay"`
		} `json:"details"`
	}
	if json.Unmarshal(m.Error, &e) != nil {
		return "", 0
	}
	var retry time.Duration
	var detail string
	for _, d := range e.Details {
		if detail == "" && d.Reason != "" {
			detail = d.Reason
		}
		if retry == 0 && strings.HasSuffix(d.Type, "google.rpc.RetryInfo") {
			if v, err := time.ParseDuration(d.RetryDelay); err == nil && v > 0 {
				retry = v
			}
		}
	}
	for _, x := range e.Errors {
		if x.Reason != "" {
			return x.Reason, retry
		}
	}
	if detail != "" {
		return detail, retry
	}
	if e.Status != "" {
		return e.Status, retry
	}
	if code, ok := e.Code.(string); ok {
		return code, retry
	}
	return "", retry
}

// maxErrorMessage bounds the provider's message kept in an error.
const maxErrorMessage = 300

var urlInText = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.\-]*://[^\s"'<>]+`)

// errorMessage is the text of an error body, found the way it always was
// (the last of error, message, reason, exception that carries one), with
// any URL replaced: error texts are stored and read by admins, and a
// provider's message can carry a link to a customer's site or file.
func errorMessage(body []byte) string {
	msg := strings.TrimSpace(string(body))
	var m map[string]any
	if json.Unmarshal(body, &m) == nil {
		for _, k := range []string{"error", "message", "reason", "exception"} {
			switch v := m[k].(type) {
			case string:
				msg = v
			case map[string]any:
				if r, ok := v["reason"].(string); ok {
					msg = r
				} else if s, ok := v["message"].(string); ok {
					msg = s // Google APIs and Microsoft Graph
				} else if t, ok := v["type"].(string); ok {
					msg = t
				}
			}
		}
	}
	msg = urlInText.ReplaceAllString(msg, "<url>")
	return cutBytes(msg, maxErrorMessage)
}

// parseRetryAfter reads a Retry-After header: seconds, or an HTTP date.
func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.ParseFloat(v, 64); err == nil {
		if n <= 0 || n > 1e9 {
			return 0
		}
		return time.Duration(n * float64(time.Second))
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

// cutBytes cuts s to at most n bytes without splitting a UTF-8 sequence.
// Bytes that are not UTF-8 are cut where the limit falls.
func cutBytes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	i := n
	for j := n; j > 0 && j > n-utf8.UTFMax; j-- {
		if utf8.RuneStart(s[j]) {
			i = j
			break
		}
	}
	return s[:i]
}
