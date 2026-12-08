package extract

import (
	"errors"
	"runtime"
	"strings"
	"unicode/utf8"
)

// corruptError is ErrCorrupt with what the reader said about the file (a
// zip or XML error, a runtime panic), for the logs: an unreadable file
// then says why without anyone opening it. Never the file's text: values
// the message quotes are left out (causeText).
type corruptError struct{ cause string }

func (e *corruptError) Error() string        { return ErrCorrupt.Error() + ": " + e.cause }
func (e *corruptError) Is(target error) bool { return target == ErrCorrupt }

// corrupt is ErrCorrupt carrying err's message.
func corrupt(err error) error {
	if c := Cause(err); c != "" {
		return &corruptError{cause: c}
	}
	return ErrCorrupt
}

// panicCause is what a recovered panic may say: a runtime error's message
// (an index out of range), else nothing (a library's panic value may hold
// the file's text).
func panicCause(r any) error {
	if re, ok := r.(runtime.Error); ok {
		return &corruptError{cause: causeText("panic: " + re.Error())}
	}
	return &corruptError{cause: "panic"}
}

// Cause is what the reader said about a file it could not read, "" when
// nothing more than the outcomes above (ErrNoText, ErrTooLarge…).
func Cause(err error) string {
	var c *corruptError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &c):
		return c.cause
	}
	for _, e := range []error{ErrUnsupported, ErrNoText, ErrEncrypted, ErrTooLarge, ErrCorrupt, ErrTimeout, ErrKilled, errPDFiumUnavailable} {
		if errors.Is(err, e) {
			return ""
		}
	}
	return causeText(err.Error())
}

// causeText is an error message on one line, within 160 characters, with
// what could come from the file's text left out ("…"): what it quotes (a
// cell's value) and the entities it names (a word after a bare "&").
func causeText(s string) string {
	var b strings.Builder
	var quote rune // the quote being skipped, or 0
	entity := false
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'' || r == '`':
			quote = r
			b.WriteRune(r)
			b.WriteString("…")
			b.WriteRune(r)
		case entity:
			if r == ';' || r == ' ' {
				entity = false
			}
		case r == '&':
			entity = true
			b.WriteString("&…;")
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case r == utf8.RuneError || r < 0x20:
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if utf8.RuneCountInString(out) > 160 {
		out = string([]rune(out)[:160]) + "…"
	}
	return out
}
