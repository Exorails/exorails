package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
)

const subCols = `id, org_id, stripe_subscription_id, plan_code, interval, seats, status, current_period_start, current_period_end, cancel_at, canceled_at, created_at, updated_at`

func (s *Store) SubscriptionByOrg(ctx context.Context, orgID string) (*model.Subscription, error) {
	return one[model.Subscription](ctx, s.db, `select `+subCols+` from subscriptions where org_id = $1`, orgID)
}

func (s *Store) SubscriptionByStripeID(ctx context.Context, id string) (*model.Subscription, error) {
	return one[model.Subscription](ctx, s.db, `select `+subCols+` from subscriptions where stripe_subscription_id = $1`, id)
}

// UpsertSubscription writes the subscription mirror of an org.
func (s *Store) UpsertSubscription(ctx context.Context, sub *model.Subscription) error {
	if sub.ID == "" {
		sub.ID = ids.NewString()
	}
	_, err := exec(ctx, s.db, `insert into subscriptions (id, org_id, stripe_subscription_id, plan_code, interval, seats, status, current_period_start, current_period_end, cancel_at, canceled_at)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		on conflict (org_id) do update set stripe_subscription_id = excluded.stripe_subscription_id, plan_code = excluded.plan_code, interval = excluded.interval, seats = excluded.seats, status = excluded.status,
		current_period_start = excluded.current_period_start, current_period_end = excluded.current_period_end, cancel_at = excluded.cancel_at, canceled_at = excluded.canceled_at, updated_at = now()`,
		sub.ID, sub.OrgID, sub.StripeSubscriptionID, sub.PlanCode, sub.Interval, sub.Seats, sub.Status, sub.CurrentPeriodStart, sub.CurrentPeriodEnd, sub.CancelAt, sub.CanceledAt)
	return err
}

func (s *Store) DeleteSubscription(ctx context.Context, orgID string) error {
	_, err := exec(ctx, s.db, `delete from subscriptions where org_id = $1`, orgID)
	return err
}

// SubscriptionRow joins subscriptions with their org for the admin.
type SubscriptionRow struct {
	model.Subscription
	OrgName string `db:"org_name" json:"orgName"`
}

func (s *Store) Subscriptions(ctx context.Context, status string, limit int) ([]SubscriptionRow, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	if status != "" {
		return many[SubscriptionRow](ctx, s.db, `select s.id, s.org_id, s.stripe_subscription_id, s.plan_code, s.interval, s.seats, s.status, s.current_period_start, s.current_period_end, s.cancel_at, s.canceled_at, s.created_at, s.updated_at, o.name as org_name
			from subscriptions s join orgs o on o.id = s.org_id where s.status = $1 order by s.updated_at desc limit $2`, status, limit)
	}
	return many[SubscriptionRow](ctx, s.db, `select s.id, s.org_id, s.stripe_subscription_id, s.plan_code, s.interval, s.seats, s.status, s.current_period_start, s.current_period_end, s.cancel_at, s.canceled_at, s.created_at, s.updated_at, o.name as org_name
		from subscriptions s join orgs o on o.id = s.org_id order by s.updated_at desc limit $1`, limit)
}

// RevenueSummary is the MRR view for the admin.
type RevenueSummary struct {
	ActivePaid int   `db:"active_paid" json:"activePaid"`
	PastDue    int   `db:"past_due" json:"pastDue"`
	MRRCents   int64 `db:"mrr_cents" json:"mrrCents"`
	CanceledMo int   `db:"canceled_30d" json:"canceled30d"`
}

func (s *Store) RevenueSummary(ctx context.Context) (*RevenueSummary, error) {
	return one[RevenueSummary](ctx, s.db, `select
		count(*) filter (where s.status in ('active','trialing')) as active_paid,
		count(*) filter (where s.status = 'past_due') as past_due,
		coalesce(sum(case when s.status in ('active','trialing') then (case when s.interval = 'year' then p.base_cents_yearly / 12 else p.base_cents_monthly end) + greatest(0, s.seats - p.included_seats) * (case when s.interval = 'year' then p.extra_seat_cents * 10 / 12 else p.extra_seat_cents end) else 0 end), 0)::bigint as mrr_cents,
		count(*) filter (where s.canceled_at >= now() - interval '30 days') as canceled_30d
		from subscriptions s join plan_definitions p on p.code = s.plan_code`)
}

// ---- Stripe events ----

// RecordStripeEvent stores an event; returns false if it was already seen.
func (s *Store) RecordStripeEvent(ctx context.Context, id, typ string, payload []byte) (bool, error) {
	n, err := exec(ctx, s.db, `insert into stripe_events (id, type, payload) values ($1, $2, $3) on conflict (id) do nothing`, id, typ, payload)
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (s *Store) MarkStripeEvent(ctx context.Context, id string, errText string) error {
	var e *string
	if errText != "" {
		e = &errText
	}
	_, err := exec(ctx, s.db, `update stripe_events set processed_at = now(), error = $2 where id = $1`, id, e)
	return err
}

func (s *Store) StripeEvent(ctx context.Context, id string) (*model.StripeEvent, error) {
	return one[model.StripeEvent](ctx, s.db, `select id, type, payload, received_at, processed_at, error from stripe_events where id = $1`, id)
}

func (s *Store) StripeEvents(ctx context.Context, limit int) ([]model.StripeEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	return many[model.StripeEvent](ctx, s.db, `select id, type, payload, received_at, processed_at, error from stripe_events order by received_at desc limit $1`, limit)
}

// ---- Audit ----

func (s *Store) Audit(ctx context.Context, orgID string, actorID *string, action, targetType, targetID string, meta any, ip string) {
	b, _ := json.Marshal(meta)
	if meta == nil {
		b = []byte("{}")
	}
	_, _ = exec(ctx, s.db, `insert into audit_log (org_id, actor_id, action, target_type, target_id, meta, ip) values ($1,$2,$3,$4,$5,$6,$7)`, orgID, actorID, action, targetType, targetID, b, nullIfEmpty(ip))
}

func (s *Store) AuditEntries(ctx context.Context, orgID string, beforeID int64, limit int) ([]model.AuditEntry, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if beforeID <= 0 {
		beforeID = 1 << 62
	}
	return many[model.AuditEntry](ctx, s.db, `select a.id, a.org_id, a.actor_id, a.action, a.target_type, a.target_id, a.meta, a.ip, a.ts,
		nullif(u.name, '') as actor_name, u.email as actor_email
		from audit_log a left join users u on u.id = a.actor_id
		where a.org_id = $1 and a.id < $2 order by a.id desc limit $3`, orgID, beforeID, limit)
}

func (s *Store) PurgeAudit(ctx context.Context, orgID string, cutoff time.Time) (int64, error) {
	return exec(ctx, s.db, `delete from audit_log where org_id = $1 and ts < $2`, orgID, cutoff)
}

func (s *Store) AdminAudit(ctx context.Context, actorID *string, action, targetType, targetID string, before, after any, ip string) {
	b, _ := json.Marshal(before)
	a, _ := json.Marshal(after)
	_, _ = exec(ctx, s.db, `insert into admin_audit_log (actor_id, action, target_type, target_id, before, after, ip) values ($1,$2,$3,$4,$5,$6,$7)`, actorID, action, targetType, targetID, b, a, nullIfEmpty(ip))
}

func (s *Store) AdminAuditEntries(ctx context.Context, beforeID int64, limit int) ([]model.AdminAuditEntry, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if beforeID <= 0 {
		beforeID = 1 << 62
	}
	return many[model.AdminAuditEntry](ctx, s.db, `select id, actor_id, action, target_type, target_id, before, after, ip, ts from admin_audit_log where id < $1 order by id desc limit $2`, beforeID, limit)
}
