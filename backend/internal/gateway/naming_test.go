package gateway

import (
	"strings"
	"testing"

	"github.com/Exorails/exorails/backend/internal/model"
)

func TestInstructionsNameEveryServer(t *testing.T) {
	ec := &EnvContext{Env: model.Environment{Name: "acme"}, Servers: []ServerCtx{
		{Server: model.ToolServer{Alias: "github", Label: "GitHub"}},
		{Server: model.ToolServer{Alias: "billing-db", Label: "PostgreSQL"}},
		{Server: model.ToolServer{Alias: "docs", Label: "docs"}},
	}}
	got := instructions(ec, true)
	for _, want := range []string{`"acme"`, "Servers: billing-db (PostgreSQL), docs, github.", "two underscores"} {
		if !strings.Contains(got, want) {
			t.Fatalf("instructions %q lack %q", got, want)
		}
	}
	if strings.Contains(got, "(GitHub)") {
		t.Fatalf("a label equal to the alias is not repeated: %q", got)
	}
	if strings.Contains(instructions(ec, false), "underscores") {
		t.Fatalf("no prefix note when tools are not prefixed")
	}
	if got := instructions(&EnvContext{Env: model.Environment{Name: "empty"}}, false); strings.Contains(got, "Servers:") {
		t.Fatalf("empty environment: %q", got)
	}
}

func TestDescribeCarriesTheServerName(t *testing.T) {
	sc := &ServerCtx{Server: model.ToolServer{Alias: "billing-db", Label: "PostgreSQL"}}
	if got := describe(sc, model.ToolSnapshot{Name: "query", Description: "Run a SQL query."}); got != "Run a SQL query. [server: billing-db]" {
		t.Fatalf("describe: %q", got)
	}
	if got := describe(sc, model.ToolSnapshot{Name: "query", Description: "Query billing-db."}); got != "Query billing-db." {
		t.Fatalf("no duplicate name: %q", got)
	}
	if got := describe(sc, model.ToolSnapshot{Name: "query"}); got != "query tool of the billing-db server." {
		t.Fatalf("empty description: %q", got)
	}
}
