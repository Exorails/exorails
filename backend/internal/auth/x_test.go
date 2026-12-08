package auth

import (
	"net/url"
	"strings"
	"testing"
)

// TestXStartCarriesPKCEAndScopes covers what a wrong authorize URL costs: X
// refuses the exchange later, with nothing useful in the message. The
// verifier has to be kept for the callback, and the email scope has to be
// asked for or the profile comes back without an address.
func TestXStartCarriesPKCEAndScopes(t *testing.T) {
	x := NewX("client", "secret", "https://api.exorails.net/v1/auth/x/callback")
	att, err := x.Start(t.Context(), "state-123")
	if err != nil {
		t.Fatal(err)
	}
	if att.Key != "state-123" {
		t.Fatalf("attempt key = %q, want the state", att.Key)
	}
	if len(att.Secret) < 43 {
		t.Fatalf("PKCE verifier looks too short: %d chars", len(att.Secret))
	}
	u, err := url.Parse(att.RedirectURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if got := q.Get("code_challenge_method"); got != "S256" {
		t.Fatalf("code_challenge_method = %q, want S256", got)
	}
	if q.Get("code_challenge") == "" || q.Get("code_challenge") == att.Secret {
		t.Fatal("the challenge must be the hash of the verifier, not the verifier")
	}
	for _, scope := range []string{"users.read", "users.email"} {
		if !strings.Contains(q.Get("scope"), scope) {
			t.Fatalf("scope %q missing from %q", scope, q.Get("scope"))
		}
	}
	if q.Get("redirect_uri") != "https://api.exorails.net/v1/auth/x/callback" {
		t.Fatalf("redirect_uri = %q", q.Get("redirect_uri"))
	}
}

// TestXSatisfiesSocial keeps the provider interchangeable with the others,
// since the handlers only ever see the interface.
func TestXSatisfiesSocial(t *testing.T) {
	var _ Social = (*X)(nil)
	var _ Social = (*Provider)(nil)
	if got := NewX("k", "s", "https://api.exorails.net/v1/auth/x/callback").ID(); got != "x" {
		t.Fatalf("ID() = %q", got)
	}
}
