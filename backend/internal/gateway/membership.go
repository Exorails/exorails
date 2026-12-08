package gateway

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// The gateway is the last line of the rule "who may use an environment may
// ask about its sources and folders, and nobody else": the API revokes a
// person's keys when they lose access, and this check refuses them anyway
// when a revocation was missed or has not reached every cache yet.

// Refusals of checkMembership, safe to show the agent.
var (
	errNoLongerMember = errors.New("You no longer have access to this gateway. Ask an admin to add you.")
	errMemberCheck    = errors.New("Exorails could not check your access to this gateway right now; try again in a moment.")
)

// membershipTTL is how long a verdict is trusted: a person who lost access
// without a revocation is refused within it.
var membershipTTL = 15 * time.Second

type membershipVerdict struct {
	ok   bool
	open bool // the environment was open to the company when it was read
	exp  time.Time
}

// memberships caches verdicts by "envID|userID" for the process;
// membershipWrites counts the writes so that expired entries are swept now
// and then.
var (
	memberships      sync.Map
	membershipWrites atomic.Int64
)

// checkMembership refuses a key whose person may no longer use the
// environment: on one reserved to a list, anyone neither on it nor an owner
// or admin of the company; on any environment, someone who left the company.
// A key that belongs to no one is refused on an environment reserved to a
// list. It returns an error message safe to show the agent, or nil.
func (g *Gateway) checkMembership(ctx context.Context, ec *EnvContext) error {
	if ec.Key.UserID == nil {
		if ec.Env.OpenToAll {
			return nil
		}
		return errNoLongerMember
	}
	key := ec.Env.ID + "|" + *ec.Key.UserID
	now := time.Now()
	if v, ok := memberships.Load(key); ok {
		// A verdict read while the environment was open says nothing once it
		// is closed (and the other way round): closing it takes effect at
		// the next configuration, not 15 seconds later.
		if v := v.(membershipVerdict); v.open == ec.Env.OpenToAll && now.Before(v.exp) {
			return membershipRefusal(v.ok)
		}
	}
	ok, err := g.st.MayUseEnv(ctx, ec.Org.ID, ec.Env.ID, *ec.Key.UserID)
	if err != nil {
		slog.Warn("gateway: membership check", "env", ec.Env.ID, "err", err)
		return errMemberCheck
	}
	memberships.Store(key, membershipVerdict{ok: ok, open: ec.Env.OpenToAll, exp: now.Add(membershipTTL)})
	if membershipWrites.Add(1)%4096 == 0 {
		sweepMemberships(now)
	}
	return membershipRefusal(ok)
}

// membershipRefusal is the error of a verdict: nil when the person may
// use the environment.
func membershipRefusal(ok bool) error {
	if ok {
		return nil
	}
	return errNoLongerMember
}

// sweepMemberships drops the verdicts that expired, so the cache holds
// only the people who called in the last few seconds.
func sweepMemberships(now time.Time) {
	memberships.Range(func(k, v any) bool {
		if !now.Before(v.(membershipVerdict).exp) {
			memberships.Delete(k)
		}
		return true
	})
}
