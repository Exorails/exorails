package worker

import (
	"context"
	"math"
	"time"

	"github.com/Exorails/exorails/backend/internal/mailer"
)

// Reminder windows before an environment URL expires.
const (
	keyReminderFirst  = 14 * 24 * time.Hour
	keyReminderSecond = 3 * 24 * time.Hour
)

// keyExpiry emails the holder of an environment URL about to expire: once
// two weeks before, once more three days before. Opening the environment
// after expiry issues a fresh URL, so the email only has to say so.
func (w *Worker) keyExpiry(ctx context.Context) (any, error) {
	keys, err := w.st.URLKeysToRemind(ctx, keyReminderFirst, keyReminderSecond, 500)
	if err != nil {
		return nil, err
	}
	sent, failed := 0, 0
	for _, k := range keys {
		if ctx.Err() != nil {
			break
		}
		days := int(math.Ceil(time.Until(*k.ExpiresAt).Hours() / 24))
		link := w.cfg.PublicAppURL + "/gateways/" + k.EnvSlug
		if err := w.svc.Mailer.Send(ctx, mailer.URLExpiring(k.UserEmail, k.EnvName, k.ExpiresAt.UTC().Format("2 January 2006"), days, link)); err != nil {
			failed++
			continue
		}
		if err := w.st.MarkKeyExpiryNotified(ctx, k.ID); err != nil {
			failed++
			continue
		}
		sent++
	}
	return map[string]any{"sent": sent, "failed": failed}, nil
}
