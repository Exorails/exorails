package gateway

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Exorails/exorails/backend/internal/model"
)

// TestSkillIsServedAsAToolAndCostsNothing covers the whole promise: an
// attached skill shows up in the agent's tool list under the fixed prefix,
// its call returns the body, the instructions mention it, and loading it
// does not move the plan's call counter.
func TestSkillIsServedAsAToolAndCostsNothing(t *testing.T) {
	up := fakeUpstream(t)
	gw, _, fx := setup(t, up.URL)
	ctx := context.Background()

	sk := &model.Skill{Source: model.SkillSourceExorails, Slug: "reconcile-invoices", Name: "Reconcile invoices",
		Description: "How to reconcile invoices against the ledger.", Body: "# Reconcile\n\n1. Query the ledger.\n2. Compare.", Active: true, Sort: 10}
	if err := fx.st.CreateSkill(ctx, sk); err != nil {
		t.Fatal(err)
	}
	if err := fx.st.AttachSkill(ctx, fx.env.ID, sk.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := fx.st.BumpEnvConfig(ctx, fx.env.ID); err != nil {
		t.Fatal(err)
	}
	settle(t, gw, fx.env.ID)

	before, _ := gw.usage.count(ctx, fx.org.ID)
	sess := connect(t, fx.url)
	tools, err := sess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var found *mcp.Tool
	for _, tl := range tools.Tools {
		if tl.Name == "skill__reconcile-invoices" {
			found = tl
		}
	}
	if found == nil {
		names := make([]string, 0, len(tools.Tools))
		for _, tl := range tools.Tools {
			names = append(names, tl.Name)
		}
		t.Fatalf("skill tool missing from %v", names)
	}
	if !strings.Contains(found.Description, "How to reconcile invoices") || found.Annotations == nil || !found.Annotations.ReadOnlyHint {
		t.Fatalf("tool card: %q %+v", found.Description, found.Annotations)
	}

	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "skill__reconcile-invoices", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(got, "1. Query the ledger.") {
		t.Fatalf("body: %q", got)
	}
	if after, _ := gw.usage.count(ctx, fx.org.ID); after != before {
		t.Fatalf("loading a skill moved the call counter from %d to %d", before, after)
	}

	// Disabled: gone from the list at the next configuration version.
	if err := fx.st.SetEnvSkillEnabled(ctx, fx.env.ID, sk.ID, false); err != nil {
		t.Fatal(err)
	}
	_ = fx.st.BumpEnvConfig(ctx, fx.env.ID)
	settle(t, gw, fx.env.ID)
	sess2 := connect(t, fx.url)
	tools2, err := sess2.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools2.Tools {
		if tl.Name == "skill__reconcile-invoices" {
			t.Fatal("a disabled skill is still served")
		}
	}
}

// TestSkillBodyIsRedacted covers a customer pasting a credential into their
// own skill: the value must not reach every session verbatim.
func TestSkillBodyIsRedacted(t *testing.T) {
	up := fakeUpstream(t)
	gw, _, fx := setup(t, up.URL)
	ctx := context.Background()
	fakeKey := "sk_" + "live_51H4" + strings.Repeat("x", 28)
	sk := &model.Skill{Source: model.SkillSourceCustom, OrgID: &fx.org.ID, Slug: "leaky", Name: "Leaky", Description: "Has a key in it.",
		Body: "Use Authorization: Bearer " + fakeKey + " when calling.", Active: true, Sort: 100}
	if err := fx.st.CreateSkill(ctx, sk); err != nil {
		t.Fatal(err)
	}
	_ = fx.st.AttachSkill(ctx, fx.env.ID, sk.ID, nil)
	_ = fx.st.BumpEnvConfig(ctx, fx.env.ID)
	settle(t, gw, fx.env.ID)

	sess := connect(t, fx.url)
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "skill__leaky", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Content[0].(*mcp.TextContent).Text; strings.Contains(got, fakeKey[:12]) {
		t.Fatalf("the key reached the agent: %q", got)
	}
}
