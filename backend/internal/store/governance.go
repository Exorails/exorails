package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
)

// ---- Organization Webhooks ----

const webhookCols = `id, org_id, name, kind, url, secret_enc, events, enabled, last_status, last_error, last_sent_at, created_at, updated_at`

func (s *Store) WebhooksByOrg(ctx context.Context, orgID string) ([]model.OrgWebhook, error) {
	return many[model.OrgWebhook](ctx, s.db, `select `+webhookCols+` from org_webhooks where org_id = $1 order by created_at desc`, orgID)
}

func (s *Store) WebhookByID(ctx context.Context, orgID, id string) (*model.OrgWebhook, error) {
	return one[model.OrgWebhook](ctx, s.db, `select `+webhookCols+` from org_webhooks where id = $1 and org_id = $2`, id, orgID)
}

func (s *Store) EnabledWebhooksForEvent(ctx context.Context, orgID, event string) ([]model.OrgWebhook, error) {
	return many[model.OrgWebhook](ctx, s.db, `select `+webhookCols+` from org_webhooks where org_id = $1 and enabled = true and ($2 = any(events) or '*' = any(events)) order by created_at`, orgID, event)
}

type NewWebhook struct {
	ID        string
	OrgID     string
	Name      string
	Kind      string
	URL       string
	SecretEnc []byte
	Events    []string
	Enabled   bool
}

func (s *Store) CreateWebhook(ctx context.Context, in NewWebhook) (*model.OrgWebhook, error) {
	id := in.ID
	if id == "" {
		id = ids.NewString()
	}
	events := in.Events
	if events == nil {
		events = []string{}
	}
	return one[model.OrgWebhook](ctx, s.db, `insert into org_webhooks (id, org_id, name, kind, url, secret_enc, events, enabled)
		values ($1,$2,$3,$4,$5,$6,$7,$8) returning `+webhookCols,
		id, in.OrgID, in.Name, in.Kind, in.URL, in.SecretEnc, events, in.Enabled)
}

type WebhookPatch struct {
	Name        *string
	Kind        *string
	URL         *string
	SecretEnc   []byte
	SetSecret   bool
	ClearSecret bool
	Events      *[]string
	Enabled     *bool
}

func (s *Store) UpdateWebhook(ctx context.Context, orgID, id string, p WebhookPatch) (*model.OrgWebhook, error) {
	cur, err := s.WebhookByID(ctx, orgID, id)
	if err != nil {
		return nil, err
	}
	if p.Name != nil {
		cur.Name = *p.Name
	}
	if p.Kind != nil {
		cur.Kind = *p.Kind
	}
	if p.URL != nil {
		cur.URL = *p.URL
	}
	if p.SetSecret {
		cur.SecretEnc = p.SecretEnc
	}
	if p.ClearSecret {
		cur.SecretEnc = nil
	}
	if p.Events != nil {
		cur.Events = *p.Events
	}
	if cur.Events == nil {
		cur.Events = []string{}
	}
	if p.Enabled != nil {
		cur.Enabled = *p.Enabled
	}
	return one[model.OrgWebhook](ctx, s.db, `update org_webhooks set name = $3, kind = $4, url = $5, secret_enc = $6, events = $7, enabled = $8, updated_at = now()
		where id = $1 and org_id = $2 returning `+webhookCols,
		id, orgID, cur.Name, cur.Kind, cur.URL, cur.SecretEnc, cur.Events, cur.Enabled)
}

func (s *Store) DeleteWebhook(ctx context.Context, orgID, id string) error {
	return execOne(ctx, s.db, `delete from org_webhooks where id = $1 and org_id = $2`, id, orgID)
}

func (s *Store) RecordWebhookDelivery(ctx context.Context, id string, status *int, lastErr string) error {
	_, err := exec(ctx, s.db, `update org_webhooks set last_status = $2, last_error = $3, last_sent_at = now() where id = $1`, id, status, lastErr)
	return err
}

// ---- Tool Approvals (Human-in-the-Loop) ----

const approvalCols = `a.id, a.org_id, a.env_id, a.tool_server_id, a.tool_name, a.exposed_name, a.server_alias, a.arguments_redacted, a.requested_by, a.requested_by_label, a.agent, a.status, a.decided_by, a.decision_note, a.expires_at, a.decided_at, a.created_at,
	coalesce(e.name, '') as env_name, coalesce(e.slug, '') as env_slug, u.email as decided_by_email`

type NewApproval struct {
	OrgID             string
	EnvID             string
	ToolServerID      string
	ToolName          string
	ExposedName       string
	ServerAlias       string
	ArgumentsRedacted json.RawMessage
	RequestedBy       *string
	RequestedByLabel  string
	Agent             string
	ExpiresAt         time.Time
}

func (s *Store) CreateToolApproval(ctx context.Context, in NewApproval) (*model.ToolApproval, error) {
	args := in.ArgumentsRedacted
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	id := ids.NewString()
	_, err := exec(ctx, s.db, `insert into tool_approvals (id, org_id, env_id, tool_server_id, tool_name, exposed_name, server_alias, arguments_redacted, requested_by, requested_by_label, agent, expires_at)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		id, in.OrgID, in.EnvID, in.ToolServerID, in.ToolName, in.ExposedName, in.ServerAlias, args, in.RequestedBy, in.RequestedByLabel, in.Agent, in.ExpiresAt)
	if err != nil {
		return nil, err
	}
	return s.ToolApprovalByID(ctx, id)
}

func (s *Store) ToolApprovalByID(ctx context.Context, id string) (*model.ToolApproval, error) {
	return one[model.ToolApproval](ctx, s.db, `select `+approvalCols+`
		from tool_approvals a
		left join environments e on e.id = a.env_id
		left join users u on u.id = a.decided_by
		where a.id = $1`, id)
}

// ToolApprovalsByOrg lists approvals for an organization. When status is "pending",
// only live unexpired pending items are returned; when userID != "", results are
// scoped to requests initiated by that user.
func (s *Store) ToolApprovalsByOrg(ctx context.Context, orgID, status, userID string, limit int) ([]model.ToolApproval, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	// Mark stale pending rows as expired lazily so the inbox stays accurate.
	_, _ = exec(ctx, s.db, `update tool_approvals set status = 'expired', decided_at = now() where org_id = $1 and status = 'pending' and expires_at <= now()`, orgID)

	return many[model.ToolApproval](ctx, s.db, `select `+approvalCols+`
		from tool_approvals a
		left join environments e on e.id = a.env_id
		left join users u on u.id = a.decided_by
		where a.org_id = $1
		  and ($2 = '' or a.status = $2)
		  and ($3 = '' or a.requested_by = $3::uuid)
		order by (a.status = 'pending') desc, a.created_at desc
		limit $4`, orgID, status, userID, limit)
}

func (s *Store) PendingApprovalsCount(ctx context.Context, orgID string) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `select count(*) from tool_approvals where org_id = $1 and status = 'pending' and expires_at > now()`, orgID).Scan(&n)
	return n, wrap(err)
}

// DecideToolApproval atomically approves or denies a live pending request.
// Returns ErrNotFound if it was already decided, expired, or belongs to another org.
func (s *Store) DecideToolApproval(ctx context.Context, orgID, id, status, decidedBy, note string) (*model.ToolApproval, error) {
	err := execOne(ctx, s.db, `update tool_approvals
		set status = $3, decided_by = $4, decision_note = $5, decided_at = now()
		where id = $1 and org_id = $2 and status = 'pending' and expires_at > now()`,
		id, orgID, status, decidedBy, note)
	if err != nil {
		return nil, err
	}
	return s.ToolApprovalByID(ctx, id)
}

// FinalizePendingApproval transitions a still-pending approval to expired or canceled.
func (s *Store) FinalizePendingApproval(ctx context.Context, id, status string) error {
	_, err := exec(ctx, s.db, `update tool_approvals set status = $2, decided_at = now() where id = $1 and status = 'pending'`, id, status)
	return err
}
