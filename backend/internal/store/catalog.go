package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
)

// ---- Catalog ----

// catalogCols never includes the logo bytes: they are served separately.
const catalogCols = `id, name, description, url, transport, auth_mode, secret_name, secret_hint, icon, mono, docs_url, verified, active, sort, created_at, updated_at,
	source, registry_name, registry_version, registry_status, registry_seen_at, website_url, repository_url, icon_url, header_name, header_hints,
	(logo is not null) as has_logo, logo_type, logo_tried_at, probe_status, probe_reason, probe_tools, probed_at, oauth_issuer, oauth_dcr, auth_locked, kind, connector, stars, stars_fetched_at`

// Catalog lists the curated entries: the hand-picked ones plus registry
// entries an admin marked verified. The rest of the registry is searched.
func (s *Store) Catalog(ctx context.Context, includeInactive bool) ([]model.CatalogEntry, error) {
	q := `select ` + catalogCols + ` from catalog_entries where (source = 'manual' or verified)`
	if !includeInactive {
		q += ` and active`
	}
	return many[model.CatalogEntry](ctx, s.db, q+` order by verified desc, sort, stars desc nulls last, name`)
}

// CatalogSearch finds active entries matching q across the whole catalogue,
// curated first, then servers that answered a probe.
func (s *Store) CatalogSearch(ctx context.Context, q string, limit int) ([]model.CatalogEntry, error) {
	return s.CatalogSearchPage(ctx, q, limit, 0)
}

// CountCatalogSearch is the size of the list CatalogSearchPage pages through.
func (s *Store) CountCatalogSearch(ctx context.Context, q string) (int, error) {
	q = strings.TrimSpace(q)
	var n int
	err := s.db.QueryRow(ctx, `select count(*) from catalog_entries
		where active and ($1 = '' or search @@ plainto_tsquery('simple', $1) or name ilike '%' || $1 || '%'
			or split_part(coalesce(registry_name, ''), '/', 2) ilike '%' || $1 || '%' or split_part(url, '/', 3) ilike '%' || $1 || '%')`, q).Scan(&n)
	return n, wrap(err)
}

// CatalogSearchPage is CatalogSearch from an offset.
func (s *Store) CatalogSearchPage(ctx context.Context, q string, limit, offset int) ([]model.CatalogEntry, error) {
	q = strings.TrimSpace(q)
	if limit <= 0 || limit > 200 {
		limit = 40
	}
	if offset < 0 {
		offset = 0
	}
	// The registry namespace (io.github.<owner>) is not searched: "github"
	// must not match every community server.
	return many[model.CatalogEntry](ctx, s.db, `select `+catalogCols+` from catalog_entries
		where active and ($1 = '' or search @@ plainto_tsquery('simple', $1) or name ilike '%' || $1 || '%'
			or split_part(coalesce(registry_name, ''), '/', 2) ilike '%' || $1 || '%' or split_part(url, '/', 3) ilike '%' || $1 || '%')
		order by verified desc, (source = 'manual') desc, (name ilike '%' || $1 || '%') desc, (name ilike $1 || '%') desc,
			stars desc nulls last, (probe_status in ('ok', 'auth')) desc nulls last, (logo is not null) desc,
			ts_rank(search, plainto_tsquery('simple', $1)) desc, sort, name
		limit $2 offset $3`, q, limit, offset)
}

// CatalogAdminList is the admin view: optional search, optional source.
func (s *Store) CatalogAdminList(ctx context.Context, q, source string, limit int) ([]model.CatalogEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	return many[model.CatalogEntry](ctx, s.db, `select `+catalogCols+` from catalog_entries
		where ($1 = '' or search @@ plainto_tsquery('simple', $1) or name ilike '%' || $1 || '%' or registry_name ilike '%' || $1 || '%' or url ilike '%' || $1 || '%' or id = $1)
		  and ($2 = '' or source = $2 or ($2 = 'verified' and verified))
		order by (source = 'manual') desc, verified desc, stars desc nulls last, sort, name limit $3`, strings.TrimSpace(q), source, limit)
}

// CatalogStats summarizes the catalogue for the admin.
type CatalogStats struct {
	Curated        int64      `db:"curated" json:"curated"`
	Registry       int64      `db:"registry" json:"registry"`
	RegistryActive int64      `db:"registry_active" json:"registryActive"`
	Verified       int64      `db:"verified" json:"verified"`
	Logos          int64      `db:"logos" json:"logos"`
	LogoTried      int64      `db:"logo_tried" json:"logoTried"`
	Probed         int64      `db:"probed" json:"probed"`
	ProbeOK        int64      `db:"probe_ok" json:"probeOk"`
	ProbeAuth      int64      `db:"probe_auth" json:"probeAuth"`
	ProbeFailed    int64      `db:"probe_failed" json:"probeFailed"`
	OAuth          int64      `db:"oauth" json:"oauth"`
	WithStars      int64      `db:"with_stars" json:"withStars"`
	LastSync       *time.Time `db:"last_sync" json:"lastSync"`
}

func (s *Store) CatalogStats(ctx context.Context) (*CatalogStats, error) {
	return one[CatalogStats](ctx, s.db, `select
		count(*) filter (where source = 'manual') as curated,
		count(*) filter (where source = 'registry') as registry,
		count(*) filter (where source = 'registry' and active) as registry_active,
		count(*) filter (where verified) as verified,
		count(*) filter (where logo is not null) as logos,
		count(*) filter (where logo_tried_at is not null) as logo_tried,
		count(*) filter (where probed_at is not null) as probed,
		count(*) filter (where probe_status = 'ok') as probe_ok,
		count(*) filter (where probe_status = 'auth') as probe_auth,
		count(*) filter (where probe_status in ('unreachable', 'error')) as probe_failed,
		count(*) filter (where auth_mode = 'oauth' and active) as oauth,
		count(*) filter (where stars is not null) as with_stars,
		max(registry_seen_at) as last_sync
		from catalog_entries`)
}

func (s *Store) CatalogEntry(ctx context.Context, id string) (*model.CatalogEntry, error) {
	return one[model.CatalogEntry](ctx, s.db, `select `+catalogCols+` from catalog_entries where id = $1`, id)
}

// CatalogLogo returns the stored logo of an entry.
func (s *Store) CatalogLogo(ctx context.Context, id string) (data []byte, contentType string, updatedAt time.Time, err error) {
	err = wrap(s.db.QueryRow(ctx, `select logo, coalesce(logo_type, ''), coalesce(logo_tried_at, updated_at) from catalog_entries where id = $1 and logo is not null`, id).Scan(&data, &contentType, &updatedAt))
	return
}

// UpsertCatalogEntry writes the manual fields of an entry. Registry fields
// are left alone; the auth mode becomes admin-locked.
func (s *Store) UpsertCatalogEntry(ctx context.Context, e *model.CatalogEntry) error {
	if e.Kind == "" {
		e.Kind = model.KindRemote
	}
	_, err := exec(ctx, s.db, `insert into catalog_entries (id, name, description, url, transport, auth_mode, secret_name, secret_hint, icon, mono, docs_url, verified, active, sort, header_name, auth_locked, kind, connector)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,true,$16,$17)
		on conflict (id) do update set name = excluded.name, description = excluded.description, url = excluded.url, transport = excluded.transport, auth_mode = excluded.auth_mode,
		secret_name = excluded.secret_name, secret_hint = excluded.secret_hint, icon = excluded.icon, mono = excluded.mono, docs_url = excluded.docs_url, verified = excluded.verified,
		active = excluded.active, sort = excluded.sort, header_name = excluded.header_name, auth_locked = true, kind = excluded.kind, connector = excluded.connector,
		probed_at = case when catalog_entries.url is distinct from excluded.url then null else catalog_entries.probed_at end, updated_at = now()`,
		e.ID, e.Name, e.Description, e.URL, e.Transport, e.AuthMode, e.SecretName, e.SecretHint, e.Icon, e.Mono, e.DocsURL, e.Verified, e.Active, e.Sort, e.HeaderName, e.Kind, e.Connector)
	return err
}

// SetCatalogVerified flips the curated flag of an entry.
func (s *Store) SetCatalogVerified(ctx context.Context, id string, verified bool) error {
	return execOne(ctx, s.db, `update catalog_entries set verified = $2, updated_at = now() where id = $1`, id, verified)
}

func (s *Store) DeleteCatalogEntry(ctx context.Context, id string) error {
	return execOne(ctx, s.db, `delete from catalog_entries where id = $1`, id)
}

// CatalogAdoption counts environments using each catalog entry.
func (s *Store) CatalogAdoption(ctx context.Context) (map[string]int, error) {
	rows, err := s.db.Query(ctx, `select catalog_id, count(*) from tool_servers where catalog_id is not null group by catalog_id`)
	if err != nil {
		return nil, wrap(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// ---- Registry import ----

// RegistryEntry is one remote server as mapped from the MCP Registry.
type RegistryEntry struct {
	RegistryName  string
	Version       string
	Status        string // active | deprecated | deleted
	Name          string
	Description   string
	URL           string
	Transport     string
	AuthMode      string // none | token | header | oauth
	HeaderName    string
	SecretHint    string
	HeaderHints   json.RawMessage
	WebsiteURL    string
	RepositoryURL string
	IconURL       string
}

// RegistryEntryID derives a stable, unique id from a registry name.
func RegistryEntryID(registryName string) string {
	sum := sha256.Sum256([]byte(registryName))
	slug := strings.Trim(ids.Slugify(strings.NewReplacer("/", "-", ".", "-").Replace(registryName)), "-")
	if len(slug) > 80 {
		slug = slug[:80]
	}
	return "r-" + slug + "-" + hex.EncodeToString(sum[:3])
}

// UpsertRegistryEntries writes a batch of registry servers. A curated entry
// with the same URL is linked instead of duplicated. Existing rows keep
// their admin decisions (verified, sort, locked auth mode, active unless the
// registry deprecated the server).
func (s *Store) UpsertRegistryEntries(ctx context.Context, entries []RegistryEntry, seenAt time.Time) (inserted, updated, linked int, err error) {
	curated := map[string]bool{}
	rows, err := s.db.Query(ctx, `select url from catalog_entries where source = 'manual' and registry_name is null and url <> ''`)
	if err != nil {
		return 0, 0, 0, wrap(err)
	}
	for rows.Next() {
		var u string
		if rows.Scan(&u) == nil {
			curated[normURL(u)] = true
		}
	}
	rows.Close()
	for _, e := range entries {
		if curated[normURL(e.URL)] {
			n, err := exec(ctx, s.db, `update catalog_entries set registry_name = $1, registry_version = $2, registry_status = $3, registry_seen_at = $4,
				website_url = coalesce(website_url, nullif($5, '')), repository_url = coalesce(repository_url, nullif($6, '')), icon_url = coalesce(icon_url, nullif($7, '')), updated_at = now()
				where source = 'manual' and registry_name is null and lower(trim(trailing '/' from url)) = $8`,
				e.RegistryName, e.Version, e.Status, seenAt, e.WebsiteURL, e.RepositoryURL, e.IconURL, normURL(e.URL))
			if err == nil && n > 0 {
				linked++
				delete(curated, normURL(e.URL))
				continue
			}
		}
		var wasInserted bool
		hints := e.HeaderHints
		if len(hints) == 0 {
			hints = json.RawMessage("null")
		}
		err := s.db.QueryRow(ctx, `insert into catalog_entries (id, name, description, url, transport, auth_mode, secret_hint, header_name, header_hints, mono, source, registry_name, registry_version, registry_status, registry_seen_at, website_url, repository_url, icon_url, verified, active, sort)
			values ($1,$2,$3,$4,$5,$6,nullif($7,''),nullif($8,''),$9,$10,'registry',$11,$12,$13,$14,nullif($15,''),nullif($16,''),nullif($17,''),false,$18,1000)
			on conflict (registry_name) where registry_name is not null do update set
				name = case when catalog_entries.source = 'manual' then catalog_entries.name else excluded.name end,
				description = case when catalog_entries.source = 'manual' then catalog_entries.description else excluded.description end,
				url = case when catalog_entries.source = 'manual' then catalog_entries.url else excluded.url end,
				transport = case when catalog_entries.source = 'manual' then catalog_entries.transport else excluded.transport end,
				auth_mode = case when catalog_entries.auth_locked or catalog_entries.probe_status is not null then catalog_entries.auth_mode else excluded.auth_mode end,
				secret_hint = coalesce(catalog_entries.secret_hint, excluded.secret_hint), header_name = coalesce(catalog_entries.header_name, excluded.header_name), header_hints = excluded.header_hints,
				registry_version = excluded.registry_version, registry_status = excluded.registry_status, registry_seen_at = excluded.registry_seen_at,
				website_url = excluded.website_url, repository_url = excluded.repository_url, icon_url = excluded.icon_url,
				active = case when excluded.registry_status <> 'active' then false else catalog_entries.active end,
				probed_at = case when catalog_entries.url is distinct from excluded.url then null else catalog_entries.probed_at end,
				updated_at = now()
			returning (xmax = 0)`,
			RegistryEntryID(e.RegistryName), e.Name, e.Description, e.URL, e.Transport, e.AuthMode, e.SecretHint, e.HeaderName, hints, monoOf(e.Name), e.RegistryName, e.Version, e.Status, seenAt,
			e.WebsiteURL, e.RepositoryURL, e.IconURL, e.Status == "active").Scan(&wasInserted)
		if err != nil {
			return inserted, updated, linked, wrap(err)
		}
		if wasInserted {
			inserted++
		} else {
			updated++
		}
	}
	return inserted, updated, linked, nil
}

// MarkRegistryUnseen deactivates registry entries a full sync did not see.
func (s *Store) MarkRegistryUnseen(ctx context.Context, syncStart time.Time) (int64, error) {
	return exec(ctx, s.db, `update catalog_entries set registry_status = 'deleted', active = false, updated_at = now()
		where source = 'registry' and (registry_seen_at is null or registry_seen_at < $1) and registry_status is distinct from 'deleted'`, syncStart)
}

// CatalogDueForProbe lists active entries with a fixed URL never probed or
// probed before age (curated ones first: their OAuth discovery feeds the
// dashboard's readiness flag).
func (s *Store) CatalogDueForProbe(ctx context.Context, age time.Duration, limit int) ([]model.CatalogEntry, error) {
	return many[model.CatalogEntry](ctx, s.db, `select `+catalogCols+` from catalog_entries where active and url <> '' and kind = 'remote'
		and (probed_at is null or probed_at < now() - $1::interval) order by (source = 'manual') desc, verified desc, probed_at nulls first, name limit $2`, age, limit)
}

// CatalogProbeResult is what a probe learned about an entry.
type CatalogProbeResult struct {
	Status   string // ok | auth | unreachable | error
	Reason   string
	Tools    int
	AuthMode string // "" keeps the current mode
	Issuer   string
	DCR      *bool
}

func (s *Store) SetCatalogProbe(ctx context.Context, id string, r CatalogProbeResult) error {
	return execOne(ctx, s.db, `update catalog_entries set probe_status = $2, probe_reason = $3, probe_tools = $4, probed_at = now(),
		auth_mode = case when auth_locked or $5 = '' then auth_mode else $5 end,
		oauth_issuer = coalesce(nullif($6, ''), oauth_issuer), oauth_dcr = coalesce($7, oauth_dcr), updated_at = now() where id = $1`,
		id, r.Status, r.Reason, r.Tools, r.AuthMode, r.Issuer, r.DCR)
}

// CatalogDueForLogo lists active entries without a logo that were never
// tried, or tried before retryAge.
func (s *Store) CatalogDueForLogo(ctx context.Context, retryAge time.Duration, limit int) ([]model.CatalogEntry, error) {
	return many[model.CatalogEntry](ctx, s.db, `select `+catalogCols+` from catalog_entries where active and logo is null
		and (logo_tried_at is null or logo_tried_at < now() - $1::interval) order by logo_tried_at nulls first, verified desc, (source = 'manual') desc, name limit $2`, retryAge, limit)
}

// SetCatalogLogo stores a logo (nil marks the attempt without a result).
func (s *Store) SetCatalogLogo(ctx context.Context, id string, logo []byte, contentType string) error {
	return execOne(ctx, s.db, `update catalog_entries set logo = $2, logo_type = nullif($3, ''), logo_tried_at = now(), updated_at = now() where id = $1`, id, logo, contentType)
}

// CatalogDueForStars lists active entries with a GitHub repository whose star
// count was never fetched, or fetched before age. The most visible entries
// (curated, verified, answering) come first so their count is freshest.
func (s *Store) CatalogDueForStars(ctx context.Context, age time.Duration, limit int) ([]model.CatalogEntry, error) {
	return many[model.CatalogEntry](ctx, s.db, `select `+catalogCols+` from catalog_entries
		where active and repository_url ilike 'https://github.com/%'
		and (stars_fetched_at is null or stars_fetched_at < now() - $1::interval)
		order by verified desc, (source = 'manual') desc, (probe_status = 'ok') desc, stars_fetched_at nulls first, name limit $2`, age, limit)
}

// SetCatalogStars records a star count (nil = repository not found); the
// fetched-at stamp is always set so an entry is not re-fetched immediately.
func (s *Store) SetCatalogStars(ctx context.Context, id string, stars *int) error {
	return execOne(ctx, s.db, `update catalog_entries set stars = $2, stars_fetched_at = now(), updated_at = now() where id = $1`, id, stars)
}

// ---- OAuth apps (pre-registered clients) ----

const oauthAppCols = `id, issuer, name, client_id, client_secret_enc, token_auth, scopes, notes, created_by, created_at, updated_at`

func (s *Store) OAuthApps(ctx context.Context) ([]model.OAuthApp, error) {
	return many[model.OAuthApp](ctx, s.db, `select `+oauthAppCols+` from oauth_apps order by name`)
}

func (s *Store) OAuthApp(ctx context.Context, id string) (*model.OAuthApp, error) {
	return one[model.OAuthApp](ctx, s.db, `select `+oauthAppCols+` from oauth_apps where id = $1`, id)
}

// OAuthAppByIssuer matches an authorization server: exact issuer first, then
// the same host.
func (s *Store) OAuthAppByIssuer(ctx context.Context, issuer string) (*model.OAuthApp, error) {
	norm := normURL(issuer)
	host := ""
	if u, err := url.Parse(issuer); err == nil {
		host = strings.ToLower(u.Host)
	}
	return one[model.OAuthApp](ctx, s.db, `select `+oauthAppCols+` from oauth_apps
		where lower(trim(trailing '/' from issuer)) = $1 or ($2 <> '' and lower(split_part(split_part(issuer, '://', 2), '/', 1)) = $2)
		order by (lower(trim(trailing '/' from issuer)) = $1) desc limit 1`, norm, host)
}

// UpsertOAuthApp writes an app; a nil secret keeps the stored one.
func (s *Store) UpsertOAuthApp(ctx context.Context, app *model.OAuthApp) error {
	if app.ID == "" {
		app.ID = ids.NewString()
	}
	_, err := exec(ctx, s.db, `insert into oauth_apps (id, issuer, name, client_id, client_secret_enc, token_auth, scopes, notes, created_by)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		on conflict (id) do update set issuer = excluded.issuer, name = excluded.name, client_id = excluded.client_id,
		client_secret_enc = coalesce(excluded.client_secret_enc, oauth_apps.client_secret_enc), token_auth = excluded.token_auth, scopes = excluded.scopes, notes = excluded.notes, updated_at = now()`,
		app.ID, strings.TrimRight(strings.TrimSpace(app.Issuer), "/"), app.Name, app.ClientID, app.ClientSecretEnc, app.TokenAuth, app.Scopes, app.Notes, app.CreatedBy)
	return err
}

func (s *Store) DeleteOAuthApp(ctx context.Context, id string) error {
	return execOne(ctx, s.db, `delete from oauth_apps where id = $1`, id)
}

func normURL(u string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(u), "/"))
}

func monoOf(name string) string {
	r := []rune(strings.TrimSpace(name))
	if len(r) == 0 {
		return "??"
	}
	if len(r) == 1 {
		return strings.ToUpper(string(r))
	}
	return strings.ToUpper(string(r[0])) + string(r[1])
}
