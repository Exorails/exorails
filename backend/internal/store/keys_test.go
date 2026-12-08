package store_test

import (
	"context"
	"os"
	"testing"
	"time"
	_ "time/tzdata" // Europe/Paris wherever the test runs

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// The reminder query returns each expiring URL twice at most: once inside
// the first window, once more inside the second.
func TestURLKeysToRemind(t *testing.T) {
	pool, st := testutil.DB(t)
	ctx := context.Background()
	user, err := st.CreateUser(ctx, "remind@lindqvist.dev", "Remind", nil, true, false)
	if err != nil {
		t.Fatal(err)
	}
	org, err := st.CreateOrg(ctx, "Remind", "personal", user.ID)
	if err != nil {
		t.Fatal(err)
	}
	env, err := st.InsertEnvironment(ctx, ids.NewString(), org.ID, "Remind", "remind", []byte("dek"), 1)
	if err != nil {
		t.Fatal(err)
	}
	mk := func(exp time.Duration) string {
		tok := ids.NewEnvKeyToken()
		at := time.Now().Add(exp)
		k, err := st.CreateEnvKey(ctx, env.ID, &user.ID, "url", ids.Hash(tok), ids.Prefix(tok), "", nil, nil, &at)
		if err != nil {
			t.Fatal(err)
		}
		return k.ID
	}
	soon := mk(10 * 24 * time.Hour) // inside the first window
	mk(40 * 24 * time.Hour)         // outside the first window: not yet
	_ = mk(-time.Hour)              // already expired: no email
	never := ids.NewEnvKeyToken()   // no expiry: no email
	if _, err := st.CreateEnvKey(ctx, env.ID, &user.ID, "url", ids.Hash(never), ids.Prefix(never), "", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	first, second := 14*24*time.Hour, 3*24*time.Hour

	due, err := st.URLKeysToRemind(ctx, first, second, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].ID != soon || due[0].UserEmail != "remind@lindqvist.dev" || due[0].EnvSlug != "remind" {
		t.Fatalf("first pass: %+v", due)
	}
	if err := st.MarkKeyExpiryNotified(ctx, soon); err != nil {
		t.Fatal(err)
	}
	if due, _ := st.URLKeysToRemind(ctx, first, second, 100); len(due) != 0 {
		t.Fatalf("notified key listed again: %+v", due)
	}

	// Two days before expiry, with the first reminder sent well before the
	// key entered the second window (and over a day ago): remind once more.
	twoDays := time.Now().Add(2 * 24 * time.Hour)
	if err := st.SetEnvKeyExpiry(ctx, soon, &twoDays); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `update environment_keys set expiry_notified_at = now() - interval '48 hours' where id = $1`, soon); err != nil {
		t.Fatal(err)
	}
	due, _ = st.URLKeysToRemind(ctx, first, second, 100)
	if len(due) != 1 || due[0].ID != soon {
		t.Fatalf("second reminder: %+v", due)
	}
	if err := st.MarkKeyExpiryNotified(ctx, soon); err != nil {
		t.Fatal(err)
	}
	if due, _ := st.URLKeysToRemind(ctx, first, second, 100); len(due) != 0 {
		t.Fatalf("third reminder must not happen: %+v", due)
	}

	// Re-timing counts from creation and forgets past reminders. It touches
	// the three keys that still work, never the one already expired.
	hashes, err := st.RetimeURLKeys(ctx, env.ID, 1)
	if err != nil || len(hashes) != 3 {
		t.Fatalf("retime: %v %d", err, len(hashes))
	}
	k, err := st.EnvKeyByHash(ctx, hashes[0])
	if err != nil || k.ExpiresAt == nil || k.ExpiryNotifiedAt != nil {
		t.Fatalf("retimed key: %+v %v", k, err)
	}
	if hashes, _ = st.RetimeURLKeys(ctx, env.ID, 0); len(hashes) != 3 {
		t.Fatalf("retime to never: %d", len(hashes))
	}
	if k, _ := st.EnvKeyByHash(ctx, hashes[0]); k.ExpiresAt != nil {
		t.Fatalf("never: %v", k.ExpiresAt)
	}

	// A URL left to expire stays dead: changing the lifetime, and above all
	// setting it to "never", must not bring a discarded address back.
	dead := ids.NewEnvKeyToken()
	past := time.Now().Add(-48 * time.Hour)
	if _, err := st.CreateEnvKey(ctx, env.ID, &user.ID, "url", ids.Hash(dead), ids.Prefix(dead), "", nil, nil, &past); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RetimeURLKeys(ctx, env.ID, 0); err != nil {
		t.Fatal(err)
	}
	if k, err := st.EnvKeyByHash(ctx, ids.Hash(dead)); err != nil || k.ExpiresAt == nil || k.ExpiresAt.After(time.Now()) {
		t.Fatalf("an expired URL came back to life: %+v %v", k, err)
	}

	// A lifetime that is already over for an old URL does not cut it now:
	// it keeps a day of grace, long enough to be emailed about.
	if _, err := pool.Exec(ctx, `update environment_keys set created_at = now() - interval '200 days' where env_id = $1`, env.ID); err != nil {
		t.Fatal(err)
	}
	hashes, err = st.RetimeURLKeys(ctx, env.ID, 30)
	if err != nil {
		t.Fatal(err)
	}
	k, err = st.EnvKeyByHash(ctx, hashes[0])
	if err != nil || k.ExpiresAt == nil {
		t.Fatalf("retimed old key: %+v %v", k, err)
	}
	if left := time.Until(*k.ExpiresAt); left < 23*time.Hour || left > 25*time.Hour {
		t.Fatalf("grace: URL expires in %s, want about %s", left, store.RetimeGrace)
	}
	if due, _ := st.URLKeysToRemind(ctx, first, second, 100); len(due) == 0 {
		t.Fatal("a URL inside its grace must still be reminded")
	}
}

// A lifetime of n days is n × 24 hours from the key's creation, as a new
// key gets it (service.KeyFor), whatever the database session's time zone:
// in one with daylight saving time, days of its calendar made a key
// re-timed across the change expire an hour early or late (TestURLLifetime
// failed in the weeks before each change on a Europe/Paris database). The
// key is created five days before the next change in Paris, so the 30
// days always cross it.
func TestRetimeCountsDaysOf24Hours(t *testing.T) {
	_, st := testutil.DB(t)
	ctx := context.Background()
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	// The next change of Paris's offset from UTC, to the hour.
	at := time.Now().Truncate(time.Hour)
	_, off := at.In(paris).Zone()
	for i := 0; ; i++ {
		if i > 24*400 {
			t.Fatal("no daylight saving change in Paris within 400 days")
		}
		at = at.Add(time.Hour)
		if _, o := at.In(paris).Zone(); o != off {
			break
		}
	}
	created := at.Add(-5 * 24 * time.Hour)

	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		url = "postgres://exorails@127.0.0.1:55432/exorails_test?sslmode=disable"
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["timezone"] = "Europe/Paris"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	paris24 := store.New(pool)
	var tz string
	if err := pool.QueryRow(ctx, `show timezone`).Scan(&tz); err != nil || tz != "Europe/Paris" {
		t.Fatalf("session time zone %q %v", tz, err)
	}

	user, err := st.CreateUser(ctx, "dst@lindqvist.dev", "Dst", nil, true, false)
	if err != nil {
		t.Fatal(err)
	}
	org, err := st.CreateOrg(ctx, "Dst", "personal", user.ID)
	if err != nil {
		t.Fatal(err)
	}
	env, err := st.InsertEnvironment(ctx, ids.NewString(), org.ID, "Dst", "dst", []byte("dek"), 1)
	if err != nil {
		t.Fatal(err)
	}
	tok := ids.NewEnvKeyToken()
	if _, err := st.CreateEnvKey(ctx, env.ID, &user.ID, "url", ids.Hash(tok), ids.Prefix(tok), "", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `update environment_keys set created_at = $2 where env_id = $1`, env.ID, created); err != nil {
		t.Fatal(err)
	}
	if _, err := paris24.RetimeURLKeys(ctx, env.ID, 30); err != nil {
		t.Fatal(err)
	}
	k, err := st.EnvKeyByHash(ctx, ids.Hash(tok))
	if err != nil || k.ExpiresAt == nil {
		t.Fatalf("retimed key: %+v %v", k, err)
	}
	if got := k.ExpiresAt.Sub(created); got != 30*24*time.Hour {
		t.Fatalf("created %s, the offset changing at %s: expires %s after its creation, want 720h", created.In(paris), at.In(paris), got)
	}
}
