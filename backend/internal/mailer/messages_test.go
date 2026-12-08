package mailer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// all returns every transactional email with representative content.
func all() map[string]Message {
	// Deliberately low-entropy: a fixture that looks like a real token trips
	// the secret scanner on every commit.
	const link = "https://app.exorails.net/magic?token=example-token-for-tests"
	return map[string]Message{
		"verify-email":           VerifyEmail("mara@lindqvist.dev", link),
		"sign-in-link":           MagicLink("mara@lindqvist.dev", link),
		"reset-password":         ResetPassword("mara@lindqvist.dev", link),
		"team-invite":            Invite("ines@rivera.dev", "Acme", "Mara Lindqvist", link),
		"free-exhausted":         FreeExhausted("mara@lindqvist.dev", link),
		"spend-cap":              SpendCapReached("mara@lindqvist.dev", "$20.00", link),
		"url-expiring":           URLExpiring("mara@lindqvist.dev", "acme-api", "6 December 2026", 3, link),
		"grant-expired":          GrantExpired("mara@lindqvist.dev", "Linear", "acme-api", link),
		"connection-expired":     ConnectionExpired("mara@lindqvist.dev", "Gmail", "acme-support", link),
		"payment-failed":         PaymentFailed("mara@lindqvist.dev", link),
		"lead-received":          LeadReceived("staff@exorails.net", "Mara Lindqvist", "mara@acme.dev", "Acme", "50 to 200", "We run support for twelve brands."),
		"signup-received":        SignupReceived("staff@exorails.net", "Mara Lindqvist", "mara@lindqvist.dev", "GitHub"),
		"environments-suspended": EnvironmentsSuspended("mara@lindqvist.dev", link),
		"authorizer-left":        AuthorizerLeft("mara@lindqvist.dev", "Ines Rivera", []string{"Google Drive in payroll", "Linear in acme-api"}, link),
		"authorizer-transferred": AuthorizerTransferred("mara@lindqvist.dev", "Ines Rivera", "Mara Lindqvist", []string{"Google Drive in payroll"}, link),
		"job-failing":            JobFailing("staff@exorails.net", "probes", "upstream timeout", 2, link),
	}
}

// TestEveryEmailIsWellFormed checks what a broken template would cost: a
// clipped message, an empty subject line, a preview pane showing markup.
func TestEveryEmailIsWellFormed(t *testing.T) {
	for name, m := range all() {
		t.Run(name, func(t *testing.T) {
			if m.Subject == "" || m.To == "" {
				t.Fatal("subject and recipient are required")
			}
			if m.Text == "" {
				t.Fatal("no plain-text part")
			}
			// Gmail clips a message past ~102 KB and hides the footer behind
			// a "view entire message" link.
			if len(m.HTML) > 102400 {
				t.Fatalf("HTML is %d bytes, past Gmail's clipping limit", len(m.HTML))
			}
			for _, want := range []string{"<!DOCTYPE html", "</html>", markTable, wordTable, "Exorails"} {
				if !strings.Contains(m.HTML, want) {
					t.Fatalf("missing %.40s…", want)
				}
			}
			if strings.Count(m.HTML, "<h1") != 1 {
				t.Fatal("an email carries exactly one headline")
			}
			// The plain-text part is what a text-only client shows: it must
			// carry no markup of its own.
			if strings.Contains(m.Text, "<td") || strings.Contains(m.Text, "<p ") {
				t.Fatal("markup leaked into the text part")
			}
		})
	}
}

// TestContentIsEscaped covers the fields a stranger controls: an
// organization name, an inviter's name, a company on the contact form.
func TestContentIsEscaped(t *testing.T) {
	evil := `Acme<script>alert("x")</script>`
	for name, m := range map[string]Message{
		"invite": Invite("ines@rivera.dev", evil, evil, "https://app.exorails.net/i/1"),
		"lead":   LeadReceived("staff@exorails.net", evil, evil, evil, evil, evil),
		"grant":  GrantExpired("mara@lindqvist.dev", evil, evil, "https://app.exorails.net/e/1"),
		"conn":   ConnectionExpired("mara@lindqvist.dev", evil, evil, "https://app.exorails.net/e/1"),
		"signup": SignupReceived("staff@exorails.net", evil, "mara@lindqvist.dev", evil),
		"left":   AuthorizerLeft("mara@lindqvist.dev", evil, []string{evil}, "https://app.exorails.net/gateways"),
		"handed": AuthorizerTransferred("mara@lindqvist.dev", evil, evil, []string{evil}, "https://app.exorails.net/gateways"),
	} {
		if strings.Contains(m.HTML, "<script>") {
			t.Fatalf("%s: unescaped markup reached the HTML part", name)
		}
		if !strings.Contains(m.HTML, "&lt;script&gt;") {
			t.Fatalf("%s: expected the name to survive, escaped", name)
		}
	}
}

// TestWriteSamples dumps the rendered emails for eyeballing:
//
//	MAILER_SAMPLES=/tmp/mails go test ./internal/mailer -run TestWriteSamples
func TestWriteSamples(t *testing.T) {
	dir := os.Getenv("MAILER_SAMPLES")
	if dir == "" {
		t.Skip("set MAILER_SAMPLES to a directory to write the samples")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, m := range all() {
		if err := os.WriteFile(filepath.Join(dir, name+".html"), []byte(m.HTML), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".txt"), []byte(m.Subject+"\n\n"+m.Text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("wrote %d emails to %s", len(all()), dir)
}

// TestSendThroughResend is the smoke test for the real transport: it proves
// the key, the verified domain and the rendering in an actual inbox.
//
//	RESEND_API_KEY=… RESEND_TEST_TO=you@example.com \
//	  go test ./internal/mailer -run TestSendThroughResend -v
func TestSendThroughResend(t *testing.T) {
	key, to := os.Getenv("RESEND_API_KEY"), os.Getenv("RESEND_TEST_TO")
	if key == "" || to == "" {
		t.Skip("set RESEND_API_KEY and RESEND_TEST_TO to send a real email")
	}
	from := os.Getenv("MAIL_FROM")
	if from == "" {
		from = "Exorails <no-reply@exorails.net>"
	}
	r := &Resend{APIKey: key, From: from}
	for name, m := range all() {
		m.To = to
		m.Subject = "[test] " + m.Subject
		if err := r.Send(context.Background(), m); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		t.Logf("sent %s", name)
	}
}
