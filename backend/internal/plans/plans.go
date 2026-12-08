// Package plans turns a plan definition, an organization's billing settings
// and admin overrides into the effective limits the API and the gateway
// enforce.
package plans

import (
	"fmt"
	"strings"

	"github.com/Exorails/exorails/backend/internal/model"
)

// Unlimited marks a limit with no ceiling.
const Unlimited int64 = -1

// Override field names (org_limit_overrides.field).
const (
	FieldIncludedCalls  = "included_calls"
	FieldMaxEnvs        = "max_envs"
	FieldMaxTools       = "max_tools_per_env"
	FieldMaxSkills      = "max_skills_per_env"
	FieldCallCap        = "call_cap"
	FieldRetentionHours = "call_log_retention_hours"
	FieldSeats          = "seats"
)

// Limits are the effective limits of one organization.
type Limits struct {
	PlanCode        string             `json:"planCode"`
	PlanName        string             `json:"planName"`
	IncludedCalls   int64              `json:"includedCalls"`
	BlockSize       int                `json:"blockSize"`
	BlockCents      int                `json:"blockCents"`
	BaseCents       int                `json:"baseCents"` // per month, at the org's interval
	Interval        string             `json:"interval"`
	Seats           int                `json:"seats"` // included + extra billed
	ExtraSeats      int                `json:"extraSeats"`
	MaxSeats        int64              `json:"maxSeats"` // people the plan covers; Unlimited when < 0
	ExtraSeatCents  int                `json:"extraSeatCents"`
	MaxEnvs         int64              `json:"maxEnvs"`         // Unlimited when < 0
	MaxToolsPerEnv  int64              `json:"maxToolsPerEnv"`  // Unlimited when < 0
	MaxSkillsPerEnv int64              `json:"maxSkillsPerEnv"` // Unlimited when < 0
	CallCap         int64              `json:"callCap"`         // hard stop for the month; Unlimited when < 0
	SpendCapCents   *int64             `json:"spendCapCents"`
	RetentionHours  int                `json:"retentionHours"`
	AuditDays       int                `json:"auditDays"`
	Features        model.PlanFeatures `json:"features"`
	Overridden      []string           `json:"overridden,omitempty"`
}

// SelfHostedLimits returns unrestricted limits for a self-hosted deployment
// (SELF_HOSTED=true) where operators run Exorails on their own infrastructure
// without Stripe plan caps.
func SelfHostedLimits(org model.Org, seats int) Limits {
	return Limits{
		PlanCode:        "self_hosted",
		PlanName:        "Self-Hosted",
		IncludedCalls:   0,
		Interval:        org.BillingInterval,
		Seats:           max(seats, 1),
		MaxSeats:        Unlimited,
		MaxEnvs:         Unlimited,
		MaxToolsPerEnv:  Unlimited,
		MaxSkillsPerEnv: Unlimited,
		CallCap:         Unlimited,
		RetentionHours:  30 * 24,
		AuditDays:       365,
		Features: model.PlanFeatures{
			SharedEnvs:     true,
			SSO:            true,
			AccessReview:   true,
			UnlimitedCalls: true,
			SelfHosted:     true,
			Browser:        true,
			BrowserShared:  true,
		},
	}
}

// Effective computes the limits for an org holding `seats` seats.
func Effective(p model.PlanDefinition, org model.Org, overrides []model.OrgLimitOverride, seats int) Limits {
	f := p.FeatureSet()
	l := Limits{
		PlanCode:        p.Code,
		PlanName:        p.Name,
		IncludedCalls:   p.IncludedCalls,
		BlockSize:       p.BlockSize,
		BlockCents:      p.BlockCents,
		Interval:        org.BillingInterval,
		Seats:           max(seats, p.IncludedSeats),
		ExtraSeatCents:  p.ExtraSeatCents,
		MaxEnvs:         Unlimited,
		MaxToolsPerEnv:  Unlimited,
		MaxSkillsPerEnv: Unlimited,
		SpendCapCents:   org.SpendCapCents,
		RetentionHours:  p.CallLogRetentionHours,
		AuditDays:       p.AuditRetentionDays,
		Features:        f,
	}
	if p.MaxEnvs != nil {
		l.MaxEnvs = int64(*p.MaxEnvs)
	}
	if p.MaxToolsPerEnv != nil {
		l.MaxToolsPerEnv = int64(*p.MaxToolsPerEnv)
	}
	if p.MaxSkillsPerEnv != nil {
		l.MaxSkillsPerEnv = int64(*p.MaxSkillsPerEnv)
	}
	if org.BillingInterval == "year" {
		l.BaseCents = p.BaseCentsYearly / 12
	} else {
		l.BaseCents = p.BaseCentsMonthly
	}
	if l.Seats > p.IncludedSeats {
		l.ExtraSeats = l.Seats - p.IncludedSeats
	}
	// A plan that bills people, or shares environments, has no ceiling; the
	// others cover exactly the people they include.
	l.MaxSeats = Unlimited
	if p.ExtraSeatCents == 0 && !f.SharedEnvs {
		l.MaxSeats = int64(p.IncludedSeats)
	}

	// Overrides from the admin win over the plan.
	capOverride := false
	for _, o := range overrides {
		if o.ValueInt == nil {
			continue
		}
		switch o.Field {
		case FieldIncludedCalls:
			l.IncludedCalls = *o.ValueInt
		case FieldMaxEnvs:
			l.MaxEnvs = *o.ValueInt
		case FieldMaxTools:
			l.MaxToolsPerEnv = *o.ValueInt
		case FieldMaxSkills:
			l.MaxSkillsPerEnv = *o.ValueInt
		case FieldCallCap:
			l.CallCap = *o.ValueInt
			capOverride = true
		case FieldRetentionHours:
			l.RetentionHours = int(*o.ValueInt)
		case FieldSeats:
			l.Seats = int(*o.ValueInt)
			l.MaxSeats = *o.ValueInt
		default:
			continue
		}
		l.Overridden = append(l.Overridden, o.Field)
	}
	if !capOverride {
		l.CallCap = computeCallCap(l, f)
	}
	return l
}

// computeCallCap derives the monthly hard stop.
//   - unlimited plans: no cap
//   - plans without overage (Free): the included calls
//   - plans with overage and a spend cap: included + affordable blocks
//   - plans with overage and no cap: no cap
func computeCallCap(l Limits, f model.PlanFeatures) int64 {
	if f.UnlimitedCalls {
		return Unlimited
	}
	if !f.Overage {
		return l.IncludedCalls
	}
	if l.SpendCapCents == nil || l.BlockCents <= 0 {
		return Unlimited
	}
	fixed := int64(l.BaseCents) + int64(l.ExtraSeats)*int64(l.ExtraSeatCents)
	budget := *l.SpendCapCents - fixed
	if budget < 0 {
		return l.IncludedCalls
	}
	blocks := budget / int64(l.BlockCents)
	return l.IncludedCalls + blocks*int64(l.BlockSize)
}

// Blocks returns the number of started overage blocks for a call count.
func Blocks(calls, included int64, blockSize int) int {
	if blockSize <= 0 || calls <= included {
		return 0
	}
	over := calls - included
	return int((over + int64(blockSize) - 1) / int64(blockSize))
}

// ProjectedCents estimates the month's bill: base + seats + started blocks.
func ProjectedCents(l Limits, calls int64) int64 {
	base := int64(l.BaseCents) + int64(l.ExtraSeats)*int64(l.ExtraSeatCents)
	if !l.Features.Overage {
		return base
	}
	return base + int64(Blocks(calls, l.IncludedCalls, l.BlockSize))*int64(l.BlockCents)
}

// Allows reports whether one more call is within the cap.
func (l Limits) Allows(callsSoFar int64) bool {
	return l.CallCap < 0 || callsSoFar < l.CallCap
}

// Money writes an amount in cents in a currency: "$6.00", "€6.00". Plans
// carry the same number in every currency; only the sign changes.
func Money(cents int64, currency string) string {
	sign := "$"
	switch strings.ToLower(currency) {
	case "eur":
		sign = "€"
	case "usd", "":
	default:
		sign = strings.ToUpper(currency) + " "
	}
	neg := ""
	if cents < 0 {
		neg, cents = "-", -cents
	}
	return fmt.Sprintf("%s%s%d.%02d", neg, sign, cents/100, cents%100)
}
