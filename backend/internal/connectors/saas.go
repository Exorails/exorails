package connectors

import (
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net/url"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/extract"
)

// Shared plumbing of the SaaS connectors (Google Workspace, Microsoft 365):
// a bearer token from an OAuth grant on a public API, the mail and date
// helpers their tools have in common.

// PersonalByDefault names the SaaS connectors that read one person's own
// data (a mailbox, a calendar, chats, personal files): each person
// authorizes them with their own account unless an admin chooses one shared
// account.
func PersonalByDefault(typ string) bool {
	switch typ {
	case "gmail", "gcal", "outlook", "mscalendar", "teams", "onedrive":
		return true
	}
	return false
}

// openBearer builds a guarded client on a provider API with the access
// token the gateway resolved from the grant.
func openBearer(g Dialer, base string, token []byte) (*httpBase, error) {
	tok := strings.TrimSpace(string(token))
	if tok == "" {
		return nil, errors.New("authentication failed: no access token; authorize this source first")
	}
	h, err := newHTTPBase(g, base, 30*time.Second)
	if err != nil {
		return nil, err
	}
	h.header["Authorization"] = "Bearer " + tok
	return h, nil
}

// maxBodyText bounds the text of one message or file handed to the model.
const maxBodyText = 60 << 10

// htmlToText strips markup for a message whose only body is HTML: block
// elements break lines, cells separate with a space, inline tags vanish.
// The reader lives in extract, which the document index shares.
func htmlToText(s string) string { return extract.HTMLToText(s) }

// clipText bounds a body and says so, never splitting a character.
func clipText(s string) string {
	if len(s) <= maxBodyText {
		return s
	}
	return cutBytes(s, maxBodyText) + "\n… truncated at 60 KB"
}

// rfc822 builds a plain-text message for the Gmail API.
func rfc822(from, to, cc, subject, body string) string {
	var b strings.Builder
	if from != "" {
		b.WriteString("From: " + from + "\r\n")
	}
	b.WriteString("To: " + to + "\r\n")
	if cc != "" {
		b.WriteString("Cc: " + cc + "\r\n")
	}
	b.WriteString("Subject: " + mime.QEncoding.Encode("UTF-8", subject) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=\"UTF-8\"\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
	w := quotedprintable.NewWriter(&b)
	_, _ = w.Write([]byte(body))
	_ = w.Close()
	return b.String()
}

// splitAddresses turns "a@x.com, b@y.com" into a list, tolerating
// semicolons and newlines.
func splitAddresses(s string) []string {
	var out []string
	for _, a := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}

// when parses a moment given by the model: RFC 3339, a local date-time
// without zone (taken as UTC) or a bare date (an all-day moment).
func when(s string) (t time.Time, allDay bool, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false, errors.New("a date is required")
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, false, nil
		}
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t, true, nil
	}
	return time.Time{}, false, fmt.Errorf("unreadable date %q (use RFC 3339, like 2026-03-04T15:00:00+01:00, or YYYY-MM-DD)", s)
}

// defaultRange is the coming week when the model gives no bounds.
func defaultRange(from, to string) (time.Time, time.Time, error) {
	start := time.Now().UTC()
	if from != "" {
		t, _, err := when(from)
		if err != nil {
			return start, start, err
		}
		start = t
	}
	end := start.Add(7 * 24 * time.Hour)
	if to != "" {
		t, allDay, err := when(to)
		if err != nil {
			return start, start, err
		}
		if allDay {
			t = t.Add(24 * time.Hour)
		}
		end = t
	}
	if !end.After(start) {
		return start, start, errors.New("the end must be after the start")
	}
	return start, end, nil
}

// b64url decodes the Gmail API's URL-safe base64 (padding optional).
func b64url(s string) string {
	s = strings.TrimRight(s, "=")
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return ""
	}
	return string(b)
}

// odataSearch quotes a term for a Graph $search or a Drive search(q='…').
func odataSearch(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(s), "\\", ""), "'", "''")
}

// driveQuote escapes a value inside a Drive `q` string literal.
func driveQuote(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\\", "\\\\"), "'", "\\'")
}

// pathID escapes an item id used in a path.
func pathID(id string) string { return url.PathEscape(strings.TrimSpace(id)) }
