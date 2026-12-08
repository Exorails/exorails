package store_test

import (
	"context"
	"testing"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// An environment's daily rollups of the last days, oldest first; older days
// are left out.
func TestEnvDailyStats(t *testing.T) {
	pool, st := testutil.DB(t)
	ctx := context.Background()
	user, err := st.CreateUser(ctx, "stats@lindqvist.dev", "Stats", nil, true, false)
	if err != nil {
		t.Fatal(err)
	}
	org, err := st.CreateOrg(ctx, "Stats", "personal", user.ID)
	if err != nil {
		t.Fatal(err)
	}
	env, err := st.InsertEnvironment(ctx, ids.NewString(), org.ID, "Stats", "stats", []byte("dek"), 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, ago := range []int{40, 10, 0} {
		if _, err := pool.Exec(ctx, `insert into env_daily_stats (env_id, day, calls, errors) values ($1, current_date - $2::int, $3, 1)`, env.ID, ago, 100+ago); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.EnvDailyStats(ctx, env.ID, 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Calls != 110 || got[1].Calls != 100 || !got[0].Day.Before(got[1].Day) {
		t.Fatalf("last 30 days: %+v", got)
	}
	if got, err := st.EnvDailyStats(ctx, env.ID, 60); err != nil || len(got) != 3 {
		t.Fatalf("last 60 days: %d %v", len(got), err)
	}
}
