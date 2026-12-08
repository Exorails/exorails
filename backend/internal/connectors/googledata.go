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

// Google Sheets and BigQuery on the same Google authorization as the
// Workspace connectors.

func init() {
	register(gsheetsConnector{})
	register(bigqueryConnector{})
}

// ---- Google Sheets ----

type gsheetsConnector struct{}

func (gsheetsConnector) Spec() Spec {
	return Spec{
		Type: "gsheets", Name: "Google Sheets", SecretKind: SecretKindOAuth,
		Description: "Find and read the spreadsheets of the Google account you authorize; write cells, rows and tabs and create spreadsheets when read-only is off. Authorized with Google, nothing to paste.",
		SecretLabel: "Google account", SecretHint: "Authorized with Google",
		Fields: []Field{
			{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: "On: find and read. Off: agents can also write cells, add, insert and delete rows, clear ranges, add tabs and create spreadsheets. Changing this asks for a new authorization."},
			{Key: "maxRows", Label: "Row limit", Type: "number", Default: 200, Hint: "Rows returned per read (max 2000)."},
		},
		Docs: "/docs/connectors#google-sheets",
	}
}

func (gsheetsConnector) Validate(cfg Config) (Config, error) {
	return Config{"readOnly": cfg.ReadOnly(), "maxRows": cfg.integer("maxRows", 200, 1, 2000)}, nil
}

func (gsheetsConnector) OAuth(cfg Config) OAuthProvider {
	scopes := []string{"https://www.googleapis.com/auth/drive.metadata.readonly", "https://www.googleapis.com/auth/spreadsheets.readonly"}
	if !cfg.ReadOnly() {
		scopes = append(scopes, "https://www.googleapis.com/auth/spreadsheets")
	}
	return googleOAuth(scopes...)
}

// Tools are the reads, and the writes (gsheets_write.go) when read-only is
// off. A spreadsheet's id is its Google Drive file id: a Sheet found
// through the Drive connector is opened here as it is.
func (gsheetsConnector) Tools(cfg Config) []model.ToolSnapshot {
	t := []model.ToolSnapshot{
		tool("search_spreadsheets", "Find spreadsheets", "Spreadsheets whose name matches the words, most recent first. A spreadsheet's id is also its Google Drive file id.", `{"type":"object","properties":{"query":{"type":"string"},"max":{"type":"integer"}}}`, true, false),
		tool("list_sheets", "List the tabs", "The tabs of a spreadsheet with their size.", `{"type":"object","properties":{`+sheetsIDProp+`},"required":["spreadsheet"]}`, true, false),
		tool("read_range", "Read cells", "The values of a range in A1 notation (like Sheet1!A1:F50); a bare tab name reads the whole tab (quote a tab named like a cell: 'Q1'), capped by the row limit.", `{"type":"object","properties":{`+sheetsIDProp+`,"range":{"type":"string"}},"required":["spreadsheet","range"]}`, true, false),
	}
	if !cfg.ReadOnly() {
		t = append(t, sheetsWriteTools()...)
	}
	return t
}

type gsheetsSession struct {
	sheets  *httpBase
	drive   *httpBase
	cfg     Config
	account string
}

func (gsheetsConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	sh, err := openBearer(g, "https://sheets.googleapis.com", secret)
	if err != nil {
		return nil, err
	}
	dr, err := openBearer(g, "https://www.googleapis.com", secret)
	if err != nil {
		return nil, err
	}
	s := &gsheetsSession{sheets: sh, drive: dr, cfg: cfg}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.Ping(pctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *gsheetsSession) Ping(ctx context.Context) error {
	var out struct {
		User struct {
			EmailAddress string `json:"emailAddress"`
		} `json:"user"`
	}
	if err := s.drive.getJSON(ctx, "/drive/v3/about", url.Values{"fields": {"user(emailAddress)"}}, &out); err != nil {
		return err
	}
	s.account = out.User.EmailAddress
	return nil
}

func (s *gsheetsSession) Facts() map[string]any {
	if s.account == "" {
		return nil
	}
	return map[string]any{"account": s.account}
}
func (s *gsheetsSession) Close() error { return nil }

// rowsArg reads a rows-of-cells argument.
func rowsArg(a args, key string) ([][]any, error) {
	list := a.anyList(key)
	if len(list) == 0 {
		return nil, errors.New(key + " must be a list of rows, each a list of cells")
	}
	out := make([][]any, 0, len(list))
	for _, r := range list {
		row, ok := r.([]any)
		if !ok {
			return nil, errors.New(key + " must be a list of rows, each a list of cells")
		}
		out = append(out, row)
	}
	return out, nil
}

func (s *gsheetsSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	if isSheetsWrite(name) {
		if s.cfg.ReadOnly() {
			return nil, ErrReadOnly
		}
		return s.write(ctx, name, a), nil
	}
	limit := s.cfg.integer("maxRows", 200, 1, 2000)
	switch name {
	case "search_spreadsheets":
		q := "mimeType = 'application/vnd.google-apps.spreadsheet' and trashed = false"
		if words := strings.TrimSpace(a.str("query")); words != "" {
			q += fmt.Sprintf(" and name contains '%s'", driveQuote(words))
		}
		var out struct {
			Files []driveFile `json:"files"`
		}
		v := url.Values{"q": {q}, "pageSize": {strconv.Itoa(a.integer("max", 20, 1, 50))}, "fields": {"files(id,name,modifiedTime,webViewLink,owners(emailAddress))"}, "orderBy": {"modifiedTime desc"}, "supportsAllDrives": {"true"}, "includeItemsFromAllDrives": {"true"}}
		if err := s.drive.getJSON(ctx, "/drive/v3/files", v, &out); err != nil {
			return errResult("%v", err), nil
		}
		if len(out.Files) == 0 {
			return &Result{Text: "No spreadsheet found."}, nil
		}
		rows := make([][]any, 0, len(out.Files))
		for _, f := range out.Files {
			owner := ""
			if len(f.Owners) > 0 {
				owner = f.Owners[0].EmailAddress
			}
			rows = append(rows, []any{f.ID, f.Name, f.ModifiedTime, owner, f.WebViewLink})
		}
		return &Result{Text: table([]string{"id", "name", "modified", "owner", "link"}, rows, false)}, nil
	case "list_sheets":
		id, err := spreadsheetID(a)
		if err != nil {
			return errResult("%v", err), nil
		}
		m, err := s.meta(ctx, id)
		if err != nil {
			return errResult("%v", err), nil
		}
		rows := make([][]any, 0, len(m.Tabs))
		for _, t := range m.Tabs {
			rows = append(rows, []any{t.Index, t.Title, t.Rows, t.Cols})
		}
		return &Result{Text: m.Title + "\n\n" + table([]string{"index", "tab", "rows", "columns"}, rows, false)}, nil
	case "read_range":
		id, err := spreadsheetID(a)
		if err != nil {
			return errResult("%v", err), nil
		}
		rng := strings.TrimSpace(a.str("range"))
		if rng == "" {
			return errResult("range is required, in A1 notation (like Sheet1!A1:F50) or a tab name"), nil
		}
		var out struct {
			Range  string  `json:"range"`
			Values [][]any `json:"values"`
		}
		if err := s.sheets.getJSON(ctx, "/v4/spreadsheets/"+pathID(id)+"/values/"+url.PathEscape(rng), url.Values{"majorDimension": {"ROWS"}, "valueRenderOption": {"FORMATTED_VALUE"}}, &out); err != nil {
			return errResult("%v", err), nil
		}
		if len(out.Values) == 0 {
			return &Result{Text: out.Range + " is empty."}, nil
		}
		return &Result{Text: out.Range + "\n\n" + grid(out.Values, limit)}, nil
	}
	return nil, ErrUnknownTool
}

// grid renders rows of cells as a table, the first row as header when it
// looks like one (all text), bounded by limit.
func grid(values [][]any, limit int) string {
	if len(values) == 0 {
		return "(empty)"
	}
	width := 0
	for _, r := range values {
		if len(r) > width {
			width = len(r)
		}
	}
	cols := make([]string, width)
	header := true
	for i := range cols {
		cols[i] = colName(i)
	}
	for _, v := range values[0] {
		if _, ok := v.(string); !ok {
			header = false
		}
	}
	rows := values
	if header && len(values) > 1 {
		for i, v := range values[0] {
			if s, _ := v.(string); strings.TrimSpace(s) != "" {
				cols[i] = strings.TrimSpace(s)
			}
		}
		rows = values[1:]
	}
	truncated := false
	if len(rows) > limit {
		rows, truncated = rows[:limit], true
	}
	out := make([][]any, 0, len(rows))
	for _, r := range rows {
		row := make([]any, width)
		copy(row, r)
		out = append(out, row)
	}
	return table(cols, out, truncated)
}

// colName is the A1 column letter of an index.
func colName(i int) string {
	s := ""
	for i >= 0 {
		s = string(rune('A'+i%26)) + s
		i = i/26 - 1
	}
	return s
}

// ---- BigQuery ----

type bigqueryConnector struct{}

func (bigqueryConnector) Spec() Spec {
	return Spec{
		Type: "bigquery", Name: "BigQuery", SecretKind: SecretKindOAuth,
		Description: "Query the BigQuery datasets the Google account you authorize can read. Read queries only; nothing to paste.",
		SecretLabel: "Google account", SecretHint: "Authorized with Google",
		Fields: []Field{
			{Key: "project", Label: "Project id", Type: "text", Placeholder: "my-company-analytics", Required: true, Hint: "The Google Cloud project queries run in (and are billed to)."},
			{Key: "location", Label: "Location", Type: "text", Placeholder: "EU", Hint: "Dataset location when it is not the default (EU, US, europe-west1…)."},
			{Key: "maxRows", Label: "Row limit", Type: "number", Default: 200, Hint: "Rows returned per query (max 5000)."},
		},
		Docs: "/docs/connectors#bigquery",
	}
}

var projectRe = regexp.MustCompile(`^[a-z][a-z0-9.:-]{4,60}$`)

func (bigqueryConnector) Validate(cfg Config) (Config, error) {
	p := strings.ToLower(cfg.str("project", ""))
	if !projectRe.MatchString(p) {
		return nil, errors.New("project must be a Google Cloud project id")
	}
	return Config{"project": p, "location": cfg.str("location", ""), "readOnly": true, "maxRows": cfg.integer("maxRows", 200, 1, 5000)}, nil
}

func (bigqueryConnector) OAuth(Config) OAuthProvider {
	return googleOAuth("https://www.googleapis.com/auth/bigquery.readonly")
}

func (bigqueryConnector) Tools(Config) []model.ToolSnapshot {
	return []model.ToolSnapshot{
		tool("query", "Run a query", "Run a read query in GoogleSQL (SELECT or WITH). Name tables as dataset.table or project.dataset.table; rows are capped by the options.", `{"type":"object","properties":{"sql":{"type":"string"}},"required":["sql"]}`, true, false),
		tool("list_datasets", "List datasets", "The datasets of the project.", `{"type":"object","properties":{}}`, true, false),
		tool("list_tables", "List tables", "The tables and views of a dataset.", `{"type":"object","properties":{"dataset":{"type":"string"}},"required":["dataset"]}`, true, false),
		tool("describe_table", "Describe a table", "Columns, types, row count and size of a table.", `{"type":"object","properties":{"dataset":{"type":"string"},"table":{"type":"string"}},"required":["dataset","table"]}`, true, false),
	}
}

type bigquerySession struct {
	h   *httpBase
	cfg Config
}

func (bigqueryConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	h, err := openBearer(g, "https://bigquery.googleapis.com", secret)
	if err != nil {
		return nil, err
	}
	h.client.Timeout = 90 * time.Second
	s := &bigquerySession{h: h, cfg: cfg}
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := s.Ping(pctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *bigquerySession) project() string {
	return "/bigquery/v2/projects/" + pathID(s.cfg.str("project", ""))
}

func (s *bigquerySession) Ping(ctx context.Context) error {
	return s.h.getJSON(ctx, s.project()+"/datasets", url.Values{"maxResults": {"1"}}, nil)
}
func (s *bigquerySession) Facts() map[string]any { return nil }
func (s *bigquerySession) Close() error          { return nil }

type bqCell struct {
	V any `json:"v"`
}

type bqQueryResponse struct {
	JobComplete  bool `json:"jobComplete"`
	JobReference struct {
		JobID    string `json:"jobId"`
		Location string `json:"location"`
	} `json:"jobReference"`
	Schema struct {
		Fields []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"fields"`
	} `json:"schema"`
	Rows []struct {
		F []bqCell `json:"f"`
	} `json:"rows"`
	TotalRows string `json:"totalRows"`
	Errors    []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

// bqValue renders a cell: scalars as is, structs and arrays compactly.
func bqValue(v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case map[string]any:
		if f, ok := x["f"].([]any); ok {
			parts := make([]string, 0, len(f))
			for _, c := range f {
				if m, ok := c.(map[string]any); ok {
					parts = append(parts, fmt.Sprint(bqValue(m["v"])))
				}
			}
			return "{" + strings.Join(parts, ", ") + "}"
		}
		if inner, ok := x["v"]; ok {
			return bqValue(inner)
		}
		j, _ := json.Marshal(x)
		return string(j)
	case []any:
		parts := make([]string, 0, len(x))
		for _, c := range x {
			parts = append(parts, fmt.Sprint(bqValue(c)))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return v
}

func (s *bigquerySession) query(ctx context.Context, sql string, limit int) (*Result, error) {
	body := map[string]any{"query": sql, "useLegacySql": false, "maxResults": limit, "timeoutMs": 30000}
	if loc := s.cfg.str("location", ""); loc != "" {
		body["location"] = loc
	}
	b, _ := json.Marshal(body)
	st, data, err := s.h.do(ctx, http.MethodPost, s.project()+"/queries", nil, b, nil)
	if err != nil {
		return errResult("%v", err), nil
	}
	if st >= 300 {
		return errResult("%v", httpErr(st, data)), nil
	}
	var out bqQueryResponse
	_ = json.Unmarshal(data, &out)
	for !out.JobComplete && out.JobReference.JobID != "" {
		select {
		case <-ctx.Done():
			return errResult("%v", ctx.Err()), nil
		case <-time.After(1500 * time.Millisecond):
		}
		q := url.Values{"maxResults": {strconv.Itoa(limit)}, "timeoutMs": {"30000"}}
		if out.JobReference.Location != "" {
			q.Set("location", out.JobReference.Location)
		}
		st, data, err = s.h.do(ctx, http.MethodGet, s.project()+"/queries/"+pathID(out.JobReference.JobID), q, nil, nil)
		if err != nil {
			return errResult("%v", err), nil
		}
		if st >= 300 {
			return errResult("%v", httpErr(st, data)), nil
		}
		out = bqQueryResponse{}
		_ = json.Unmarshal(data, &out)
	}
	if len(out.Errors) > 0 {
		return errResult("bigquery: %s", out.Errors[0].Message), nil
	}
	cols := make([]string, 0, len(out.Schema.Fields))
	for _, f := range out.Schema.Fields {
		cols = append(cols, f.Name)
	}
	rows := make([][]any, 0, len(out.Rows))
	for _, r := range out.Rows {
		row := make([]any, len(r.F))
		for i, c := range r.F {
			row[i] = bqValue(c.V)
		}
		rows = append(rows, row)
	}
	total, _ := strconv.Atoi(out.TotalRows)
	return sqlResult(cols, rows, total > len(rows)), nil
}

func (s *bigquerySession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	limit := s.cfg.integer("maxRows", 200, 1, 5000)
	switch name {
	case "query":
		sql := strings.TrimSpace(a.str("sql"))
		if sql == "" {
			return errResult("sql is required"), nil
		}
		if err := readOnlyQuery(sql); err != nil {
			return errResult("%v", err), nil
		}
		return s.query(ctx, sql, limit)
	case "list_datasets":
		var out struct {
			Datasets []struct {
				DatasetReference struct {
					DatasetID string `json:"datasetId"`
				} `json:"datasetReference"`
				Location string `json:"location"`
			} `json:"datasets"`
		}
		if err := s.h.getJSON(ctx, s.project()+"/datasets", url.Values{"maxResults": {"500"}}, &out); err != nil {
			return errResult("%v", err), nil
		}
		rows := make([][]any, 0, len(out.Datasets))
		for _, d := range out.Datasets {
			rows = append(rows, []any{d.DatasetReference.DatasetID, d.Location})
		}
		return &Result{Text: table([]string{"dataset", "location"}, rows, false)}, nil
	case "list_tables":
		ds := strings.TrimSpace(a.str("dataset"))
		if ds == "" {
			return errResult("dataset is required"), nil
		}
		var out struct {
			Tables []struct {
				TableReference struct {
					TableID string `json:"tableId"`
				} `json:"tableReference"`
				Type string `json:"type"`
			} `json:"tables"`
		}
		if err := s.h.getJSON(ctx, s.project()+"/datasets/"+pathID(ds)+"/tables", url.Values{"maxResults": {"1000"}}, &out); err != nil {
			return errResult("%v", err), nil
		}
		rows := make([][]any, 0, len(out.Tables))
		for _, t := range out.Tables {
			rows = append(rows, []any{t.TableReference.TableID, t.Type})
		}
		return &Result{Text: table([]string{"table", "type"}, rows, false)}, nil
	case "describe_table":
		ds, t := strings.TrimSpace(a.str("dataset")), strings.TrimSpace(a.str("table"))
		if ds == "" || t == "" {
			return errResult("dataset and table are required"), nil
		}
		var out struct {
			Schema struct {
				Fields []struct {
					Name        string `json:"name"`
					Type        string `json:"type"`
					Mode        string `json:"mode"`
					Description string `json:"description"`
				} `json:"fields"`
			} `json:"schema"`
			NumRows  string `json:"numRows"`
			NumBytes string `json:"numBytes"`
			Type     string `json:"type"`
		}
		if err := s.h.getJSON(ctx, s.project()+"/datasets/"+pathID(ds)+"/tables/"+pathID(t), nil, &out); err != nil {
			return errResult("%v", err), nil
		}
		rows := make([][]any, 0, len(out.Schema.Fields))
		for _, f := range out.Schema.Fields {
			rows = append(rows, []any{f.Name, f.Type, f.Mode, f.Description})
		}
		return &Result{Text: fmt.Sprintf("%s.%s (%s, %s rows, %s bytes)\n\n", ds, t, out.Type, out.NumRows, out.NumBytes) + table([]string{"column", "type", "mode", "description"}, rows, false)}, nil
	}
	return nil, ErrUnknownTool
}

var _ OAuthConnector = gsheetsConnector{}
var _ OAuthConnector = bigqueryConnector{}
