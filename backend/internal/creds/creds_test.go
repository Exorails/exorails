package creds_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Exorails/exorails/backend/internal/creds"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/testutil"
	"github.com/Exorails/exorails/backend/internal/vault"
)

// TestDEKSurvivesACachedEnvironment covers the shape an environment has when
// the gateway serves it from Redis rather than the database: model.Environment
// hides the wrapped key and its version from JSON, so both come back zeroed.
// The resolver has to read that row back rather than ask the vault for key
// version 0, which no vault has.
func TestDEKSurvivesACachedEnvironment(t *testing.T) {
	ctx := context.Background()
	_, st := testutil.DB(t)
	rdb := testutil.Redis(t)
	v := testutil.Vault(t)
	r := creds.New(v, nil, st, rdb)

	user, err := st.CreateUser(ctx, "ines@rivera.dev", "Inès", nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	org, err := st.CreateOrg(ctx, "Rivera", "personal", user.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The DEK is bound to the environment id, so the id is minted first.
	envID := ids.NewString()
	wrapped, version, err := v.NewDEK(envID)
	if err != nil {
		t.Fatal(err)
	}
	env, err := st.InsertEnvironment(ctx, envID, org.ID, "Prod", "prod", wrapped, version)
	if err != nil {
		t.Fatal(err)
	}

	dek, err := r.DEK(env)
	if err != nil {
		t.Fatalf("DEK from a database row: %v", err)
	}
	want := "postgres://ines@db.internal:5432/app"
	ct, err := vault.EncryptSecret(dek, env.ID, "DATABASE_URL", []byte(want))
	if err != nil {
		t.Fatal(err)
	}
	secret, err := st.CreateSecret(ctx, env.ID, "DATABASE_URL", ct, user.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Round-trip the environment the way the gateway's Redis cache does.
	blob, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	var cached model.Environment
	if err := json.Unmarshal(blob, &cached); err != nil {
		t.Fatal(err)
	}
	if len(cached.DEKWrapped) != 0 || cached.KeyVersion != 0 {
		t.Fatal("model.Environment must keep the wrapped key out of JSON")
	}

	// A resolver with nothing warm: a replica that has just read the
	// configuration out of the cache and holds no unwrapped key.
	cold := creds.New(v, nil, st, rdb)
	got, err := cold.SecretValue(&cached, secret)
	if err != nil {
		t.Fatalf("secret of a cached environment: %v", err)
	}
	if string(got) != want {
		t.Fatalf("secret round-trip: got %q, want %q", got, want)
	}
}
