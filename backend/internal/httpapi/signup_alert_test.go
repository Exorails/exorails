package httpapi

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// recorder collects the emails a flow sends. The channel is buffered so the
// alert's own goroutine never blocks on a test that stopped reading.
type recorder struct{ sent chan mailer.Message }

func (r *recorder) Send(_ context.Context, m mailer.Message) error {
	select {
	case r.sent <- m:
	default:
	}
	return nil
}

// TestSignupAlertsStaff covers the notification staff rely on to know an
// account was created. It is sent off the request's own goroutine, so the
// test waits for it rather than assuming it already happened.
func TestSignupAlertsStaff(t *testing.T) {
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	v := testutil.Vault(t)
	cfg := testutil.Config()
	rec := &recorder{sent: make(chan mailer.Message, 8)}
	svc := service.New(cfg, st, rdb, v, rec)
	app := New(cfg, st, rdb, svc)
	c := &client{t: t, app: app}

	code, out := c.do("POST", "/v1/auth/register", map[string]any{
		"email": "ines@rivera.dev", "name": "Inès Rivera", "password": "correct horse",
	})
	if code != 201 {
		t.Fatalf("register: %d %v", code, out)
	}

	deadline := time.After(10 * time.Second)
	for {
		select {
		case m := <-rec.sent:
			if !strings.HasPrefix(m.Subject, "New Exorails signup") {
				continue // the confirmation sent to the new account
			}
			if m.To != cfg.StaffEmails[0] {
				t.Fatalf("alert went to %q, not to staff", m.To)
			}
			for _, want := range []string{"Inès Rivera", "ines@rivera.dev", "Email and password"} {
				if !strings.Contains(m.Text, want) {
					t.Fatalf("alert does not name %q", want)
				}
			}
			return
		case <-deadline:
			t.Fatal("no signup alert reached staff")
		}
	}
}
