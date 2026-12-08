package redact

import (
	"strings"
	"testing"
)

func TestString(t *testing.T) {
	cases := map[string]string{
		"Authorization: Bearer ghp_abcdefghijklmnopqrstuvwxyz1234": "ghp_",
		"token=sk_live_abcdefghijklmnop":                           "sk_live_",
		"postgres://user:hunter2@db.example.com/x":                 "hunter2",
		"key k_0123456789abcdef0123456789abcdef leaked":            "k_0123",
		"xoxb-123456789012-abcdefghijk":                            "xoxb-",
	}
	for in, must := range cases {
		out := String(in)
		if strings.Contains(out, must) || !strings.Contains(out, "[redacted]") {
			t.Errorf("%q -> %q", in, out)
		}
	}
	if String("plain text with no secrets") != "plain text with no secrets" {
		t.Error("should not touch plain text")
	}
}

func TestValues(t *testing.T) {
	out := Values("upstream said: invalid key SuperSecret99", []string{"SuperSecret99"})
	if strings.Contains(out, "SuperSecret99") {
		t.Fatal(out)
	}
}

// Shapes the connectors accept that used to pass through untouched. The
// exact-value pass is the real defence, but this is what stands when the
// value is not in hand — a pooled upstream, a driver quoting itself.
func TestStringCoversTheConnectorCredentialShapes(t *testing.T) {
	cases := map[string]string{
		// A MySQL DSN in the driver's own form carries no scheme.
		"dial user:hunter2@tcp(db.internal:3306)/app failed": "hunter2",
		"user:s3cr3t@unix(/var/run/mysqld.sock)/app":         "s3cr3t",
		// The pair form the S3 connector accepts.
		"creds AKIAIOSFODNN7EXAMPLE:wJalrXUtnFEMIK7MDENGbPxRfiCYEXAMPLEKEY rejected": "wJalr",
		// A private key echoed by a driver, wrapped or flattened.
		"key -----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaAAA\nAAAA\n-----END OPENSSH PRIVATE KEY----- bad": "b3BlbnNzaA",
		// Header schemes other than Bearer.
		"ApiKey ZmFrZS1lbGFzdGljLWtleQ== refused": "ZmFrZS1lbGFzdGlj",
		"Basic dXNlcjpwYXNzd29yZA== refused":      "dXNlcjpwYXNz",
		// Machine and enrolment tokens of our own.
		"agent exm_0123456789abcdef0123456789abcdef": "exm_0123",
		"token exe_0123456789abcdef0123456789abcdef": "exe_0123",
	}
	for in, must := range cases {
		out := String(in)
		if strings.Contains(out, must) {
			t.Errorf("%q -> %q still contains %q", in, out, must)
		}
		if !strings.Contains(out, "[redacted") {
			t.Errorf("%q -> %q was not marked as redacted", in, out)
		}
	}
	// Ordinary text is left alone: an over-eager redactor hides the error.
	for _, plain := range []string{
		"connection refused",
		"relation \"users\" does not exist",
		"dial tcp 10.0.1.12:5432: i/o timeout",
	} {
		if got := String(plain); got != plain {
			t.Errorf("plain text was redacted: %q -> %q", plain, got)
		}
	}
}
