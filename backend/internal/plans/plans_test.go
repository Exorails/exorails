package plans

import (
	"encoding/json"
	"testing"

	"github.com/Exorails/exorails/backend/internal/model"
)

func plan(code string, overage, unlimited bool, included int64, block, base, seatIncl, seatExtra int) model.PlanDefinition {
	f, _ := json.Marshal(model.PlanFeatures{Overage: overage, UnlimitedCalls: unlimited, SpendCap: overage})
	return model.PlanDefinition{Code: code, IncludedCalls: included, BlockSize: 100000, BlockCents: block, BaseCentsMonthly: base, BaseCentsYearly: base * 10, IncludedSeats: seatIncl, ExtraSeatCents: seatExtra, Features: f}
}

func TestFreeCapIsIncluded(t *testing.T) {
	l := Effective(plan("free", false, false, 10000, 0, 0, 1, 0), model.Org{BillingInterval: "month"}, nil, 1)
	if l.CallCap != 10000 || !l.Allows(9999) || l.Allows(10000) {
		t.Fatalf("free cap: %+v", l)
	}
}

func TestProNoCapUnlimited(t *testing.T) {
	l := Effective(plan("pro", true, false, 100000, 500, 1200, 1, 0), model.Org{BillingInterval: "month"}, nil, 1)
	if l.CallCap != Unlimited {
		t.Fatalf("expected unlimited, got %d", l.CallCap)
	}
	if ProjectedCents(l, 250000) != 1200+2*500 {
		t.Fatalf("projection: %d", ProjectedCents(l, 250000))
	}
}

func TestSpendCap(t *testing.T) {
	capCents := int64(2000) // $20: base 12 + one block of $5 (=17), not two (22)
	l := Effective(plan("pro", true, false, 100000, 500, 1200, 1, 0), model.Org{BillingInterval: "month", SpendCapCents: &capCents}, nil, 1)
	if l.CallCap != 200000 {
		t.Fatalf("cap calls: %d", l.CallCap)
	}
	// Team with an extra seat eats into the budget.
	capTeam := int64(6000) // 49 base + 8 seat = 57; 3 left → 0 blocks
	l = Effective(plan("team", true, false, 500000, 400, 4900, 5, 800), model.Org{BillingInterval: "month", SpendCapCents: &capTeam}, nil, 6)
	if l.CallCap != 500000 || l.ExtraSeats != 1 {
		t.Fatalf("team cap: %+v", l)
	}
}

func TestOverrides(t *testing.T) {
	v := int64(50)
	l := Effective(plan("free", false, false, 10000, 0, 0, 1, 0), model.Org{}, []model.OrgLimitOverride{{Field: FieldMaxEnvs, ValueInt: &v}}, 1)
	if l.MaxEnvs != 50 || len(l.Overridden) != 1 {
		t.Fatalf("override: %+v", l)
	}
}

func TestBlocks(t *testing.T) {
	if Blocks(100000, 100000, 100000) != 0 || Blocks(100001, 100000, 100000) != 1 || Blocks(300000, 100000, 100000) != 2 {
		t.Fatal("blocks")
	}
}

// An override of a field the plans no longer have (the knowledge limits of
// Clemali) changes nothing and is not reported as overridden.
func TestUnknownOverrideIgnored(t *testing.T) {
	p := plan("free", false, false, 10000, 0, 0, 1, 0)
	docs := int64(1000)
	l := Effective(p, model.Org{}, []model.OrgLimitOverride{{Field: "max_knowledge_docs", ValueInt: &docs}}, 1)
	if len(l.Overridden) != 0 || l.IncludedCalls != 10000 {
		t.Fatalf("unknown override applied: %+v", l)
	}
}
