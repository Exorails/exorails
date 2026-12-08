// Package model holds the persistent entities. Field tags map to columns so
// rows can be scanned with pgx's RowToStructByNameLax. IDs are UUIDv7 strings.
package model

import (
	"encoding/json"
	"net"
	"strconv"
	"time"
)

// Roles inside an organization.
const (
	RoleOwner  = "owner"
	RoleAdmin  = "admin"
	RoleMember = "member"
)

// Plan states of an organization.
const (
	PlanStateActive    = "active"
	PlanStatePastDue   = "past_due"
	PlanStateSuspended = "suspended"
)

// Tool server statuses.
const (
	ToolStatusUnknown     = "unknown"
	ToolStatusOK          = "ok"
	ToolStatusNeedsAuth   = "needs_auth"
	ToolStatusUnreachable = "unreachable"
)

// Auth modes of a tool server.
const (
	AuthNone      = "none"
	AuthBearer    = "bearer"
	AuthHeader    = "header"
	AuthOAuth     = "oauth"
	AuthConnector = "connector" // credential used by a gateway connector, not sent as a header
)

// Who authorizes an OAuth server (tool_servers.grant_mode): one account for
// everyone who uses the environment, or each person their own, used when that
// person asks (mail, calendars).
const (
	GrantShared   = "shared"
	GrantPersonal = "personal"
)

// Kinds of tool servers and catalogue entries.
const (
	KindRemote    = "remote"    // an MCP server reached over https
	KindConnector = "connector" // tools the gateway runs itself (PostgreSQL, Redis, SSH…)
)

// Call statuses recorded in the call log.
const (
	CallOK        = "ok"
	CallError     = "error"          // tool returned isError
	CallUpstream  = "upstream_error" // upstream unreachable / protocol failure
	CallQuota     = "quota"
	CallAuth      = "auth"
	CallTimeout   = "timeout"
	CallForbidden = "forbidden"
)

type User struct {
	ID              string     `db:"id" json:"id"`
	Email           string     `db:"email" json:"email"`
	Name            string     `db:"name" json:"name"`
	PasswordHash    *string    `db:"password_hash" json:"-"`
	EmailVerifiedAt *time.Time `db:"email_verified_at" json:"emailVerifiedAt"`
	IsStaff         bool       `db:"is_staff" json:"isStaff"`
	TOTPSecretEnc   []byte     `db:"totp_secret_enc" json:"-"`
	TOTPEnabledAt   *time.Time `db:"totp_enabled_at" json:"totpEnabledAt"`
	SuspendedAt     *time.Time `db:"suspended_at" json:"suspendedAt"`
	SuspendedReason *string    `db:"suspended_reason" json:"suspendedReason,omitempty"`
	DeletedAt       *time.Time `db:"deleted_at" json:"-"`
	// Locale is the language chosen in the settings, "en" or "fr"; empty
	// leaves the choice to the browser.
	Locale    string    `db:"locale" json:"locale"`
	CreatedAt time.Time `db:"created_at" json:"createdAt"`
	UpdatedAt time.Time `db:"updated_at" json:"updatedAt"`
	// Attribution captured from the marketing site on first visit.
	AttributionSource               *string    `db:"attribution_source" json:"-"`
	AttributionMedium               *string    `db:"attribution_medium" json:"-"`
	AttributionCampaign             *string    `db:"attribution_campaign" json:"-"`
	AttributionContent              *string    `db:"attribution_content" json:"-"`
	AttributionTerm                 *string    `db:"attribution_term" json:"-"`
	AttributionTwclid               *string    `db:"attribution_twclid" json:"-"`
	AttributionLandingPage          *string    `db:"attribution_landing_page" json:"-"`
	AttributionReferrer             *string    `db:"attribution_referrer" json:"-"`
	AttributionCapturedAt           *time.Time `db:"attribution_captured_at" json:"-"`
	AttributionAdvertisingConsent   bool       `db:"attribution_advertising_consent" json:"-"`
	AttributionAdvertisingConsentAt *time.Time `db:"attribution_advertising_consent_at" json:"-"`
	// XAdsOptedOutAt is when the user withdrew from X tracking in Settings.
	XAdsOptedOutAt *time.Time `db:"x_ads_opted_out_at" json:"-"`
}

type OAuthIdentity struct {
	ID          string    `db:"id"`
	UserID      string    `db:"user_id"`
	Provider    string    `db:"provider"`
	ProviderUID string    `db:"provider_uid"`
	Email       *string   `db:"email"`
	CreatedAt   time.Time `db:"created_at"`
}

type Session struct {
	ID             string     `db:"id"`
	UserID         string     `db:"user_id"`
	ExpiresAt      time.Time  `db:"expires_at"`
	IP             *string    `db:"ip"`
	UA             *string    `db:"ua"`
	LastSeenAt     time.Time  `db:"last_seen_at"`
	TOTPVerifiedAt *time.Time `db:"totp_verified_at"`
	SudoUntil      *time.Time `db:"sudo_until"`
	CreatedAt      time.Time  `db:"created_at"`
}

type EmailToken struct {
	ID        string          `db:"id"`
	UserID    *string         `db:"user_id"`
	Email     string          `db:"email"`
	Purpose   string          `db:"purpose"`
	TokenHash string          `db:"token_hash"`
	Meta      json.RawMessage `db:"meta"`
	ExpiresAt time.Time       `db:"expires_at"`
	UsedAt    *time.Time      `db:"used_at"`
	CreatedAt time.Time       `db:"created_at"`
}

type PlanDefinition struct {
	Code                  string          `db:"code" json:"code"`
	Name                  string          `db:"name" json:"name"`
	Tagline               string          `db:"tagline" json:"tagline"`
	BaseCentsMonthly      int             `db:"base_cents_monthly" json:"baseCentsMonthly"`
	BaseCentsYearly       int             `db:"base_cents_yearly" json:"baseCentsYearly"`
	IncludedCalls         int64           `db:"included_calls" json:"includedCalls"`
	BlockSize             int             `db:"block_size" json:"blockSize"`
	BlockCents            int             `db:"block_cents" json:"blockCents"`
	IncludedSeats         int             `db:"included_seats" json:"includedSeats"`
	ExtraSeatCents        int             `db:"extra_seat_cents" json:"extraSeatCents"`
	MaxEnvs               *int            `db:"max_envs" json:"maxEnvs"`
	MaxToolsPerEnv        *int            `db:"max_tools_per_env" json:"maxToolsPerEnv"`
	MaxSkillsPerEnv       *int            `db:"max_skills_per_env" json:"maxSkillsPerEnv"`
	BrowserAddonCents     int             `db:"browser_addon_cents" json:"browserAddonCents"`
	BrowserMinutesMonthly int             `db:"browser_minutes_monthly" json:"browserMinutesMonthly"`
	BrowserMaxConcurrent  int             `db:"browser_max_concurrent" json:"browserMaxConcurrent"`
	CallLogRetentionHours int             `db:"call_log_retention_hours" json:"callLogRetentionHours"`
	AuditRetentionDays    int             `db:"audit_retention_days" json:"auditRetentionDays"`
	Features              json.RawMessage `db:"features" json:"features"`
	StripePriceIDs        json.RawMessage `db:"stripe_price_ids" json:"stripePriceIds"`
	Public                bool            `db:"public" json:"public"`
	Sort                  int             `db:"sort" json:"sort"`
	UpdatedAt             time.Time       `db:"updated_at" json:"updatedAt"`
}

// PlanFeatures is the decoded shape of PlanDefinition.Features.
type PlanFeatures struct {
	SpendCap       bool `json:"spend_cap"`
	SharedEnvs     bool `json:"shared_envs"`
	SSO            bool `json:"sso"`
	AccessReview   bool `json:"access_review"`
	EmailSupport   bool `json:"email_support"`
	Overage        bool `json:"overage"`
	UnlimitedCalls bool `json:"unlimited_calls"`
	SelfHosted     bool `json:"self_hosted"`
	SAML                  bool `json:"saml"`
	SLA                   bool `json:"sla"`
	Browser               bool `json:"browser"`
	BrowserShared         bool `json:"browser_shared"`
}

// FeatureSet decodes the features JSON (missing keys are false).
func (p PlanDefinition) FeatureSet() PlanFeatures {
	var f PlanFeatures
	_ = json.Unmarshal(p.Features, &f)
	return f
}

type Org struct {
	ID              string `db:"id" json:"id"`
	Name            string `db:"name" json:"name"`
	Kind            string `db:"kind" json:"kind"`
	PlanCode        string `db:"plan_code" json:"planCode"`
	PlanState       string `db:"plan_state" json:"planState"`
	BillingInterval string `db:"billing_interval" json:"billingInterval"`
	// BillingCurrency is what the subscription is charged in (usd or eur),
	// as Stripe last said; "" before any subscription.
	BillingCurrency  string          `db:"billing_currency" json:"billingCurrency"`
	SpendCapCents    *int64          `db:"spend_cap_cents" json:"spendCapCents"`
	SSOPolicy        json.RawMessage `db:"sso_policy" json:"ssoPolicy"`
	StripeCustomerID           *string         `db:"stripe_customer_id" json:"-"`
	BrowserAddonStatus         string          `db:"browser_addon_status" json:"browserAddonStatus"`
	BrowserAddonSubscriptionID *string         `db:"browser_addon_subscription_id" json:"-"`
	BrowserAddonPeriodEnd      *time.Time      `db:"browser_addon_period_end" json:"browserAddonPeriodEnd,omitempty"`
	BrowserAddonCancelAt       *time.Time      `db:"browser_addon_cancel_at" json:"browserAddonCancelAt,omitempty"`
	// FirstPaidAt is when the org made its first successful payment (gateway or agent),
	// set atomically once for X Ads Purchase event deduplication.
	FirstPaidAt *time.Time `db:"first_paid_at" json:"-"`
	CreatedBy   *string    `db:"created_by" json:"-"`
	CreatedAt   time.Time  `db:"created_at" json:"createdAt"`
	UpdatedAt   time.Time  `db:"updated_at" json:"updatedAt"`
	DeletedAt   *time.Time `db:"deleted_at" json:"-"`
}

type Membership struct {
	OrgID     string    `db:"org_id" json:"orgId"`
	UserID    string    `db:"user_id" json:"userId"`
	Role      string    `db:"role" json:"role"`
	CreatedAt time.Time `db:"created_at" json:"createdAt"`
}

type Invite struct {
	ID         string     `db:"id" json:"id"`
	OrgID      string     `db:"org_id" json:"orgId"`
	Email      string     `db:"email" json:"email"`
	Role       string     `db:"role" json:"role"`
	TokenHash  string     `db:"token_hash" json:"-"`
	InvitedBy  *string    `db:"invited_by" json:"invitedBy"`
	ExpiresAt  time.Time  `db:"expires_at" json:"expiresAt"`
	AcceptedAt *time.Time `db:"accepted_at" json:"acceptedAt"`
	CreatedAt  time.Time  `db:"created_at" json:"createdAt"`
}

type OrgLimitOverride struct {
	ID        string     `db:"id" json:"id"`
	OrgID     string     `db:"org_id" json:"orgId"`
	Field     string     `db:"field" json:"field"`
	ValueInt  *int64     `db:"value_int" json:"valueInt"`
	ValueText *string    `db:"value_text" json:"valueText"`
	Reason    string     `db:"reason" json:"reason"`
	ExpiresAt *time.Time `db:"expires_at" json:"expiresAt"`
	SetBy     *string    `db:"set_by" json:"setBy"`
	CreatedAt time.Time  `db:"created_at" json:"createdAt"`
}

type Subscription struct {
	ID                   string     `db:"id" json:"id"`
	OrgID                string     `db:"org_id" json:"orgId"`
	StripeSubscriptionID *string    `db:"stripe_subscription_id" json:"stripeSubscriptionId"`
	PlanCode             string     `db:"plan_code" json:"planCode"`
	Interval             string     `db:"interval" json:"interval"`
	Seats                int        `db:"seats" json:"seats"`
	Status               string     `db:"status" json:"status"`
	CurrentPeriodStart   *time.Time `db:"current_period_start" json:"currentPeriodStart"`
	CurrentPeriodEnd     *time.Time `db:"current_period_end" json:"currentPeriodEnd"`
	CancelAt             *time.Time `db:"cancel_at" json:"cancelAt"`
	CanceledAt           *time.Time `db:"canceled_at" json:"canceledAt"`
	CreatedAt            time.Time  `db:"created_at" json:"createdAt"`
	UpdatedAt            time.Time  `db:"updated_at" json:"updatedAt"`
}

type UsagePeriod struct {
	OrgID          string     `db:"org_id" json:"orgId"`
	Period         string     `db:"period" json:"period"`
	Calls          int64      `db:"calls" json:"calls"`
	Included       int64      `db:"included" json:"included"`
	BlocksBilled   int        `db:"blocks_billed" json:"blocksBilled"`
	ProjectedCents int64      `db:"projected_cents" json:"projectedCents"`
	ClosedAt       *time.Time `db:"closed_at" json:"closedAt"`
	UpdatedAt      time.Time  `db:"updated_at" json:"updatedAt"`
}

type OverageCharge struct {
	ID                  string    `db:"id" json:"id"`
	OrgID               string    `db:"org_id" json:"orgId"`
	Period              string    `db:"period" json:"period"`
	BlockIndex          int       `db:"block_index" json:"blockIndex"`
	AmountCents         int       `db:"amount_cents" json:"amountCents"`
	StripeInvoiceItemID *string   `db:"stripe_invoice_item_id" json:"stripeInvoiceItemId"`
	StripeInvoiceID     *string   `db:"stripe_invoice_id" json:"stripeInvoiceId"`
	CreatedAt           time.Time `db:"created_at" json:"createdAt"`
}

type StripeEvent struct {
	ID          string          `db:"id" json:"id"`
	Type        string          `db:"type" json:"type"`
	Payload     json.RawMessage `db:"payload" json:"payload"`
	ReceivedAt  time.Time       `db:"received_at" json:"receivedAt"`
	ProcessedAt *time.Time      `db:"processed_at" json:"processedAt"`
	Error       *string         `db:"error" json:"error"`
}

type Environment struct {
	ID    string `db:"id" json:"id"`
	OrgID string `db:"org_id" json:"orgId"`
	Name  string `db:"name" json:"name"`
	Slug  string `db:"slug" json:"slug"`
	// PublicID is what the gateway URL carries: opaque, globally unique, and
	// distinct from the row id. The slug stays a dashboard convenience.
	PublicID       string   `db:"public_id" json:"publicId"`
	DEKWrapped     []byte   `db:"dek_wrapped" json:"-"`
	KeyVersion     int      `db:"key_version" json:"-"`
	ToolPrefixMode string   `db:"tool_prefix_mode" json:"toolPrefixMode"`
	CallTimeoutMs  int      `db:"call_timeout_ms" json:"callTimeoutMs"`
	LogArguments   bool     `db:"log_arguments" json:"logArguments"`
	AuthPolicy     string   `db:"auth_policy" json:"authPolicy"`     // AuthPolicyURL | AuthPolicyHeader | AuthPolicyOAuth
	AllowedCIDRs   []string `db:"allowed_cidrs" json:"allowedCidrs"` // empty = any client address
	KeyTTLDays     int      `db:"key_ttl_days" json:"keyTtlDays"`    // 0 = URLs never expire
	// ConnectorGuides serves the shipped guide of every connector present.
	ConnectorGuides bool `db:"connector_guides" json:"connectorGuides"`
	// OpenToAll: everyone in the organization may use the environment;
	// otherwise its admins and the people on its access list
	// (environment_members).
	OpenToAll       bool            `db:"open_to_all" json:"openToAll"`
	DLPEnabled      bool            `db:"dlp_enabled" json:"dlpEnabled"`
	DLPConfig       json.RawMessage `db:"dlp_config" json:"dlpConfig"`
	ConfigVersion   int64           `db:"config_version" json:"configVersion"`
	SuspendedAt     *time.Time `db:"suspended_at" json:"suspendedAt"`
	SuspendedReason *string    `db:"suspended_reason" json:"suspendedReason,omitempty"`
	DeletedAt       *time.Time `db:"deleted_at" json:"-"`
	CreatedAt       time.Time  `db:"created_at" json:"createdAt"`
	UpdatedAt       time.Time  `db:"updated_at" json:"updatedAt"`
}

// How agents may present an environment token (environments.auth_policy).
const (
	AuthPolicyURL    = "url"    // token in the URL, in a header, or OAuth
	AuthPolicyHeader = "header" // token in the Authorization header, or OAuth
	AuthPolicyOAuth  = "oauth"  // OAuth sign-in only
)

type EnvironmentKey struct {
	ID               string     `db:"id" json:"id"`
	EnvID            string     `db:"env_id" json:"envId"`
	UserID           *string    `db:"user_id" json:"userId"`
	Kind             string     `db:"kind" json:"kind"`
	TokenHash        string     `db:"token_hash" json:"-"`
	TokenPrefix      string     `db:"token_prefix" json:"tokenPrefix"`
	Label            string     `db:"label" json:"label"`
	OAuthClientID    *string    `db:"oauth_client_id" json:"oauthClientId"`
	RefreshTokenHash *string    `db:"refresh_token_hash" json:"-"`
	ExpiresAt        *time.Time `db:"expires_at" json:"expiresAt"`
	ExpiryNotifiedAt *time.Time `db:"expiry_notified_at" json:"-"`
	LastUsedAt       *time.Time `db:"last_used_at" json:"lastUsedAt"`
	RevokedAt        *time.Time `db:"revoked_at" json:"revokedAt"`
	CreatedAt        time.Time  `db:"created_at" json:"createdAt"`
}

type CatalogEntry struct {
	ID          string    `db:"id" json:"id"`
	Name        string    `db:"name" json:"name"`
	Description string    `db:"description" json:"description"`
	URL         string    `db:"url" json:"url"`
	Transport   string    `db:"transport" json:"transport"`
	AuthMode    string    `db:"auth_mode" json:"authMode"`
	SecretName  *string   `db:"secret_name" json:"secretName"`
	SecretHint  *string   `db:"secret_hint" json:"secretHint"`
	Icon        *string   `db:"icon" json:"icon"`
	Mono        string    `db:"mono" json:"mono"`
	DocsURL     *string   `db:"docs_url" json:"docsUrl"`
	Verified    bool      `db:"verified" json:"verified"`
	Active      bool      `db:"active" json:"active"`
	Sort        int       `db:"sort" json:"sort"`
	CreatedAt   time.Time `db:"created_at" json:"createdAt"`
	UpdatedAt   time.Time `db:"updated_at" json:"updatedAt"`

	// Registry import (source = registry) and probe results.
	Source          string          `db:"source" json:"source"`
	RegistryName    *string         `db:"registry_name" json:"registryName"`
	RegistryVersion *string         `db:"registry_version" json:"-"`
	RegistryStatus  *string         `db:"registry_status" json:"registryStatus,omitempty"`
	RegistrySeenAt  *time.Time      `db:"registry_seen_at" json:"-"`
	WebsiteURL      *string         `db:"website_url" json:"websiteUrl"`
	RepositoryURL   *string         `db:"repository_url" json:"repositoryUrl"`
	IconURL         *string         `db:"icon_url" json:"-"`
	HeaderName      *string         `db:"header_name" json:"headerName"`
	HeaderHints     json.RawMessage `db:"header_hints" json:"headerHints,omitempty"`
	HasLogo         bool            `db:"has_logo" json:"hasLogo"`
	LogoType        *string         `db:"logo_type" json:"-"`
	LogoTriedAt     *time.Time      `db:"logo_tried_at" json:"-"`
	ProbeStatus     *string         `db:"probe_status" json:"probeStatus"`
	ProbeReason     *string         `db:"probe_reason" json:"probeReason,omitempty"`
	ProbeTools      *int            `db:"probe_tools" json:"probeTools"`
	ProbedAt        *time.Time      `db:"probed_at" json:"probedAt"`
	OAuthIssuer     *string         `db:"oauth_issuer" json:"oauthIssuer,omitempty"`
	OAuthDCR        *bool           `db:"oauth_dcr" json:"oauthDcr,omitempty"`
	AuthLocked      bool            `db:"auth_locked" json:"authLocked"`
	// Stars is the GitHub star count of the server's repository (null =
	// unknown / not fetched); it drives popularity ranking in the catalogue.
	Stars          *int       `db:"stars" json:"stars"`
	StarsFetchedAt *time.Time `db:"stars_fetched_at" json:"-"`
	// OAuthReady is computed by the API: the provider registers clients
	// dynamically or a pre-registered app exists for its issuer.
	OAuthReady *bool `db:"-" json:"oauthReady,omitempty"`
	// Connectors run on the gateway (kind = connector); ConnectorSpec is
	// attached by the API for the setup form.
	Kind          string  `db:"kind" json:"kind"`
	Connector     *string `db:"connector" json:"connector"`
	ConnectorSpec any     `db:"-" json:"connectorSpec,omitempty"`
}

// OAuthApp is a pre-registered OAuth client at a provider that does not
// support dynamic client registration (GitHub, Slack…).
type OAuthApp struct {
	ID              string    `db:"id" json:"id"`
	Issuer          string    `db:"issuer" json:"issuer"`
	Name            string    `db:"name" json:"name"`
	ClientID        string    `db:"client_id" json:"clientId"`
	ClientSecretEnc []byte    `db:"client_secret_enc" json:"-"`
	TokenAuth       string    `db:"token_auth" json:"tokenAuth"` // post | basic | none
	Scopes          string    `db:"scopes" json:"scopes"`
	Notes           string    `db:"notes" json:"notes"`
	CreatedBy       *string   `db:"created_by" json:"createdBy"`
	CreatedAt       time.Time `db:"created_at" json:"createdAt"`
	UpdatedAt       time.Time `db:"updated_at" json:"updatedAt"`
}

type Secret struct {
	ID         string     `db:"id" json:"id"`
	EnvID      string     `db:"env_id" json:"envId"`
	Name       string     `db:"name" json:"name"`
	Ciphertext []byte     `db:"ciphertext" json:"-"`
	CreatedBy  *string    `db:"created_by" json:"createdBy"`
	CreatedAt  time.Time  `db:"created_at" json:"createdAt"`
	RotatedAt  *time.Time `db:"rotated_at" json:"rotatedAt"`
	LastUsedAt *time.Time `db:"last_used_at" json:"lastUsedAt"`
}

// HeaderTemplate is one extra header sent to an upstream; the value may
// reference secrets as {{secret:NAME}}.
type HeaderTemplate struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// ToolFilter restricts the tools an environment exposes from a server.
type ToolFilter struct {
	Mode  string   `json:"mode,omitempty"` // "", "allow" or "deny"
	Names []string `json:"names,omitempty"`
}

// ToolSnapshot is a cached upstream tool definition.
type ToolSnapshot struct {
	Name         string          `json:"name"`
	Title        string          `json:"title,omitempty"`
	Description  string          `json:"description,omitempty"`
	InputSchema  json.RawMessage `json:"inputSchema,omitempty"`
	OutputSchema json.RawMessage `json:"outputSchema,omitempty"`
	Annotations  json.RawMessage `json:"annotations,omitempty"`
}

type ToolServer struct {
	ID            string          `db:"id" json:"id"`
	EnvID         string          `db:"env_id" json:"envId"`
	CatalogID     *string         `db:"catalog_id" json:"catalogId"`
	Alias         string          `db:"alias" json:"alias"`
	Label         string          `db:"label" json:"label"`
	URL           string          `db:"url" json:"url"`
	Transport     string          `db:"transport" json:"transport"`
	AuthMode      string          `db:"auth_mode" json:"authMode"`
	HeaderName    string          `db:"header_name" json:"headerName"`
	SecretID      *string         `db:"secret_id" json:"secretId"`
	Headers       json.RawMessage `db:"headers" json:"headers"`
	Status        string          `db:"status" json:"status"`
	StatusReason  string          `db:"status_reason" json:"statusReason"`
	LastProbeAt   *time.Time      `db:"last_probe_at" json:"lastProbeAt"`
	ToolsSnapshot json.RawMessage `db:"tools_snapshot" json:"toolsSnapshot"`
	ToolFilter    json.RawMessage `db:"tool_filter" json:"toolFilter"`
	TimeoutMs     *int            `db:"timeout_ms" json:"timeoutMs"`
	CreatedAt     time.Time       `db:"created_at" json:"createdAt"`
	UpdatedAt     time.Time       `db:"updated_at" json:"updatedAt"`
	// Connectors (kind = connector): the gateway runs the tools itself.
	Kind            string          `db:"kind" json:"kind"`
	Connector       *string         `db:"connector" json:"connector"`
	ConnectorConfig json.RawMessage `db:"connector_config" json:"connectorConfig"`
	// Exorails Connect: reached through a customer machine's tunnel on one
	// of its declared routes instead of the public internet.
	MachineID *string `db:"machine_id" json:"machineId"`
	RouteID   *string `db:"route_id" json:"routeId"`
	// GrantMode says whose account an OAuth server uses (GrantShared or
	// GrantPersonal).
	GrantMode string `db:"grant_mode" json:"grantMode"`
	// ApprovalTools names upstream tools on this server (or "*" for every tool)
	// that pause for human approval before execution.
	ApprovalTools          []string `db:"approval_tools" json:"approvalTools"`
	ApprovalTimeoutSeconds int      `db:"approval_timeout_seconds" json:"approvalTimeoutSeconds"`
}

// NeedsApproval reports whether upstreamTool requires human approval before execution.
func (t ToolServer) NeedsApproval(upstreamTool string) bool {
	for _, n := range t.ApprovalTools {
		if n == "*" || n == upstreamTool {
			return true
		}
	}
	return false
}

// IsConnector reports whether the gateway runs this server's tools itself.
func (t ToolServer) IsConnector() bool { return t.Kind == KindConnector && t.Connector != nil }

// Personal reports whether each person authorizes this server with their
// own account.
func (t ToolServer) Personal() bool { return t.AuthMode == AuthOAuth && t.GrantMode == GrantPersonal }

// IsViaMachine reports whether the server is reached through a Connect agent.
func (t ToolServer) IsViaMachine() bool { return t.MachineID != nil && *t.MachineID != "" }

// ConnectorOptions decodes the connector configuration.
func (t ToolServer) ConnectorOptions() map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal(t.ConnectorConfig, &out)
	return out
}

// Tools decodes the cached tool snapshot.
func (t ToolServer) Tools() []ToolSnapshot {
	var out []ToolSnapshot
	_ = json.Unmarshal(t.ToolsSnapshot, &out)
	return out
}

// Filter decodes the tool filter.
func (t ToolServer) Filter() ToolFilter {
	var f ToolFilter
	_ = json.Unmarshal(t.ToolFilter, &f)
	return f
}

// ExtraHeaders decodes the header templates.
func (t ToolServer) ExtraHeaders() []HeaderTemplate {
	var out []HeaderTemplate
	_ = json.Unmarshal(t.Headers, &out)
	return out
}

type OAuthGrant struct {
	ID           string `db:"id" json:"id"`
	ToolServerID string `db:"tool_server_id" json:"toolServerId"`
	EnvID        string `db:"env_id" json:"envId"`
	// UserID is the person a personal grant belongs to; nil for the one
	// shared grant of a server.
	UserID              *string         `db:"user_id" json:"userId"`
	Resource            string          `db:"resource" json:"resource"`
	AuthorizationServer string          `db:"authorization_server" json:"authorizationServer"`
	ClientID            string          `db:"client_id" json:"clientId"`
	ClientSecretEnc     []byte          `db:"client_secret_enc" json:"-"`
	ClientMetadata      json.RawMessage `db:"client_metadata" json:"-"`
	AccessTokenEnc      []byte          `db:"access_token_enc" json:"-"`
	RefreshTokenEnc     []byte          `db:"refresh_token_enc" json:"-"`
	ExpiresAt           *time.Time      `db:"expires_at" json:"expiresAt"`
	Scopes              string          `db:"scopes" json:"scopes"`
	Status              string          `db:"status" json:"status"`
	StateHash           *string         `db:"state_hash" json:"-"`
	PKCEVerifierEnc     []byte          `db:"pkce_verifier_enc" json:"-"`
	LastError           string          `db:"last_error" json:"lastError"`
	CreatedAt           time.Time       `db:"created_at" json:"createdAt"`
	UpdatedAt           time.Time       `db:"updated_at" json:"updatedAt"`
}

// RegistrationInfo reads how our client was registered at the provider
// (cimd | dcr | app | custom) and how the token endpoint authenticates it.
func (g OAuthGrant) RegistrationInfo() (kind, tokenAuth string) {
	var m struct {
		Kind      string `json:"kind"`
		TokenAuth string `json:"token_auth"`
	}
	_ = json.Unmarshal(g.ClientMetadata, &m)
	return m.Kind, m.TokenAuth
}

// AppIssuer is the issuer the grant's pre-registered app is filed under:
// the authorization server, unless the grant says otherwise (a provider
// with per-tenant login domains and one app).
func (g OAuthGrant) AppIssuer() string {
	var m struct {
		AppIssuer string `json:"app_issuer"`
	}
	_ = json.Unmarshal(g.ClientMetadata, &m)
	if m.AppIssuer != "" {
		return m.AppIssuer
	}
	return g.AuthorizationServer
}

// Label is the vault label of one piece of the grant ("access", "refresh",
// "client", "pkce"). A personal grant's label names its person, so one
// person's ciphertext cannot be read as another's.
func (g OAuthGrant) Label(kind string) string {
	l := "oauth:" + kind + ":" + g.ToolServerID
	if g.UserID != nil {
		l += ":" + *g.UserID
	}
	return l
}

// Account is the address the provider reported for a personal grant.
func (g OAuthGrant) Account() string {
	var m struct {
		Account string `json:"account"`
	}
	_ = json.Unmarshal(g.ClientMetadata, &m)
	return m.Account
}

// AccountID is the provider's stable id of the account a shared grant's
// token belongs to (Drive permissionId, Graph user id), as a check of the
// token learnt it; "" when unknown.
func (g OAuthGrant) AccountID() string {
	var m struct {
		AccountID string `json:"account_id"`
	}
	_ = json.Unmarshal(g.ClientMetadata, &m)
	return m.AccountID
}

// Actor is the user who authorized the grant's account, recorded when the
// authorization started. A grant copied to another environment keeps the
// original's actor: the authorizer stays the authorizer.
func (g OAuthGrant) Actor() string {
	var m struct {
		Actor string `json:"actor"`
	}
	_ = json.Unmarshal(g.ClientMetadata, &m)
	return m.Actor
}

// Starter is the user whose authorization is in progress on the grant:
// the pending_actor of a shared grant someone else authorized, else the
// actor.
func (g OAuthGrant) Starter() string {
	var m struct {
		Actor   string `json:"actor"`
		Pending string `json:"pending_actor"`
	}
	_ = json.Unmarshal(g.ClientMetadata, &m)
	if m.Pending != "" {
		return m.Pending
	}
	return m.Actor
}

// ReturnTo is the console path the person goes back to after authorizing.
func (g OAuthGrant) ReturnTo() string {
	var m struct {
		ReturnTo string `json:"return_to"`
	}
	_ = json.Unmarshal(g.ClientMetadata, &m)
	return m.ReturnTo
}

type Call struct {
	ID           int64     `db:"id" json:"id"`
	TS           time.Time `db:"ts" json:"ts"`
	OrgID        string    `db:"org_id" json:"orgId"`
	EnvID        string    `db:"env_id" json:"envId"`
	KeyID        *string   `db:"key_id" json:"keyId"`
	ToolServerID *string   `db:"tool_server_id" json:"toolServerId"`
	ToolName     string    `db:"tool_name" json:"toolName"`
	Agent        string    `db:"agent" json:"agent"`
	Status       string    `db:"status" json:"status"`
	LatencyMs    int       `db:"latency_ms" json:"latencyMs"`
	UpstreamMs   int       `db:"upstream_ms" json:"upstreamMs"`
	InBytes      int       `db:"in_bytes" json:"inBytes"`
	OutBytes     int       `db:"out_bytes" json:"outBytes"`
	ErrorCode    *string   `db:"error_code" json:"errorCode"`
	ErrorText    *string   `db:"error_text" json:"errorText"`
}

type EnvDailyStat struct {
	EnvID      string    `db:"env_id" json:"envId"`
	Day        time.Time `db:"day" json:"day"`
	Calls      int64     `db:"calls" json:"calls"`
	Errors     int64     `db:"errors" json:"errors"`
	LatencySum int64     `db:"latency_sum" json:"latencySum"`
	LatencyP95 int       `db:"latency_p95" json:"latencyP95"`
}

type APIToken struct {
	ID         string     `db:"id" json:"id"`
	UserID     string     `db:"user_id" json:"userId"`
	OrgID      string     `db:"org_id" json:"orgId"`
	Name       string     `db:"name" json:"name"`
	TokenHash  string     `db:"token_hash" json:"-"`
	Prefix     string     `db:"prefix" json:"prefix"`
	Scopes     []string   `db:"scopes" json:"scopes"`
	LastUsedAt *time.Time `db:"last_used_at" json:"lastUsedAt"`
	RevokedAt  *time.Time `db:"revoked_at" json:"revokedAt"`
	CreatedAt  time.Time  `db:"created_at" json:"createdAt"`
}

type AuditEntry struct {
	ID      int64   `db:"id" json:"id"`
	OrgID   string  `db:"org_id" json:"orgId"`
	ActorID *string `db:"actor_id" json:"actorId"`
	// Who did it, for the console's audit log; nil once the account is gone.
	ActorName  *string         `db:"actor_name" json:"actorName,omitempty"`
	ActorEmail *string         `db:"actor_email" json:"actorEmail,omitempty"`
	Action     string          `db:"action" json:"action"`
	TargetType string          `db:"target_type" json:"targetType"`
	TargetID   string          `db:"target_id" json:"targetId"`
	Meta       json.RawMessage `db:"meta" json:"meta"`
	IP         *string         `db:"ip" json:"ip"`
	TS         time.Time       `db:"ts" json:"ts"`
}

type AdminAuditEntry struct {
	ID         int64           `db:"id" json:"id"`
	ActorID    *string         `db:"actor_id" json:"actorId"`
	Action     string          `db:"action" json:"action"`
	TargetType string          `db:"target_type" json:"targetType"`
	TargetID   string          `db:"target_id" json:"targetId"`
	Before     json.RawMessage `db:"before" json:"before"`
	After      json.RawMessage `db:"after" json:"after"`
	IP         *string         `db:"ip" json:"ip"`
	TS         time.Time       `db:"ts" json:"ts"`
}

type FeatureFlag struct {
	Key         string          `db:"key" json:"key"`
	Enabled     bool            `db:"enabled" json:"enabled"`
	OrgIDs      json.RawMessage `db:"org_ids" json:"orgIds"`
	RolloutPct  int             `db:"rollout_pct" json:"rolloutPct"`
	Description string          `db:"description" json:"description"`
	UpdatedBy   *string         `db:"updated_by" json:"updatedBy"`
	UpdatedAt   time.Time       `db:"updated_at" json:"updatedAt"`
}

type Announcement struct {
	ID        string     `db:"id" json:"id"`
	Kind      string     `db:"kind" json:"kind"`
	Text      string     `db:"text" json:"text"`
	Audience  string     `db:"audience" json:"audience"`
	StartsAt  time.Time  `db:"starts_at" json:"startsAt"`
	EndsAt    *time.Time `db:"ends_at" json:"endsAt"`
	CreatedBy *string    `db:"created_by" json:"createdBy"`
	CreatedAt time.Time  `db:"created_at" json:"createdAt"`
}

type SupportNote struct {
	ID        string    `db:"id" json:"id"`
	OrgID     *string   `db:"org_id" json:"orgId"`
	UserID    *string   `db:"user_id" json:"userId"`
	AuthorID  *string   `db:"author_id" json:"authorId"`
	Body      string    `db:"body" json:"body"`
	CreatedAt time.Time `db:"created_at" json:"createdAt"`
}

type EnterpriseLead struct {
	ID      string          `db:"id" json:"id"`
	Name    string          `db:"name" json:"name"`
	Email   string          `db:"email" json:"email"`
	Company string          `db:"company" json:"company"`
	Volume  string          `db:"volume" json:"volume"`
	Needs   json.RawMessage `db:"needs" json:"needs"`
	Message string          `db:"message" json:"message"`
	Status  string          `db:"status" json:"status"`
	OwnerID *string         `db:"owner_id" json:"ownerId"`
	// Scored on arrival: cold outreach is filed as spam rather than mailed
	// to staff, and the reasons say why.
	SpamScore   int       `db:"spam_score" json:"spamScore"`
	SpamReasons string    `db:"spam_reasons" json:"spamReasons"`
	CreatedAt   time.Time `db:"created_at" json:"createdAt"`
	UpdatedAt   time.Time `db:"updated_at" json:"updatedAt"`
}

type ChangelogEntry struct {
	ID          string     `db:"id" json:"id"`
	Slug        string     `db:"slug" json:"slug"`
	Title       string     `db:"title" json:"title"`
	BodyMD      string     `db:"body_md" json:"bodyMd"`
	Tags        []string   `db:"tags" json:"tags"`
	PublishedAt *time.Time `db:"published_at" json:"publishedAt"`
	CreatedBy   *string    `db:"created_by" json:"createdBy"`
	CreatedAt   time.Time  `db:"created_at" json:"createdAt"`
	UpdatedAt   time.Time  `db:"updated_at" json:"updatedAt"`
}

type Incident struct {
	ID         string          `db:"id" json:"id"`
	Title      string          `db:"title" json:"title"`
	Status     string          `db:"status" json:"status"`
	Components []string        `db:"components" json:"components"`
	Updates    json.RawMessage `db:"updates" json:"updates"`
	StartedAt  time.Time       `db:"started_at" json:"startedAt"`
	ResolvedAt *time.Time      `db:"resolved_at" json:"resolvedAt"`
	CreatedAt  time.Time       `db:"created_at" json:"createdAt"`
	UpdatedAt  time.Time       `db:"updated_at" json:"updatedAt"`
}

type JobRun struct {
	ID          int64           `db:"id" json:"id"`
	Job         string          `db:"job" json:"job"`
	StartedAt   time.Time       `db:"started_at" json:"startedAt"`
	FinishedAt  *time.Time      `db:"finished_at" json:"finishedAt"`
	Status      string          `db:"status" json:"status"`
	Stats       json.RawMessage `db:"stats" json:"stats"`
	Error       *string         `db:"error" json:"error"`
	TriggeredBy string          `db:"triggered_by" json:"triggeredBy"`
}

type OAuthClient struct {
	ID           string          `db:"id" json:"clientId"`
	Name         string          `db:"name" json:"name"`
	Kind         string          `db:"kind" json:"kind"`
	RedirectURIs json.RawMessage `db:"redirect_uris" json:"redirectUris"`
	Metadata     json.RawMessage `db:"metadata" json:"-"`
	CreatedAt    time.Time       `db:"created_at" json:"createdAt"`
}

type OAuthCode struct {
	CodeHash      string     `db:"code_hash"`
	ClientID      string     `db:"client_id"`
	UserID        string     `db:"user_id"`
	EnvID         string     `db:"env_id"`
	RedirectURI   string     `db:"redirect_uri"`
	CodeChallenge string     `db:"code_challenge"`
	Scope         string     `db:"scope"`
	ExpiresAt     time.Time  `db:"expires_at"`
	UsedAt        *time.Time `db:"used_at"`
}

// ---- Exorails Connect: machines, routes, enrolment ----

// Machine statuses.
const (
	MachineStatusPending  = "pending"
	MachineStatusActive   = "active"
	MachineStatusDisabled = "disabled"
)

// Machine is a customer host running the Connect agent. Its token is stored
// hashed and never returned after enrolment.
type Machine struct {
	ID         string     `db:"id" json:"id"`
	OrgID      string     `db:"org_id" json:"orgId"`
	Name       string     `db:"name" json:"name"`
	OS         string     `db:"os" json:"os"`
	Arch       string     `db:"arch" json:"arch"`
	Version    string     `db:"version" json:"version"`
	Status     string     `db:"status" json:"status"`
	LastSeenAt *time.Time `db:"last_seen_at" json:"lastSeenAt"`
	CreatedBy  *string    `db:"created_by" json:"-"`
	CreatedAt  time.Time  `db:"created_at" json:"createdAt"`
	UpdatedAt  time.Time  `db:"updated_at" json:"updatedAt"`
	// Hostname and Addresses are what the agent reported of its machine at
	// its last connection (connect.AddrsHeader).
	Hostname  string   `db:"hostname" json:"hostname"`
	Addresses []string `db:"addresses" json:"addresses"`
}

// MachineMetrics is the latest CPU, memory and root disk snapshot reported by
// exorails-connect and cached briefly in Redis while the machine is live.
type MachineMetrics struct {
	CPUPct      float64   `json:"cpuPct"`
	CPUCores    int       `json:"cpuCores"`
	Load1       float64   `json:"load1"`
	MemPct      float64   `json:"memPct"`
	MemUsedMB   int64     `json:"memUsedMb"`
	MemTotalMB  int64     `json:"memTotalMb"`
	DiskPct     float64   `json:"diskPct"`
	DiskUsedGB  float64   `json:"diskUsedGb"`
	DiskTotalGB float64   `json:"diskTotalGb"`
	SampledAt   time.Time `json:"sampledAt"`
}

// MachineRoute is a host:port the agent may open on behalf of the gateway.
type MachineRoute struct {
	ID        string    `db:"id" json:"id"`
	MachineID string    `db:"machine_id" json:"machineId"`
	Name      string    `db:"name" json:"name"`
	Host      string    `db:"host" json:"host"`
	Port      int       `db:"port" json:"port"`
	CreatedAt time.Time `db:"created_at" json:"createdAt"`
}

// Target returns the host:port the route opens.
func (r MachineRoute) Target() string { return net.JoinHostPort(r.Host, strconv.Itoa(r.Port)) }

// MachineEnv attaches a machine to an environment, optionally restricted to
// some of its routes (RouteIDs nil = every route).
type MachineEnv struct {
	MachineID string    `db:"machine_id" json:"machineId"`
	EnvID     string    `db:"env_id" json:"envId"`
	RouteIDs  []string  `db:"route_ids" json:"routeIds"`
	CreatedAt time.Time `db:"created_at" json:"createdAt"`
}

// EnrollToken is a single-use, short-lived token that lets an agent join an
// organization (and, when EnvID is set, an environment).
type EnrollToken struct {
	ID        string     `db:"id" json:"id"`
	OrgID     string     `db:"org_id" json:"orgId"`
	EnvID     *string    `db:"env_id" json:"envId"`
	TokenHash string     `db:"token_hash" json:"-"`
	ExpiresAt time.Time  `db:"expires_at" json:"expiresAt"`
	UsedAt    *time.Time `db:"used_at" json:"usedAt"`
	UsedBy    *string    `db:"used_by" json:"usedBy"`
	CreatedBy *string    `db:"created_by" json:"-"`
	CreatedAt time.Time  `db:"created_at" json:"createdAt"`
}

// MachineEvent is a line of a machine's activity log (connected, stream
// denied, route added…).
type MachineEvent struct {
	ID        int64           `db:"id" json:"id"`
	MachineID string          `db:"machine_id" json:"machineId"`
	TS        time.Time       `db:"ts" json:"ts"`
	Kind      string          `db:"kind" json:"kind"`
	Meta      json.RawMessage `db:"meta" json:"meta"`
}

// WorkerHeartbeatKey is the Redis key the worker beats into while it runs
// (a WorkerHeartbeat as JSON, expiring after three missed beats); Admin →
// System reads it.
const WorkerHeartbeatKey = "ops:worker_heartbeat"

// WorkerHeartbeat is what the worker says of itself at each beat.
type WorkerHeartbeat struct {
	At        time.Time `json:"at"`
	StartedAt time.Time `json:"startedAt"`
	Version   string    `json:"version"`
	Cron      bool      `json:"cron"`
}

// Approval statuses for human-in-the-loop tool calls.
const (
	ApprovalPending  = "pending"
	ApprovalApproved = "approved"
	ApprovalDenied   = "denied"
	ApprovalExpired  = "expired"
	ApprovalCanceled = "canceled"
)

// OrgWebhook is an outbound webhook endpoint configured for an organization.
type OrgWebhook struct {
	ID         string     `db:"id" json:"id"`
	OrgID      string     `db:"org_id" json:"orgId"`
	Name       string     `db:"name" json:"name"`
	Kind       string     `db:"kind" json:"kind"` // generic | slack | discord
	URL        string     `db:"url" json:"url"`
	SecretEnc  []byte     `db:"secret_enc" json:"-"`
	Events     []string   `db:"events" json:"events"`
	Enabled    bool       `db:"enabled" json:"enabled"`
	LastStatus *int       `db:"last_status" json:"lastStatus"`
	LastError  string     `db:"last_error" json:"lastError"`
	LastSentAt *time.Time `db:"last_sent_at" json:"lastSentAt"`
	CreatedAt  time.Time  `db:"created_at" json:"createdAt"`
	UpdatedAt  time.Time  `db:"updated_at" json:"updatedAt"`
}

// ToolApproval is a human-in-the-loop approval request for one MCP tool call.
type ToolApproval struct {
	ID                string          `db:"id" json:"id"`
	OrgID             string          `db:"org_id" json:"orgId"`
	EnvID             string          `db:"env_id" json:"envId"`
	ToolServerID      string          `db:"tool_server_id" json:"toolServerId"`
	ToolName          string          `db:"tool_name" json:"toolName"`
	ExposedName       string          `db:"exposed_name" json:"exposedName"`
	ServerAlias       string          `db:"server_alias" json:"serverAlias"`
	ArgumentsRedacted json.RawMessage `db:"arguments_redacted" json:"argumentsRedacted"`
	RequestedBy       *string         `db:"requested_by" json:"requestedBy"`
	RequestedByLabel  string          `db:"requested_by_label" json:"requestedByLabel"`
	Agent             string          `db:"agent" json:"agent"`
	Status            string          `db:"status" json:"status"`
	DecidedBy         *string         `db:"decided_by" json:"decidedBy"`
	DecisionNote      string          `db:"decision_note" json:"decisionNote"`
	ExpiresAt         time.Time       `db:"expires_at" json:"expiresAt"`
	DecidedAt         *time.Time      `db:"decided_at" json:"decidedAt"`
	CreatedAt         time.Time       `db:"created_at" json:"createdAt"`
	// Enriched fields populated by listing queries.
	EnvName        string  `db:"env_name" json:"envName,omitempty"`
	EnvSlug        string  `db:"env_slug" json:"envSlug,omitempty"`
	DecidedByEmail *string `db:"decided_by_email" json:"decidedByEmail,omitempty"`
}
