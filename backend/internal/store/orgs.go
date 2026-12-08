package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
)

const orgCols = `id, name, kind, plan_code, plan_state, billing_interval, billing_currency, spend_cap_cents, sso_policy, stripe_customer_id, browser_addon_status, browser_addon_subscription_id, browser_addon_period_end, browser_addon_cancel_at, first_paid_at, created_by, created_at, updated_at, deleted_at`

// CreateOrg inserts an organization and its owner membership.
func (s *Store) CreateOrg(ctx context.Context, name, kind, ownerID string) (*model.Org, error) {
	var org *model.Org
	err := s.Tx(ctx, func(tx *Store) error {
		var err error
		org, err = one[model.Org](ctx, tx.db, `insert into orgs (id, name, kind, created_by) values ($1, $2, $3, $4) returning `+orgCols, ids.NewString(), name, kind, ownerID)
		if err != nil {
			return err
		}
		_, err = exec(ctx, tx.db, `insert into memberships (org_id, user_id, role) values ($1, $2, 'owner')`, org.ID, ownerID)
		return err
	})
	return org, err
}

func (s *Store) OrgByID(ctx context.Context, id string) (*model.Org, error) {
	return one[model.Org](ctx, s.db, `select `+orgCols+` from orgs where id = $1 and deleted_at is null`, id)
}

func (s *Store) OrgByStripeCustomer(ctx context.Context, customerID string) (*model.Org, error) {
	return one[model.Org](ctx, s.db, `select `+orgCols+` from orgs where stripe_customer_id = $1 and deleted_at is null`, customerID)
}

func (s *Store) UpdateOrgName(ctx context.Context, id, name string) error {
	return execOne(ctx, s.db, `update orgs set name = $2, updated_at = now() where id = $1`, id, name)
}

func (s *Store) SetOrgStripeCustomer(ctx context.Context, id, customerID string) error {
	return execOne(ctx, s.db, `update orgs set stripe_customer_id = $2, updated_at = now() where id = $1`, id, customerID)
}

func (s *Store) SetOrgPlan(ctx context.Context, id, planCode, state, interval string) error {
	return execOne(ctx, s.db, `update orgs set plan_code = $2, plan_state = $3, billing_interval = $4, updated_at = now() where id = $1`, id, planCode, state, interval)
}

func (s *Store) SetOrgPlanState(ctx context.Context, id, state string) error {
	return execOne(ctx, s.db, `update orgs set plan_state = $2, updated_at = now() where id = $1`, id, state)
}

func (s *Store) SetOrgSpendCap(ctx context.Context, id string, cents *int64) error {
	return execOne(ctx, s.db, `update orgs set spend_cap_cents = $2, updated_at = now() where id = $1`, id, cents)
}

// SetOrgBillingCurrency records the currency the organization's
// subscription is charged in.
func (s *Store) SetOrgBillingCurrency(ctx context.Context, id, currency string) error {
	return execOne(ctx, s.db, `update orgs set billing_currency = $2, updated_at = now() where id = $1`, id, currency)
}

// SetOrgFirstPaidAt atomically sets the first payment timestamp if not already set.
// Returns true if this was the first payment.
func (s *Store) SetOrgFirstPaidAt(ctx context.Context, id string, at time.Time) (bool, error) {
	rows, err := exec(ctx, s.db, `update orgs set first_paid_at = $2, updated_at = now()
		where id = $1 and first_paid_at is null`, id, at)
	return rows > 0, err
}

func (s *Store) SetOrgSSOPolicy(ctx context.Context, id string, policy any) error {
	b, _ := json.Marshal(policy)
	return execOne(ctx, s.db, `update orgs set sso_policy = $2, updated_at = now() where id = $1`, id, b)
}

func (s *Store) SoftDeleteOrg(ctx context.Context, id string) error {
	return execOne(ctx, s.db, `update orgs set deleted_at = now(), updated_at = now() where id = $1 and deleted_at is null`, id)
}

// OrgWithRole is an org joined with the caller's membership role.
type OrgWithRole struct {
	model.Org
	Role string `db:"role" json:"role"`
}

func (s *Store) OrgsForUser(ctx context.Context, userID string) ([]OrgWithRole, error) {
	return many[OrgWithRole](ctx, s.db, `select o.id, o.name, o.kind, o.plan_code, o.plan_state, o.billing_interval, o.billing_currency, o.spend_cap_cents, o.sso_policy, o.stripe_customer_id, o.browser_addon_status, o.browser_addon_subscription_id, o.browser_addon_period_end, o.browser_addon_cancel_at, o.first_paid_at, o.created_by, o.created_at, o.updated_at, o.deleted_at, m.role
		from memberships m join orgs o on o.id = m.org_id where m.user_id = $1 and o.deleted_at is null order by o.kind = 'personal' desc, o.created_at`, userID)
}

func (s *Store) Membership(ctx context.Context, orgID, userID string) (*model.Membership, error) {
	return one[model.Membership](ctx, s.db, `select org_id, user_id, role, created_at from memberships where org_id = $1 and user_id = $2`, orgID, userID)
}

// MemberRow is a membership joined with the user for listings.
type MemberRow struct {
	model.Membership
	Email string `db:"email" json:"email"`
	Name  string `db:"name" json:"name"`
}

func (s *Store) Members(ctx context.Context, orgID string) ([]MemberRow, error) {
	return many[MemberRow](ctx, s.db, `select m.org_id, m.user_id, m.role, m.created_at, u.email, u.name from memberships m join users u on u.id = m.user_id
		where m.org_id = $1 and u.deleted_at is null order by m.role = 'owner' desc, m.created_at`, orgID)
}

func (s *Store) CountMembers(ctx context.Context, orgID string) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `select count(*) from memberships where org_id = $1`, orgID).Scan(&n)
	return n, wrap(err)
}

func (s *Store) AddMember(ctx context.Context, orgID, userID, role string) error {
	_, err := exec(ctx, s.db, `insert into memberships (org_id, user_id, role) values ($1, $2, $3) on conflict (org_id, user_id) do update set role = excluded.role`, orgID, userID, role)
	return err
}

func (s *Store) SetMemberRole(ctx context.Context, orgID, userID, role string) error {
	return execOne(ctx, s.db, `update memberships set role = $3 where org_id = $1 and user_id = $2`, orgID, userID, role)
}

func (s *Store) RemoveMember(ctx context.Context, orgID, userID string) error {
	return execOne(ctx, s.db, `delete from memberships where org_id = $1 and user_id = $2`, orgID, userID)
}

// ---- Invites ----

const inviteCols = `id, org_id, email, role, token_hash, invited_by, expires_at, accepted_at, created_at`

func (s *Store) CreateInvite(ctx context.Context, orgID, email, role, tokenHash, invitedBy string, ttl time.Duration) (*model.Invite, error) {
	return one[model.Invite](ctx, s.db, `insert into invites (id, org_id, email, role, token_hash, invited_by, expires_at) values ($1, $2, $3, $4, $5, $6, $7) returning `+inviteCols,
		ids.NewString(), orgID, email, role, tokenHash, invitedBy, time.Now().Add(ttl))
}

func (s *Store) PendingInvites(ctx context.Context, orgID string) ([]model.Invite, error) {
	return many[model.Invite](ctx, s.db, `select `+inviteCols+` from invites where org_id = $1 and accepted_at is null and expires_at > now() order by created_at desc`, orgID)
}

func (s *Store) InviteByHash(ctx context.Context, hash string) (*model.Invite, error) {
	return one[model.Invite](ctx, s.db, `select `+inviteCols+` from invites where token_hash = $1 and accepted_at is null and expires_at > now()`, hash)
}

func (s *Store) AcceptInvite(ctx context.Context, id string) error {
	return execOne(ctx, s.db, `update invites set accepted_at = now() where id = $1 and accepted_at is null`, id)
}

func (s *Store) DeleteInvite(ctx context.Context, orgID, id string) error {
	return execOne(ctx, s.db, `delete from invites where id = $1 and org_id = $2`, id, orgID)
}

// ---- Plans and limit overrides ----

const planCols = `code, name, tagline, base_cents_monthly, base_cents_yearly, included_calls, block_size, block_cents, included_seats, extra_seat_cents,
	max_envs, max_tools_per_env, call_log_retention_hours, audit_retention_days, features, stripe_price_ids, public, sort, updated_at, max_skills_per_env, browser_addon_cents, browser_minutes_monthly, browser_max_concurrent`

func (s *Store) Plans(ctx context.Context) ([]model.PlanDefinition, error) {
	return many[model.PlanDefinition](ctx, s.db, `select `+planCols+` from plan_definitions order by sort`)
}

func (s *Store) Plan(ctx context.Context, code string) (*model.PlanDefinition, error) {
	return one[model.PlanDefinition](ctx, s.db, `select `+planCols+` from plan_definitions where code = $1`, code)
}

// UpsertPlan writes a full plan definition (admin).
func (s *Store) UpsertPlan(ctx context.Context, p *model.PlanDefinition) error {
	if len(p.Features) == 0 {
		p.Features = json.RawMessage("{}")
	}
	if len(p.StripePriceIDs) == 0 {
		p.StripePriceIDs = json.RawMessage("{}")
	}
	_, err := exec(ctx, s.db, `insert into plan_definitions (code, name, tagline, base_cents_monthly, base_cents_yearly, included_calls, block_size, block_cents, included_seats, extra_seat_cents,
		max_envs, max_tools_per_env, call_log_retention_hours, audit_retention_days, features, stripe_price_ids, public, sort, updated_at, max_skills_per_env, browser_addon_cents, browser_minutes_monthly, browser_max_concurrent)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18, now(), $19, $20, $21, $22)
		on conflict (code) do update set name = excluded.name, tagline = excluded.tagline, base_cents_monthly = excluded.base_cents_monthly, base_cents_yearly = excluded.base_cents_yearly,
		included_calls = excluded.included_calls, block_size = excluded.block_size, block_cents = excluded.block_cents, included_seats = excluded.included_seats, extra_seat_cents = excluded.extra_seat_cents,
		max_envs = excluded.max_envs, max_tools_per_env = excluded.max_tools_per_env, call_log_retention_hours = excluded.call_log_retention_hours, audit_retention_days = excluded.audit_retention_days,
		features = excluded.features, stripe_price_ids = excluded.stripe_price_ids, public = excluded.public, sort = excluded.sort, updated_at = now(), max_skills_per_env = excluded.max_skills_per_env, browser_addon_cents = excluded.browser_addon_cents, browser_minutes_monthly = excluded.browser_minutes_monthly, browser_max_concurrent = excluded.browser_max_concurrent`,
		p.Code, p.Name, p.Tagline, p.BaseCentsMonthly, p.BaseCentsYearly, p.IncludedCalls, p.BlockSize, p.BlockCents, p.IncludedSeats, p.ExtraSeatCents,
		p.MaxEnvs, p.MaxToolsPerEnv, p.CallLogRetentionHours, p.AuditRetentionDays, p.Features, p.StripePriceIDs, p.Public, p.Sort, p.MaxSkillsPerEnv, p.BrowserAddonCents, p.BrowserMinutesMonthly, p.BrowserMaxConcurrent)
	return err
}

func (s *Store) LimitOverrides(ctx context.Context, orgID string) ([]model.OrgLimitOverride, error) {
	return many[model.OrgLimitOverride](ctx, s.db, `select id, org_id, field, value_int, value_text, reason, expires_at, set_by, created_at from org_limit_overrides
		where org_id = $1 and (expires_at is null or expires_at > now()) order by field`, orgID)
}

func (s *Store) SetLimitOverride(ctx context.Context, orgID, field string, valueInt *int64, valueText *string, reason string, expiresAt *time.Time, setBy string) error {
	_, err := exec(ctx, s.db, `insert into org_limit_overrides (id, org_id, field, value_int, value_text, reason, expires_at, set_by) values ($1,$2,$3,$4,$5,$6,$7,$8)
		on conflict (org_id, field) do update set value_int = excluded.value_int, value_text = excluded.value_text, reason = excluded.reason, expires_at = excluded.expires_at, set_by = excluded.set_by, created_at = now()`,
		ids.NewString(), orgID, field, valueInt, valueText, reason, expiresAt, setBy)
	return err
}

func (s *Store) DeleteLimitOverride(ctx context.Context, orgID, field string) error {
	_, err := exec(ctx, s.db, `delete from org_limit_overrides where org_id = $1 and field = $2`, orgID, field)
	return err
}
