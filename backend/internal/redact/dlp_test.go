package redact

import (
	"strings"
	"testing"
)

func TestApplyDLP_CreditCardsAndIBAN(t *testing.T) {
	// Well-known Stripe/ISO test numbers (pass Luhn & Mod-97-10).
	in := "Customer card 4242-4242-4242-4242 and IBAN DE89 3704 0044 0532 0130 00, order 1234567890123456, mail alice@example.com"
	pol := DefaultDLPPolicy()
	res := ApplyDLP(in, pol)
	if res.Blocked {
		t.Fatalf("expected redact mode, got blocked")
	}
	if res.Redactions != 2 {
		t.Fatalf("expected 2 redactions (card + IBAN), got %d: %q", res.Redactions, res.Text)
	}
	if strings.Contains(res.Text, "4242") {
		t.Fatalf("card number leaked: %q", res.Text)
	}
	if strings.Contains(res.Text, "DE89") {
		t.Fatalf("IBAN leaked: %q", res.Text)
	}
	// Non-Luhn 16-digit order number must stay intact.
	if !strings.Contains(res.Text, "1234567890123456") {
		t.Fatalf("non-card numeric ID was falsely redacted: %q", res.Text)
	}
	// Emails are off by default.
	if !strings.Contains(res.Text, "alice@example.com") {
		t.Fatalf("email should stay when Emails=false: %q", res.Text)
	}

	// Enable emails + custom regex + block mode.
	pol.Emails = true
	pol.CustomPatterns = []string{`INTERNAL-[0-9]{4}`}
	pol.Mode = DLPModeBlock
	resBlock := ApplyDLP("code INTERNAL-9921 for alice@example.com", pol)
	if !resBlock.Blocked || resBlock.Redactions != 2 || resBlock.Text != "" {
		t.Fatalf("expected blocked output with 2 hits, got %+v", resBlock)
	}
}

func TestNormalizeDLP_Validation(t *testing.T) {
	if _, err := NormalizeDLP(DLPPolicy{Mode: "invalid"}); err == nil {
		t.Fatal("expected error for invalid mode")
	}
	if _, err := NormalizeDLP(DLPPolicy{CustomPatterns: []string{"[unclosed"}}); err == nil {
		t.Fatal("expected error for invalid regex")
	}
	p, err := NormalizeDLP(DLPPolicy{Secrets: true, CustomPatterns: []string{"  PROJ-[0-9]+  ", ""}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p.Mode != DLPModeRedact || len(p.CustomPatterns) != 1 || p.CustomPatterns[0] != "PROJ-[0-9]+" {
		t.Fatalf("unexpected normalized policy: %+v", p)
	}
}
