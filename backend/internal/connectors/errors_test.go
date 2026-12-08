package connectors

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// legacyHTTPErr is httpErr as it was before errors were classified: every
// 401 and 403 not listed among the intended changes must still read
// exactly like this.
func legacyHTTPErr(status int, body []byte) error {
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
				} else if m, ok := v["message"].(string); ok {
					msg = m
				} else if t, ok := v["type"].(string); ok {
					msg = t
				}
			}
		}
	}
	if len(msg) > 300 {
		msg = msg[:300]
	}
	switch status {
	case 401, 403:
		return fmt.Errorf("authentication failed (%d): %s", status, msg)
	case 404:
		return fmt.Errorf("not found (404): %s", msg)
	}
	return fmt.Errorf("request failed (%d): %s", status, msg)
}

func googleErr(code int, reason, message string) string {
	return fmt.Sprintf(`{"error":{"code":%d,"message":%q,"errors":[{"domain":"usageLimits","reason":%q,"message":%q}]}}`, code, message, reason, message)
}

func graphErr(code, message string) string {
	return fmt.Sprintf(`{"error":{"code":%q,"message":%q,"innerError":{"date":"2026-09-24T10:00:00","request-id":"r1"}}}`, code, message)
}

func TestProviderErrorClassification(t *testing.T) {
	retry7 := http.Header{"Retry-After": {"7"}}
	cases := []struct {
		name   string
		status int
		body   string
		hdr    http.Header
		kind   ErrKind
		reason string
		text   string
		retry  time.Duration
	}{
		{"google 401", 401, `{"error":{"code":401,"message":"Request had invalid authentication credentials.","status":"UNAUTHENTICATED"}}`, nil, ErrKindAuth, "UNAUTHENTICATED", "authentication failed (401): Request had invalid authentication credentials.", 0},
		{"google authError", 401, googleErr(401, "authError", "Invalid Credentials"), nil, ErrKindAuth, "authError", "authentication failed (401): Invalid Credentials", 0},
		{"graph expired token", 401, graphErr("InvalidAuthenticationToken", "Access token has expired or is not yet valid."), nil, ErrKindAuth, "InvalidAuthenticationToken", "authentication failed (401): Access token has expired or is not yet valid.", 0},
		{"a 401 with a throttle reason is still the credential", 401, googleErr(401, "rateLimitExceeded", "x"), nil, ErrKindAuth, "rateLimitExceeded", "authentication failed (401): x", 0},
		{"google scope error", 403, `{"error":{"code":403,"message":"Request had insufficient authentication scopes.","errors":[{"message":"Insufficient Permission","domain":"global","reason":"insufficientPermissions"}],"status":"PERMISSION_DENIED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"ACCESS_TOKEN_SCOPE_INSUFFICIENT"}]}}`, nil, ErrKindAuth, "insufficientPermissions", "authentication failed (403): Request had insufficient authentication scopes.", 0},
		{"google scope error, ErrorInfo only", 403, `{"error":{"code":403,"message":"Request had insufficient authentication scopes.","status":"PERMISSION_DENIED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"ACCESS_TOKEN_SCOPE_INSUFFICIENT"}]}}`, nil, ErrKindAuth, "ACCESS_TOKEN_SCOPE_INSUFFICIENT", "authentication failed (403): Request had insufficient authentication scopes.", 0},
		{"graph directory scope", 403, graphErr("Authorization_RequestDenied", "Insufficient privileges to complete the operation."), nil, ErrKindAuth, "Authorization_RequestDenied", "authentication failed (403): Insufficient privileges to complete the operation.", 0},
		{"drive user rate limit", 403, googleErr(403, "userRateLimitExceeded", "User Rate Limit Exceeded"), nil, ErrKindThrottle, "userRateLimitExceeded", "rate limited (403): User Rate Limit Exceeded", 0},
		{"drive rate limit", 403, googleErr(403, "rateLimitExceeded", "Rate Limit Exceeded"), nil, ErrKindThrottle, "rateLimitExceeded", "rate limited (403): Rate Limit Exceeded", 0},
		{"drive sharing rate limit", 403, googleErr(403, "sharingRateLimitExceeded", "Rate limit exceeded for sharing"), nil, ErrKindThrottle, "sharingRateLimitExceeded", "rate limited (403): Rate limit exceeded for sharing", 0},
		{"google ErrorInfo rate limit", 403, `{"error":{"code":403,"message":"Quota exceeded","status":"PERMISSION_DENIED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"RATE_LIMIT_EXCEEDED"},{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"33s"}]}}`, nil, ErrKindThrottle, "RATE_LIMIT_EXCEEDED", "rate limited (403): Quota exceeded", 33 * time.Second},
		{"graph activity limit", 403, graphErr("activityLimitReached", "The app or user has been throttled."), retry7, ErrKindThrottle, "activityLimitReached", "rate limited (403): The app or user has been throttled.", 7 * time.Second},
		{"daily quota", 403, googleErr(403, "dailyLimitExceeded", "Daily Limit Exceeded"), nil, ErrKindDailyQuota, "dailyLimitExceeded", "rate limited (403): Daily Limit Exceeded", 0},
		{"not downloadable", 403, googleErr(403, "fileNotDownloadable", "Only files with binary content can be downloaded."), nil, ErrKindDenied, "fileNotDownloadable", "access denied (403): Only files with binary content can be downloaded.", 0},
		{"file permissions", 403, googleErr(403, "insufficientFilePermissions", "The user does not have sufficient permissions for this file."), nil, ErrKindDenied, "insufficientFilePermissions", "access denied (403): The user does not have sufficient permissions for this file.", 0},
		{"app not authorized", 403, googleErr(403, "appNotAuthorizedToFile", "The user has not granted the app access to the file."), nil, ErrKindDenied, "appNotAuthorizedToFile", "access denied (403): The user has not granted the app access to the file.", 0},
		{"shared drive membership", 403, googleErr(403, "teamDriveMembershipRequired", "The attempted action requires shared drive membership."), nil, ErrKindDenied, "teamDriveMembershipRequired", "access denied (403): The attempted action requires shared drive membership.", 0},
		{"graph access denied", 403, graphErr("accessDenied", "Access denied"), nil, ErrKindDenied, "accessDenied", "access denied (403): Access denied", 0},
		{"domain policy", 403, googleErr(403, "domainPolicy", "The domain administrators have disabled Drive apps."), nil, ErrKindPolicy, "domainPolicy", "blocked by the domain policy (403): The domain administrators have disabled Drive apps.", 0},
		{"export too large", 403, googleErr(403, "exportSizeLimitExceeded", "This file is too large to be exported."), nil, ErrKindTooLarge, "exportSizeLimitExceeded", "request failed (403): This file is too large to be exported.", 0},
		{"export too large without a reason", 400, `{"error":{"code":400,"message":"This file is too large to be exported."}}`, nil, ErrKindTooLarge, "", "request failed (400): This file is too large to be exported.", 0},
		{"drive not found", 404, googleErr(404, "notFound", "File not found: 1AbC."), nil, ErrKindNotFound, "notFound", "not found (404): File not found: 1AbC.", 0},
		{"graph item not found", 404, graphErr("itemNotFound", "The resource could not be found."), nil, ErrKindNotFound, "itemNotFound", "not found (404): The resource could not be found.", 0},
		{"graph resync", 410, `{"error":{"code":"resyncRequired","message":"Resync required.","innerError":{"code":"resyncChangesApplyDifferences"}}}`, nil, ErrKindCursorGone, "resyncRequired", "request failed (410): Resync required.", 0},
		{"a 429", 429, `{"error":{"code":429,"message":"Too many requests","status":"RESOURCE_EXHAUSTED"}}`, retry7, ErrKindThrottle, "RESOURCE_EXHAUSTED", "rate limited (429): Too many requests", 7 * time.Second},
		{"a bare 429", 429, ``, nil, ErrKindThrottle, "", "rate limited (429): ", 0},
		{"graph 503 keeps its text", 503, graphErr("serviceNotAvailable", "Service unavailable"), http.Header{"Retry-After": {"30"}}, ErrKindThrottle, "serviceNotAvailable", "request failed (503): Service unavailable", 30 * time.Second},
		{"a 503 for a rate limit says so", 503, googleErr(503, "rateLimitExceeded", "Rate Limit Exceeded"), nil, ErrKindThrottle, "rateLimitExceeded", "rate limited (503): Rate Limit Exceeded", 0},
		{"backend error", 500, googleErr(500, "backendError", "Backend Error"), nil, ErrKindTransient, "backendError", "request failed (500): Backend Error", 0},
		{"bad gateway page", 502, `<html><body>Bad Gateway</body></html>`, nil, ErrKindTransient, "", "request failed (502): <html><body>Bad Gateway</body></html>", 0},
		{"bad request", 400, googleErr(400, "badRequest", "Invalid query"), nil, ErrKindInvalid, "badRequest", "request failed (400): Invalid query", 0},
		{"conflict", 409, graphErr("nameAlreadyExists", "Name already exists"), nil, ErrKindInvalid, "nameAlreadyExists", "request failed (409): Name already exists", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := classify(c.status, []byte(c.body), c.hdr)
			if e.Kind != c.kind || e.Reason != c.reason || e.Error() != c.text || e.RetryAfter != c.retry || e.Status != c.status {
				t.Fatalf("got kind=%v reason=%q retry=%v status=%d text=%q\nwant kind=%v reason=%q retry=%v text=%q", e.Kind, e.Reason, e.RetryAfter, e.Status, e.Error(), c.kind, c.reason, c.retry, c.text)
			}
			// httpErr is classify without headers, as a plain error.
			if err := httpErr(c.status, []byte(c.body)); !IsKind(err, c.kind) {
				t.Fatalf("httpErr kind: %v", err)
			}
		})
	}
}

// Every 401 and 403 of every connector, other than the intended changes,
// reads exactly as today: the probe and the gateway mark a source
// needs_auth on "authentication", and admins read these texts.
func TestUnchangedAuthTexts(t *testing.T) {
	long := strings.Repeat("é", 200) // 400 bytes: the old cut split a character
	bodies := []string{
		``,
		`Unauthorized`,
		`<html><head><title>401</title></head><body>nope</body></html>`,
		`{"error":{"code":401,"message":"Request had invalid authentication credentials.","status":"UNAUTHENTICATED"}}`,
		`{"error":{"code":403,"message":"The caller does not have permission","status":"PERMISSION_DENIED"}}`,
		`{"error":{"code":403,"message":"Request had insufficient authentication scopes.","errors":[{"reason":"insufficientPermissions"}],"status":"PERMISSION_DENIED"}}`,
		`{"error":{"code":403,"message":"Access Not Configured.","errors":[{"reason":"accessNotConfigured"}]}}`,
		`{"error":{"code":403,"message":"Forbidden","errors":[{"reason":"forbidden"}]}}`,
		`{"error":{"code":"InvalidAuthenticationToken","message":"Access token is empty."}}`,
		`{"error":{"code":"Authorization_RequestDenied","message":"Insufficient privileges to complete the operation."}}`,
		`{"error":{"code":"Forbidden","message":"Forbidden"}}`,
		`{"kind":"Status","apiVersion":"v1","metadata":{},"status":"Failure","message":"pods is forbidden: User \"system:anonymous\" cannot list resource \"pods\"","reason":"Forbidden","details":{"kind":"pods"},"code":403}`,
		`{"error":{"root_cause":[{"type":"security_exception","reason":"action [indices:data/read/search] is unauthorized for user [x]"}],"type":"security_exception","reason":"action [indices:data/read/search] is unauthorized for user [x]"},"status":403}`,
		`{"errors":[{"message":"Must have admin rights to Repository.","extensions":{"code":"FORBIDDEN"}}]}`,
		`{"message":"Bad credentials","documentation_url":"https://docs.github.com/rest"}`,
		`{"error":"invalid_token","error_description":"The access token expired"}`,
		`{"message":"` + long + `"}`,
	}
	for _, status := range []int{401, 403} {
		for _, body := range bodies {
			got, want := httpErr(status, []byte(body)).Error(), legacyHTTPErr(status, []byte(body)).Error()
			if strings.Contains(want, "://") {
				// A URL in a provider's message is replaced: error texts
				// are stored where admins read them.
				want = urlInText.ReplaceAllString(want, "<url>")
			}
			if !utf8.ValidString(want) {
				// The old cut split a character; the new one stops before it.
				want = strings.ToValidUTF8(want, "")
			}
			if got != want {
				t.Fatalf("%d %s:\n got  %q\n want %q", status, body, got, want)
			}
			if !strings.Contains(got, "authentication") || !IsKind(httpErr(status, []byte(body)), ErrKindAuth) {
				t.Fatalf("%d %s: no longer an authentication failure: %q", status, body, got)
			}
		}
	}
}

// The intended visible changes of the classifier, one assertion each.
func TestIntendedVisibleChanges(t *testing.T) {
	// 1. A Drive or Graph 403 for throttling reads rate limited and is no
	//    longer an authentication failure (the probe and the gateway
	//    marked such a source needs_auth).
	for _, body := range []string{
		googleErr(403, "userRateLimitExceeded", "User Rate Limit Exceeded"),
		googleErr(403, "rateLimitExceeded", "Rate Limit Exceeded"),
		googleErr(403, "sharingRateLimitExceeded", "Sharing rate limit"),
		graphErr("activityLimitReached", "Throttled"),
		googleErr(403, "dailyLimitExceeded", "Daily Limit Exceeded"),
	} {
		err := httpErr(403, []byte(body))
		if msg := err.Error(); !strings.HasPrefix(msg, "rate limited (403): ") || strings.Contains(strings.ToLower(msg), "authentication") || !IsRateLimited(err) {
			t.Fatalf("throttling 403: %q", msg)
		}
	}
	// 2. A 403 for a download or membership reason reads access denied,
	//    domainPolicy reads blocked by the domain policy; neither is an
	//    authentication failure.
	for _, reason := range []string{"fileNotDownloadable", "insufficientFilePermissions", "appNotAuthorizedToFile", "teamDriveMembershipRequired"} {
		if msg := httpErr(403, []byte(googleErr(403, reason, "no"))).Error(); msg != "access denied (403): no" {
			t.Fatalf("%s: %q", reason, msg)
		}
	}
	if msg := httpErr(403, []byte(googleErr(403, "domainPolicy", "no"))).Error(); msg != "blocked by the domain policy (403): no" {
		t.Fatalf("domain policy: %q", msg)
	}
	// 3. A 429 reads rate limited instead of request failed.
	if msg := httpErr(429, []byte(`{"message":"slow down"}`)).Error(); msg != "rate limited (429): slow down" {
		t.Fatalf("429: %q", msg)
	}
	if old := legacyHTTPErr(429, []byte(`{"message":"slow down"}`)).Error(); old != "request failed (429): slow down" {
		t.Fatalf("the old text: %q", old)
	}
	// 4. clipOutput and clipText cut on rune boundaries, their markers
	//    unchanged.
	s := strings.Repeat("a", MaxOutput-1) + "é" + "tail"
	if out := clipOutput(s); !utf8.ValidString(out) || !strings.HasSuffix(out, "\n… output truncated at 200 KB") || strings.Contains(out, "é") || len(out) != MaxOutput-1+len("\n… output truncated at 200 KB") {
		t.Fatalf("clipOutput: len %d valid %v", len(out), utf8.ValidString(out))
	}
	s = strings.Repeat("b", maxBodyText-2) + "€" + "tail"
	if out := clipText(s); !utf8.ValidString(out) || !strings.HasSuffix(out, "\n… truncated at 60 KB") || strings.Contains(out, "€") {
		t.Fatalf("clipText: valid %v", utf8.ValidString(out))
	}
	if short := "déjà vu"; clipOutput(short) != short || clipText(short) != short {
		t.Fatal("a short text is kept as is")
	}
	// A cut that falls between characters keeps everything before it.
	s = strings.Repeat("c", MaxOutput) + "é"
	if out := clipOutput(s); !strings.HasPrefix(out, strings.Repeat("c", MaxOutput)+"\n…") {
		t.Fatal("clipOutput at a boundary")
	}
}

func TestProviderErrorHelpers(t *testing.T) {
	e := classify(429, []byte(`{"error":{"code":429,"message":"slow"}}`), http.Header{"Retry-After": {"12"}})
	wrapped := fmt.Errorf("listing a folder: %w", e)
	if !IsKind(wrapped, ErrKindThrottle) || !IsRateLimited(wrapped) || RetryAfter(wrapped) != 12*time.Second {
		t.Fatalf("helpers through a wrap: %v", wrapped)
	}
	if IsKind(errors.New("authentication failed (401): x"), ErrKindAuth) || IsRateLimited(nil) || RetryAfter(errors.New("x")) != 0 {
		t.Fatal("an untyped error has no kind")
	}
	if IsRateLimited(classify(503, nil, nil)) != true || IsRateLimited(classify(500, nil, nil)) {
		t.Fatal("503 throttles, 500 does not")
	}
	if !IsRateLimited(httpErr(403, []byte(googleErr(403, "dailyLimitExceeded", "x")))) {
		t.Fatal("a daily quota is rate limiting")
	}
	if c := e.Code(); c != "throttle 429" {
		t.Fatalf("code: %q", c)
	}
	if c := (&ProviderError{Kind: ErrKindIncomplete}).Code(); c != "incomplete" {
		t.Fatalf("code without status: %q", c)
	}
	if s := (&ProviderError{Kind: ErrKindTransient, Msg: "the server could not be reached"}).Error(); s != "request failed: the server could not be reached" {
		t.Fatalf("no status: %q", s)
	}
	if s := (&ProviderError{Kind: ErrKindNotFound}).Error(); s != "not found" {
		t.Fatalf("nothing at all: %q", s)
	}
	for k := ErrKindTransient; k <= ErrKindCursorGone; k++ {
		if k.String() == "" || strings.HasPrefix(k.String(), "kind_") {
			t.Fatalf("kind %d has no code", k)
		}
	}
	if ErrKind(99).String() != "kind_99" {
		t.Fatal("unknown kind")
	}
}

func TestErrorMessage(t *testing.T) {
	// The last of error, message, reason, exception wins, as before.
	if m := errorMessage([]byte(`{"error":{"message":"A"},"message":"B"}`)); m != "B" {
		t.Fatalf("precedence: %q", m)
	}
	// A URL never stays in an error, a message around it does.
	m := errorMessage([]byte(`{"error":{"code":403,"message":"Drive API has not been used in project 12 before. Enable it by visiting https://console.developers.google.com/apis/api/drive.googleapis.com/overview?project=12 then retry."}}`))
	if strings.Contains(m, "://") || !strings.Contains(m, "Enable it by visiting <url> then retry.") {
		t.Fatalf("url: %q", m)
	}
	if m := errorMessage([]byte(`see https://acme.sharepoint.com/sites/RH/Salaires.xlsx, then retry`)); m != "see <url> then retry" && m != "see <url>, then retry" {
		t.Fatalf("url in text: %q", m)
	}
	// At most 300 bytes, never a split character.
	m = errorMessage([]byte("a" + strings.Repeat("é", 200)))
	if len(m) > maxErrorMessage || !utf8.ValidString(m) || len(m) != 299 {
		t.Fatalf("cut: %d bytes, valid %v", len(m), utf8.ValidString(m))
	}
	if cutBytes("abc", 0) != "" || cutBytes("abc", 5) != "abc" || cutBytes("\x80\x80\x80\x80\x80\x80", 3) != "\x80\x80\x80" {
		t.Fatal("cutBytes edges")
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 9, 24, 10, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Duration{
		"":                              0,
		"5":                             5 * time.Second,
		"0.5":                           500 * time.Millisecond,
		"-3":                            0,
		"soon":                          0,
		"Thu, 24 Sep 2026 10:01:30 GMT": 90 * time.Second,
		"Thu, 24 Sep 2026 09:00:00 GMT": 0,
	} {
		if got := parseRetryAfter(v, now); got != want {
			t.Fatalf("%q: %v, want %v", v, got, want)
		}
	}
}
