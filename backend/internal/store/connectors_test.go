package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/store"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

func TestConnectorMonitoringQueries(t *testing.T) {
	_, st := testutil.DB(t)
	ctx := context.Background()

	user, err := st.CreateUser(ctx, "ola@acme.dev", "Ola", nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	org, err := st.CreateOrg(ctx, "Acme", "personal", user.ID)
	if err != nil {
		t.Fatal(err)
	}
	env, err := st.CreateEnvironment(ctx, org.ID, "Prod", "prod", []byte("x"), 1)
	if err != nil {
		t.Fatal(err)
	}
	pg := "postgres"
	ts, err := st.CreateToolServer(ctx, store.NewToolServer{EnvID: env.ID, Alias: "db", Label: "PostgreSQL", AuthMode: model.AuthConnector, Kind: model.KindConnector, Connector: &pg, ConnectorConfig: json.RawMessage(`{"readOnly":true}`)})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetToolServerProbe(ctx, ts.ID, model.ToolStatusOK, "", []model.ToolSnapshot{{Name: "query"}}); err != nil {
		t.Fatal(err)
	}
	rd := "redis"
	ts2, _ := st.CreateToolServer(ctx, store.NewToolServer{EnvID: env.ID, Alias: "cache", Label: "Redis", AuthMode: model.AuthConnector, Kind: model.KindConnector, Connector: &rd})
	_ = st.SetToolServerStatus(ctx, ts2.ID, model.ToolStatusUnreachable, "connection refused")

	now := time.Now()
	rows := []model.Call{
		{TS: now, OrgID: org.ID, EnvID: env.ID, ToolServerID: &ts.ID, ToolName: "query", Status: model.CallOK, LatencyMs: 10},
		{TS: now, OrgID: org.ID, EnvID: env.ID, ToolServerID: &ts.ID, ToolName: "query", Status: model.CallOK, LatencyMs: 30},
		{TS: now, OrgID: org.ID, EnvID: env.ID, ToolServerID: &ts.ID, ToolName: "query", Status: model.CallError, LatencyMs: 50},
	}
	if _, err := st.InsertCalls(ctx, rows); err != nil {
		t.Fatal(err)
	}

	stats, err := st.ConnectorTypeStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byType := map[string]store.ConnectorTypeStat{}
	for _, s := range stats {
		byType[s.Connector] = s
	}
	pgStat, ok := byType["postgres"]
	if !ok || pgStat.Instances != 1 || pgStat.OK != 1 || pgStat.Calls24h != 3 || pgStat.Errors24h != 1 || pgStat.Orgs != 1 {
		t.Fatalf("postgres stat: %+v", pgStat)
	}
	if pgStat.P95Ms < 30 || pgStat.AvgMs <= 0 {
		t.Fatalf("postgres latency: p95=%d avg=%f", pgStat.P95Ms, pgStat.AvgMs)
	}
	rdStat, ok := byType["redis"]
	if !ok || rdStat.Instances != 1 || rdStat.Unreachable != 1 || rdStat.Calls24h != 0 {
		t.Fatalf("redis stat: %+v", rdStat)
	}

	issues, err := st.ConnectorInstances(ctx, store.ConnectorInstanceFilter{Status: "issues"})
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 1 || issues[0].Connector != "redis" || issues[0].Status != model.ToolStatusUnreachable || issues[0].OrgName != "Acme" {
		t.Fatalf("issues: %+v", issues)
	}
	all, _ := st.ConnectorInstances(ctx, store.ConnectorInstanceFilter{})
	if len(all) != 2 || all[0].Status != model.ToolStatusUnreachable {
		t.Fatalf("all instances (unhealthy first): %+v", all)
	}
	pgInst, _ := st.ConnectorInstances(ctx, store.ConnectorInstanceFilter{Connector: "postgres"})
	if len(pgInst) != 1 || pgInst[0].Calls24h != 3 || pgInst[0].Errors24h != 1 {
		t.Fatalf("postgres instance: %+v", pgInst)
	}
}

// TestSetConnectorConfigRefusesScoped: options carrying "scoped" (the
// knowledge mode of Clemali) are refused and nothing is written; any other
// options replace the stored ones and drop a "scoped" key a row may still
// hold; a probe's facts never bring it back either.
func TestSetConnectorConfigRefusesScoped(t *testing.T) {
	pool, st := testutil.DB(t)
	ctx := context.Background()
	user, _ := st.CreateUser(ctx, "ola@acme.dev", "Ola", nil, false, false)
	org, _ := st.CreateOrg(ctx, "Acme", "personal", user.ID)
	env, err := st.CreateEnvironment(ctx, org.ID, "Prod", "prod", []byte("x"), 1)
	if err != nil {
		t.Fatal(err)
	}
	gd := "gdrive"
	ts, err := st.CreateToolServer(ctx, store.NewToolServer{EnvID: env.ID, Alias: "drive", Label: "Google Drive", AuthMode: model.AuthOAuth, Kind: model.KindConnector, Connector: &gd,
		ConnectorConfig: json.RawMessage(`{"readOnly":true,"maxResults":20}`)})
	if err != nil {
		t.Fatal(err)
	}
	stored := func() map[string]any {
		t.Helper()
		fresh, err := st.ToolServerByID(ctx, env.ID, ts.ID)
		if err != nil {
			t.Fatal(err)
		}
		return fresh.ConnectorOptions()
	}
	for _, cfg := range []string{`{"scoped":true}`, `{"readOnly":true,"scoped":false}`, `{"scoped":null}`} {
		if err := st.SetConnectorConfig(ctx, env.ID, ts.ID, json.RawMessage(cfg)); !errors.Is(err, store.ErrScopedConfig) {
			t.Fatalf("%s: %v, want ErrScopedConfig", cfg, err)
		}
	}
	if got := stored(); got["maxResults"] != float64(20) || got["scoped"] != nil {
		t.Fatalf("a refused write changed the options: %v", got)
	}
	if err := st.SetConnectorConfig(ctx, env.ID, ts.ID, json.RawMessage(`[1]`)); err == nil {
		t.Fatal("options that are not an object were accepted")
	}

	// A row that still carries scoped loses it at the next write.
	if _, err := pool.Exec(ctx, `update tool_servers set connector_config = connector_config || '{"scoped": true}' where id = $1`, ts.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.SetConnectorConfig(ctx, env.ID, ts.ID, json.RawMessage(`{"readOnly":true,"maxResults":10}`)); err != nil {
		t.Fatal(err)
	}
	if got := stored(); got["maxResults"] != float64(10) || got["scoped"] != nil {
		t.Fatalf("after a write: %v", got)
	}
	if err := st.MergeConnectorConfig(ctx, env.ID, ts.ID, map[string]any{"account": "ola@acme.dev", "scoped": true}); err != nil {
		t.Fatal(err)
	}
	if got := stored(); got["account"] != "ola@acme.dev" || got["scoped"] != nil {
		t.Fatalf("after a merge: %v", got)
	}
}
