package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
)

// Salesforce through its REST API, on an OAuth grant obtained at the
// customer's My Domain. The connected app is the deployment's (registered
// once, usable by every org) or the customer's own external client app.

// SalesforceAppIssuer is where a Salesforce connected app is registered in
// the app registry: one app serves every My Domain.
const SalesforceAppIssuer = "https://login.salesforce.com"

const salesforceAPI = "/services/data/v62.0"

func init() { register(salesforceConnector{}) }

type salesforceConnector struct{}

func (salesforceConnector) Spec() Spec {
	return Spec{
		Type: "salesforce", Name: "Salesforce", SecretKind: SecretKindOAuth,
		Description: "Query and search the Salesforce org you authorize (accounts, contacts, opportunities, cases, any object); create and update records when read-only is off. Authorized with Salesforce, nothing to paste.",
		SecretLabel: "Salesforce account", SecretHint: "Authorized with Salesforce",
		Fields: []Field{
			{Key: "domain", Label: "My Domain URL", Type: "text", Placeholder: "https://acme.my.salesforce.com", Required: true, Hint: "Setup → My Domain. Sandboxes end in .sandbox.my.salesforce.com."},
			{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: "On: query, search, read. Off: agents can also create and update records."},
			{Key: "maxRows", Label: "Row limit", Type: "number", Default: 200, Hint: "Records returned per query (max 2000)."},
		},
		Docs: "/docs/connectors#salesforce",
	}
}

var myDomainRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*\.(my\.salesforce\.com|my\.salesforce-setup\.com|my\.site\.com)$`)

func (salesforceConnector) Validate(cfg Config) (Config, error) {
	d := strings.TrimRight(strings.ToLower(cfg.str("domain", "")), "/")
	if d == "" {
		return nil, errors.New("domain is required")
	}
	if !strings.Contains(d, "://") {
		d = "https://" + d
	}
	u, err := url.Parse(d)
	if err != nil || u.Scheme != "https" || !myDomainRe.MatchString(u.Host) {
		return nil, errors.New("domain must be your My Domain URL, like https://acme.my.salesforce.com")
	}
	return Config{"domain": "https://" + u.Host, "readOnly": cfg.ReadOnly(), "maxRows": cfg.integer("maxRows", 200, 1, 2000)}, nil
}

func (salesforceConnector) OAuth(cfg Config) OAuthProvider {
	// The authorization happens at the org's own login page; refresh and
	// discovery use the same address. The app is looked up under the
	// common issuer.
	return OAuthProvider{Issuer: cfg.str("domain", SalesforceAppIssuer), AppIssuer: SalesforceAppIssuer, Scopes: []string{"api", "refresh_token", "offline_access"}}
}

func (salesforceConnector) Tools(cfg Config) []model.ToolSnapshot {
	t := []model.ToolSnapshot{
		tool("query", "SOQL query", "Run a SOQL query, like SELECT Id, Name, Amount FROM Opportunity WHERE IsClosed = false ORDER BY Amount DESC. Rows are capped by the options.", `{"type":"object","properties":{"soql":{"type":"string"}},"required":["soql"]}`, true, false),
		tool("search", "Search records", "Full-text search across accounts, contacts, leads, opportunities and cases (SOSL), or across the objects given.", `{"type":"object","properties":{"query":{"type":"string"},"objects":{"type":"array","items":{"type":"string"},"description":"object names, default the main five"}},"required":["query"]}`, true, false),
		tool("get_record", "Read a record", "One record by object and id, with its fields.", `{"type":"object","properties":{"object":{"type":"string"},"id":{"type":"string"},"fields":{"type":"array","items":{"type":"string"},"description":"fields to return, all when empty"}},"required":["object","id"]}`, true, false),
		tool("list_objects", "List objects", "The queryable objects of the org (standard and custom).", `{"type":"object","properties":{"query":{"type":"string","description":"filter on the name or label"}}}`, true, false),
		tool("describe_object", "Describe an object", "The fields of an object with their types and picklist values.", `{"type":"object","properties":{"object":{"type":"string"}},"required":["object"]}`, true, false),
	}
	if !cfg.ReadOnly() {
		t = append(t,
			tool("create_record", "Create a record", "Create a record of an object with the fields given.", `{"type":"object","properties":{"object":{"type":"string"},"fields":{"type":"object"}},"required":["object","fields"]}`, false, false),
			tool("update_record", "Update a record", "Update the fields of a record.", `{"type":"object","properties":{"object":{"type":"string"},"id":{"type":"string"},"fields":{"type":"object"}},"required":["object","id","fields"]}`, false, true),
		)
	}
	return t
}

type salesforceSession struct {
	h    *httpBase
	cfg  Config
	org  string
	user string
}

func (salesforceConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	h, err := openBearer(g, cfg.str("domain", ""), secret)
	if err != nil {
		return nil, err
	}
	s := &salesforceSession{h: h, cfg: cfg}
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := s.Ping(pctx); err != nil {
		return nil, err
	}
	return s, nil
}

// sfErr reads Salesforce's error list.
func sfErr(st int, data []byte) error {
	var list []struct {
		Message   string `json:"message"`
		ErrorCode string `json:"errorCode"`
	}
	if json.Unmarshal(data, &list) == nil && len(list) > 0 {
		msg := list[0].Message
		if len(msg) > 300 {
			msg = msg[:300]
		}
		switch st {
		case 401, 403:
			return fmt.Errorf("authentication failed (%d): %s", st, msg)
		}
		return fmt.Errorf("salesforce %s: %s", list[0].ErrorCode, msg)
	}
	return httpErr(st, data)
}

func (s *salesforceSession) get(ctx context.Context, path string, q url.Values, out any) error {
	st, data, err := s.h.do(ctx, http.MethodGet, salesforceAPI+path, q, nil, nil)
	if err != nil {
		return err
	}
	if st >= 300 {
		return sfErr(st, data)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func (s *salesforceSession) Ping(ctx context.Context) error {
	var out struct {
		Identity string `json:"identity"`
	}
	if err := s.get(ctx, "/", nil, &out); err != nil {
		return err
	}
	// The identity URL ends in /id/<org id>/<user id>.
	parts := strings.Split(strings.TrimRight(out.Identity, "/"), "/")
	if len(parts) >= 2 {
		s.org, s.user = parts[len(parts)-2], parts[len(parts)-1]
	}
	return nil
}

func (s *salesforceSession) Facts() map[string]any {
	if s.org == "" {
		return nil
	}
	return map[string]any{"orgId": s.org}
}
func (s *salesforceSession) Close() error { return nil }

var sfNameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

// records renders query results: the fields in the order of the first
// record, attributes dropped.
func records(list []map[string]any, limit int, total int, done bool) *Result {
	if len(list) == 0 {
		return &Result{Text: "No record."}
	}
	var cols []string
	for k := range list[0] {
		if k != "attributes" {
			cols = append(cols, k)
		}
	}
	sortStrings(cols)
	if len(list) > limit {
		list = list[:limit]
	}
	rows := make([][]any, 0, len(list))
	for _, r := range list {
		row := make([]any, len(cols))
		for i, c := range cols {
			v := r[c]
			if m, ok := v.(map[string]any); ok {
				delete(m, "attributes")
				if recs, ok := m["records"]; ok {
					v = fmt.Sprintf("%d nested records", len(recs.([]any)))
				} else {
					j, _ := json.Marshal(m)
					v = string(j)
				}
			}
			row[i] = v
		}
		rows = append(rows, row)
	}
	text := table(cols, rows, !done || total > len(rows))
	if total > 0 {
		text += fmt.Sprintf(" (%d in total)", total)
	}
	return &Result{Text: text}
}

func (s *salesforceSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	limit := s.cfg.integer("maxRows", 200, 1, 2000)
	switch name {
	case "query":
		soql := strings.TrimSpace(a.str("soql"))
		if soql == "" {
			return errResult("soql is required"), nil
		}
		if !strings.HasPrefix(strings.ToUpper(soql), "SELECT") {
			return errResult("a SOQL query starts with SELECT"), nil
		}
		var out struct {
			TotalSize int              `json:"totalSize"`
			Done      bool             `json:"done"`
			Records   []map[string]any `json:"records"`
		}
		if err := s.get(ctx, "/query", url.Values{"q": {soql}}, &out); err != nil {
			return errResult("%v", err), nil
		}
		return records(out.Records, limit, out.TotalSize, out.Done), nil
	case "search":
		words := strings.TrimSpace(a.str("query"))
		if words == "" {
			return errResult("query is required"), nil
		}
		objects := a.strings("objects")
		returning := "Account(Id, Name, Industry, Website), Contact(Id, Name, Email, Title, Account.Name), Lead(Id, Name, Company, Email, Status), Opportunity(Id, Name, StageName, Amount, CloseDate, Account.Name), Case(Id, CaseNumber, Subject, Status, Priority)"
		if len(objects) > 0 {
			parts := make([]string, 0, len(objects))
			for _, o := range objects {
				if sfNameRe.MatchString(o) {
					parts = append(parts, o+"(Id, Name)")
				}
			}
			if len(parts) > 0 {
				returning = strings.Join(parts, ", ")
			}
		}
		escaped := regexp.MustCompile(`([?&|!{}\[\]()^~*:\\"'+-])`).ReplaceAllString(words, `\$1`)
		sosl := fmt.Sprintf("FIND {%s} IN ALL FIELDS RETURNING %s LIMIT %d", escaped, returning, limit)
		var out struct {
			SearchRecords []map[string]any `json:"searchRecords"`
		}
		if err := s.get(ctx, "/search", url.Values{"q": {sosl}}, &out); err != nil {
			return errResult("%v", err), nil
		}
		if len(out.SearchRecords) == 0 {
			return &Result{Text: "No record matches " + words + "."}, nil
		}
		rows := make([][]any, 0, len(out.SearchRecords))
		for _, r := range out.SearchRecords {
			typ := ""
			if attrs, ok := r["attributes"].(map[string]any); ok {
				typ, _ = attrs["type"].(string)
			}
			delete(r, "attributes")
			id, _ := r["Id"].(string)
			delete(r, "Id")
			j, _ := json.Marshal(r)
			rows = append(rows, []any{typ, id, string(j)})
		}
		return &Result{Text: table([]string{"object", "id", "fields"}, rows, false)}, nil
	case "get_record":
		obj, id := strings.TrimSpace(a.str("object")), strings.TrimSpace(a.str("id"))
		if !sfNameRe.MatchString(obj) || id == "" {
			return errResult("object and id are required"), nil
		}
		q := url.Values{}
		if fields := a.strings("fields"); len(fields) > 0 {
			q.Set("fields", strings.Join(fields, ","))
		}
		var rec map[string]any
		if err := s.get(ctx, "/sobjects/"+obj+"/"+pathID(id), q, &rec); err != nil {
			return errResult("%v", err), nil
		}
		delete(rec, "attributes")
		var b strings.Builder
		keys := make([]string, 0, len(rec))
		for k := range rec {
			keys = append(keys, k)
		}
		sortStrings(keys)
		for _, k := range keys {
			if rec[k] == nil {
				continue
			}
			b.WriteString(k + ": " + fmt.Sprint(cell(rec[k])) + "\n")
		}
		return &Result{Text: clipOutput(strings.TrimSpace(b.String()))}, nil
	case "list_objects":
		var out struct {
			Sobjects []struct {
				Name      string `json:"name"`
				Label     string `json:"label"`
				Custom    bool   `json:"custom"`
				Queryable bool   `json:"queryable"`
			} `json:"sobjects"`
		}
		if err := s.get(ctx, "/sobjects", nil, &out); err != nil {
			return errResult("%v", err), nil
		}
		filter := strings.ToLower(strings.TrimSpace(a.str("query")))
		rows := make([][]any, 0, 64)
		for _, o := range out.Sobjects {
			if !o.Queryable || strings.HasSuffix(o.Name, "History") || strings.HasSuffix(o.Name, "Share") || strings.HasSuffix(o.Name, "Feed") || strings.HasSuffix(o.Name, "ChangeEvent") {
				continue
			}
			if filter != "" && !strings.Contains(strings.ToLower(o.Name+" "+o.Label), filter) {
				continue
			}
			rows = append(rows, []any{o.Name, o.Label, o.Custom})
		}
		truncated := false
		if len(rows) > 500 {
			rows, truncated = rows[:500], true
		}
		return &Result{Text: table([]string{"object", "label", "custom"}, rows, truncated)}, nil
	case "describe_object":
		obj := strings.TrimSpace(a.str("object"))
		if !sfNameRe.MatchString(obj) {
			return errResult("object is required"), nil
		}
		var out struct {
			Label  string `json:"label"`
			Fields []struct {
				Name           string   `json:"name"`
				Label          string   `json:"label"`
				Type           string   `json:"type"`
				Length         int      `json:"length"`
				Nillable       bool     `json:"nillable"`
				Updateable     bool     `json:"updateable"`
				ReferenceTo    []string `json:"referenceTo"`
				PicklistValues []struct {
					Value  string `json:"value"`
					Active bool   `json:"active"`
				} `json:"picklistValues"`
			} `json:"fields"`
		}
		if err := s.get(ctx, "/sobjects/"+obj+"/describe", nil, &out); err != nil {
			return errResult("%v", err), nil
		}
		rows := make([][]any, 0, len(out.Fields))
		for _, f := range out.Fields {
			detail := ""
			switch {
			case len(f.ReferenceTo) > 0:
				detail = "→ " + strings.Join(f.ReferenceTo, "|")
			case len(f.PicklistValues) > 0:
				vals := make([]string, 0, len(f.PicklistValues))
				for _, p := range f.PicklistValues {
					if p.Active {
						vals = append(vals, p.Value)
					}
				}
				if len(vals) > 12 {
					vals = append(vals[:12], "…")
				}
				detail = strings.Join(vals, ", ")
			}
			rows = append(rows, []any{f.Name, f.Label, f.Type, f.Updateable, detail})
		}
		return &Result{Text: obj + " (" + out.Label + ")\n\n" + table([]string{"field", "label", "type", "writable", "values / reference"}, rows, false)}, nil
	case "create_record", "update_record":
		if s.cfg.ReadOnly() {
			return nil, ErrReadOnly
		}
		obj := strings.TrimSpace(a.str("object"))
		if !sfNameRe.MatchString(obj) {
			return errResult("object is required"), nil
		}
		var fields map[string]any
		if v, ok := a["fields"]; !ok || json.Unmarshal(v, &fields) != nil || len(fields) == 0 {
			return errResult("fields must be an object of field values"), nil
		}
		body, _ := json.Marshal(fields)
		if name == "create_record" {
			st, data, err := s.h.do(ctx, http.MethodPost, salesforceAPI+"/sobjects/"+obj, nil, body, nil)
			if err != nil {
				return errResult("%v", err), nil
			}
			if st >= 300 {
				return errResult("%v", sfErr(st, data)), nil
			}
			var out struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(data, &out)
			return &Result{Text: obj + " created: " + out.ID}, nil
		}
		id := strings.TrimSpace(a.str("id"))
		if id == "" {
			return errResult("id is required"), nil
		}
		st, data, err := s.h.do(ctx, http.MethodPatch, salesforceAPI+"/sobjects/"+obj+"/"+pathID(id), nil, body, nil)
		if err != nil {
			return errResult("%v", err), nil
		}
		if st >= 300 {
			return errResult("%v", sfErr(st, data)), nil
		}
		return &Result{Text: obj + " " + id + " updated (" + strconv.Itoa(len(fields)) + " fields)."}, nil
	}
	return nil, ErrUnknownTool
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

var _ OAuthConnector = salesforceConnector{}
