package connectors

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
)

// Microsoft 365 through Microsoft Graph: Outlook mail, OneDrive and the
// Outlook calendar of the account the customer authorizes. One Entra app
// (the deployment's, or the customer's own) serves the three.

// MicrosoftIssuer is the multi-tenant issuer of the Microsoft identity
// platform. Its metadata advertises a per-tenant template; this is the
// address discovery and refresh use.
const MicrosoftIssuer = "https://login.microsoftonline.com/common/v2.0"

const graphBase = "https://graph.microsoft.com"

func init() {
	register(outlookConnector{})
	register(onedriveConnector{})
	register(mscalConnector{})
}

func microsoftOAuth(scopes ...string) OAuthProvider {
	all := append([]string{"offline_access", "https://graph.microsoft.com/User.Read"}, scopes...)
	return OAuthProvider{Issuer: MicrosoftIssuer, Scopes: all, Params: map[string]string{"prompt": "select_account"}}
}

func microsoftFields(readOnlyHint string, maxDefault int) []Field {
	fields := []Field{}
	if readOnlyHint != "" {
		fields = append(fields, Field{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: readOnlyHint})
	}
	return append(fields, Field{Key: "maxResults", Label: "Results per search", Type: "number", Default: maxDefault, Hint: "1 to 50."})
}

// graphSession is the Graph client shared by the three connectors.
type graphSession struct {
	h       *httpBase
	cfg     Config
	account string
}

func openGraph(ctx context.Context, g Dialer, cfg Config, secret []byte) (*graphSession, error) {
	h, err := openBearer(g, graphBase, secret)
	if err != nil {
		return nil, err
	}
	s := &graphSession{h: h, cfg: cfg}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.Ping(pctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *graphSession) Ping(ctx context.Context) error {
	var out struct {
		Mail string `json:"mail"`
		UPN  string `json:"userPrincipalName"`
	}
	if err := s.h.getJSON(ctx, "/v1.0/me", url.Values{"$select": {"mail,userPrincipalName"}}, &out); err != nil {
		return err
	}
	s.account = out.Mail
	if s.account == "" {
		s.account = out.UPN
	}
	return nil
}

func (s *graphSession) Facts() map[string]any {
	if s.account == "" {
		return nil
	}
	return map[string]any{"account": s.account}
}
func (s *graphSession) Close() error { return nil }

// post sends a JSON body and decodes the answer when there is one.
func (s *graphSession) post(ctx context.Context, path string, payload any, out any) error {
	b, _ := json.Marshal(payload)
	st, data, err := s.h.do(ctx, "POST", path, nil, b, nil)
	if err != nil {
		return err
	}
	if st >= 300 {
		return httpErr(st, data)
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

type graphAddress struct {
	EmailAddress struct {
		Name    string `json:"name"`
		Address string `json:"address"`
	} `json:"emailAddress"`
}

func (a graphAddress) String() string {
	if a.EmailAddress.Name != "" && a.EmailAddress.Name != a.EmailAddress.Address {
		return a.EmailAddress.Name + " <" + a.EmailAddress.Address + ">"
	}
	return a.EmailAddress.Address
}

func joinAddresses(list []graphAddress) string {
	parts := make([]string, 0, len(list))
	for _, a := range list {
		parts = append(parts, a.String())
	}
	return strings.Join(parts, ", ")
}

func recipients(s string) []map[string]any {
	var out []map[string]any
	for _, a := range splitAddresses(s) {
		out = append(out, map[string]any{"emailAddress": map[string]string{"address": a}})
	}
	return out
}

// ---- Outlook mail ----

type outlookConnector struct{}

func (outlookConnector) Spec() Spec {
	return Spec{
		Type: "outlook", Name: "Outlook", SecretKind: SecretKindOAuth,
		Description: "Search and read the mail of the Microsoft 365 account you authorize; draft and send when read-only is off. Authorized with Microsoft, nothing to paste.",
		SecretLabel: "Microsoft account", SecretHint: "Authorized with Microsoft",
		Fields: microsoftFields("On: search and read. Off: agents can also save drafts and send mail. Changing this asks for a new authorization.", 20),
		Docs:   "/docs/connectors#outlook",
	}
}

func (outlookConnector) Validate(cfg Config) (Config, error) {
	return Config{"readOnly": cfg.ReadOnly(), "maxResults": cfg.integer("maxResults", 20, 1, 50)}, nil
}

func (outlookConnector) OAuth(cfg Config) OAuthProvider {
	scopes := []string{"https://graph.microsoft.com/Mail.Read"}
	if !cfg.ReadOnly() {
		scopes = append(scopes, "https://graph.microsoft.com/Mail.ReadWrite", "https://graph.microsoft.com/Mail.Send")
	}
	return microsoftOAuth(scopes...)
}

func (outlookConnector) Tools(cfg Config) []model.ToolSnapshot {
	t := []model.ToolSnapshot{
		tool("search_messages", "Search mail", "Messages matching words (sender, subject, body); the most recent ones when the query is empty. Returns id, date, sender, subject and a preview.", `{"type":"object","properties":{"query":{"type":"string"},"max":{"type":"integer"}}}`, true, false),
		tool("read_message", "Read a message", "The headers and full text of one message by id.", `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`, true, false),
		tool("list_folders", "List folders", "The mail folders with their unread counts.", `{"type":"object","properties":{}}`, true, false),
	}
	if !cfg.ReadOnly() {
		mail := `{"type":"object","properties":{"to":{"type":"string","description":"addresses, comma-separated"},"cc":{"type":"string"},"subject":{"type":"string"},"body":{"type":"string","description":"plain text"}},"required":["to","subject","body"]}`
		t = append(t,
			tool("create_draft", "Save a draft", "Save a draft in the mailbox; nothing is sent.", mail, false, false),
			tool("send_message", "Send a message", "Send an email from the authorized account.", mail, false, false),
		)
	}
	return t
}

type outlookSession struct{ *graphSession }

func (outlookConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	s, err := openGraph(ctx, g, cfg, secret)
	if err != nil {
		return nil, err
	}
	return &outlookSession{s}, nil
}

type graphMessage struct {
	ID               string         `json:"id"`
	Subject          string         `json:"subject"`
	From             graphAddress   `json:"from"`
	To               []graphAddress `json:"toRecipients"`
	Cc               []graphAddress `json:"ccRecipients"`
	ReceivedDateTime string         `json:"receivedDateTime"`
	BodyPreview      string         `json:"bodyPreview"`
	HasAttachments   bool           `json:"hasAttachments"`
	WebLink          string         `json:"webLink"`
	Body             struct {
		ContentType string `json:"contentType"`
		Content     string `json:"content"`
	} `json:"body"`
}

func (s *outlookSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	def := s.cfg.integer("maxResults", 20, 1, 50)
	switch name {
	case "search_messages":
		q := url.Values{"$top": {strconv.Itoa(a.integer("max", def, 1, 50))}, "$select": {"id,subject,from,receivedDateTime,bodyPreview,hasAttachments"}}
		if words := strings.TrimSpace(a.str("query")); words != "" {
			q.Set("$search", `"`+odataSearch(words)+`"`)
		} else {
			q.Set("$orderby", "receivedDateTime desc")
		}
		var out struct {
			Value []graphMessage `json:"value"`
			Next  string         `json:"@odata.nextLink"`
		}
		if err := s.h.getJSON(ctx, "/v1.0/me/messages", q, &out); err != nil {
			return errResult("%v", err), nil
		}
		if len(out.Value) == 0 {
			return &Result{Text: "No message found."}, nil
		}
		rows := make([][]any, 0, len(out.Value))
		for _, m := range out.Value {
			rows = append(rows, []any{m.ID, m.ReceivedDateTime, m.From.String(), m.Subject, m.BodyPreview})
		}
		return &Result{Text: table([]string{"id", "date", "from", "subject", "preview"}, rows, out.Next != "")}, nil
	case "read_message":
		id := strings.TrimSpace(a.str("id"))
		if id == "" {
			return errResult("id is required"), nil
		}
		st, data, err := s.h.do(ctx, "GET", "/v1.0/me/messages/"+pathID(id), url.Values{"$select": {"id,subject,from,toRecipients,ccRecipients,receivedDateTime,body,hasAttachments,webLink"}}, nil, map[string]string{"Prefer": `outlook.body-content-type="text"`})
		if err != nil {
			return errResult("%v", err), nil
		}
		if st >= 300 {
			return errResult("%v", httpErr(st, data)), nil
		}
		var m graphMessage
		if err := json.Unmarshal(data, &m); err != nil {
			return errResult("unexpected answer from Microsoft Graph"), nil
		}
		body := m.Body.Content
		if strings.EqualFold(m.Body.ContentType, "html") {
			body = htmlToText(body)
		}
		text := fmt.Sprintf("From: %s\nTo: %s\nCc: %s\nDate: %s\nSubject: %s\nAttachments: %t\nLink: %s\n\n%s", m.From.String(), joinAddresses(m.To), joinAddresses(m.Cc), m.ReceivedDateTime, m.Subject, m.HasAttachments, m.WebLink, clipText(strings.TrimSpace(body)))
		return &Result{Text: clipOutput(text)}, nil
	case "list_folders":
		var out struct {
			Value []struct {
				ID     string `json:"id"`
				Name   string `json:"displayName"`
				Unread int    `json:"unreadItemCount"`
				Total  int    `json:"totalItemCount"`
			} `json:"value"`
		}
		if err := s.h.getJSON(ctx, "/v1.0/me/mailFolders", url.Values{"$top": {"100"}, "$select": {"id,displayName,unreadItemCount,totalItemCount"}}, &out); err != nil {
			return errResult("%v", err), nil
		}
		rows := make([][]any, 0, len(out.Value))
		for _, f := range out.Value {
			rows = append(rows, []any{f.ID, f.Name, f.Unread, f.Total})
		}
		return &Result{Text: table([]string{"id", "name", "unread", "total"}, rows, false)}, nil
	case "create_draft", "send_message":
		if s.cfg.ReadOnly() {
			return nil, ErrReadOnly
		}
		to, subject, body := strings.TrimSpace(a.str("to")), strings.TrimSpace(a.str("subject")), a.str("body")
		if to == "" || subject == "" || strings.TrimSpace(body) == "" {
			return errResult("to, subject and body are required"), nil
		}
		msg := map[string]any{"subject": subject, "body": map[string]string{"contentType": "Text", "content": body}, "toRecipients": recipients(to)}
		if cc := recipients(a.str("cc")); len(cc) > 0 {
			msg["ccRecipients"] = cc
		}
		if name == "create_draft" {
			var created struct {
				ID      string `json:"id"`
				WebLink string `json:"webLink"`
			}
			if err := s.post(ctx, "/v1.0/me/messages", msg, &created); err != nil {
				return errResult("%v", err), nil
			}
			return &Result{Text: fmt.Sprintf("Draft saved for %s: %s (id %s)\n%s", to, subject, created.ID, created.WebLink)}, nil
		}
		if err := s.post(ctx, "/v1.0/me/sendMail", map[string]any{"message": msg, "saveToSentItems": true}, nil); err != nil {
			return errResult("%v", err), nil
		}
		return &Result{Text: fmt.Sprintf("Sent to %s: %s", to, subject)}, nil
	}
	return nil, ErrUnknownTool
}

// ---- OneDrive ----

// onedriveConnector reads a OneDrive live: each person's own by default,
// or one shared account's.
type onedriveConnector struct{}

func (onedriveConnector) Spec() Spec {
	return Spec{
		Type: "onedrive", Name: "OneDrive", SecretKind: SecretKindOAuth,
		Description: "Search the OneDrive of the Microsoft 365 account you authorize and read its files: Word, PowerPoint, Excel, PDF and text. Read-only. Authorized with Microsoft, nothing to paste.",
		SecretLabel: "Microsoft account", SecretHint: "Authorized with Microsoft",
		Fields: microsoftFields("", 20),
		Docs:   "/docs/connectors#onedrive",
	}
}

func (onedriveConnector) Validate(cfg Config) (Config, error) {
	return Config{"readOnly": true, "maxResults": cfg.integer("maxResults", 20, 1, 50)}, nil
}

func (onedriveConnector) OAuth(Config) OAuthProvider {
	return microsoftOAuth("https://graph.microsoft.com/Files.Read.All")
}

func (onedriveConnector) Tools(Config) []model.ToolSnapshot {
	return []model.ToolSnapshot{
		tool("search_files", "Search files", "Files and folders whose name or content matches the words.", `{"type":"object","properties":{"query":{"type":"string"},"max":{"type":"integer"}},"required":["query"]}`, true, false),
		tool("list_recent", "Recent files", "The files used most recently.", `{"type":"object","properties":{"max":{"type":"integer"}}}`, true, false),
		tool("read_file", "Read a file", "The text of a file by id: Word, PowerPoint, Excel, PDF and text files (txt, md, csv, json…). Other formats give their details and link.", `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`, true, false),
	}
}

type onedriveSession struct{ *graphSession }

func (onedriveConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	s, err := openGraph(ctx, g, cfg, secret)
	if err != nil {
		return nil, err
	}
	return &onedriveSession{s}, nil
}

type driveItem struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Size         int64  `json:"size"`
	LastModified string `json:"lastModifiedDateTime"`
	WebURL       string `json:"webUrl"`
	File         *struct {
		MimeType string `json:"mimeType"`
	} `json:"file"`
	Folder *struct {
		ChildCount int `json:"childCount"`
	} `json:"folder"`
	Parent struct {
		Path string `json:"path"`
	} `json:"parentReference"`
}

func (d driveItem) kind() string {
	if d.Folder != nil {
		return "folder"
	}
	if d.File != nil {
		return d.File.MimeType
	}
	return ""
}

const driveItemSelect = "id,name,size,lastModifiedDateTime,webUrl,file,folder,parentReference"

func (s *onedriveSession) list(ctx context.Context, path string, q url.Values) (*Result, error) {
	var out struct {
		Value []driveItem `json:"value"`
		Next  string      `json:"@odata.nextLink"`
	}
	if err := s.h.getJSON(ctx, path, q, &out); err != nil {
		return errResult("%v", err), nil
	}
	if len(out.Value) == 0 {
		return &Result{Text: "No file found."}, nil
	}
	rows := make([][]any, 0, len(out.Value))
	for _, d := range out.Value {
		rows = append(rows, []any{d.ID, d.Name, d.kind(), d.Size, d.LastModified, d.Parent.Path, d.WebURL})
	}
	return &Result{Text: table([]string{"id", "name", "type", "bytes", "modified", "folder", "link"}, rows, out.Next != "")}, nil
}

func (s *onedriveSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	def := s.cfg.integer("maxResults", 20, 1, 50)
	switch name {
	case "search_files":
		words := strings.TrimSpace(a.str("query"))
		if words == "" {
			return errResult("query is required"), nil
		}
		return s.list(ctx, "/v1.0/me/drive/root/search(q='"+url.PathEscape(odataSearch(words))+"')", url.Values{"$top": {strconv.Itoa(a.integer("max", def, 1, 50))}, "$select": {driveItemSelect}})
	case "list_recent":
		return s.list(ctx, "/v1.0/me/drive/recent", url.Values{"$top": {strconv.Itoa(a.integer("max", def, 1, 50))}, "$select": {driveItemSelect}})
	case "read_file":
		id := strings.TrimSpace(a.str("id"))
		if id == "" {
			return errResult("id is required"), nil
		}
		return s.readDriveItem(ctx, "/v1.0/me/drive/items/"+pathID(id), "A folder with %d items; search inside it by name.")
	}
	return nil, ErrUnknownTool
}

// ---- Outlook calendar ----

type mscalConnector struct{}

func (mscalConnector) Spec() Spec {
	return Spec{
		Type: "mscalendar", Name: "Outlook Calendar", SecretKind: SecretKindOAuth,
		Description: "Read the calendars of the Microsoft 365 account you authorize; create events when read-only is off. Authorized with Microsoft, nothing to paste.",
		SecretLabel: "Microsoft account", SecretHint: "Authorized with Microsoft",
		Fields: microsoftFields("On: list and read events. Off: agents can also create events. Changing this asks for a new authorization.", 25),
		Docs:   "/docs/connectors#outlook-calendar",
	}
}

func (mscalConnector) Validate(cfg Config) (Config, error) {
	return Config{"readOnly": cfg.ReadOnly(), "maxResults": cfg.integer("maxResults", 25, 1, 100)}, nil
}

func (mscalConnector) OAuth(cfg Config) OAuthProvider {
	scopes := []string{"https://graph.microsoft.com/Calendars.Read"}
	if !cfg.ReadOnly() {
		scopes = append(scopes, "https://graph.microsoft.com/Calendars.ReadWrite")
	}
	return microsoftOAuth(scopes...)
}

func (mscalConnector) Tools(cfg Config) []model.ToolSnapshot {
	t := []model.ToolSnapshot{
		tool("list_events", "List events", "Events between two moments (default: the coming week). Times are UTC.", `{"type":"object","properties":{"from":{"type":"string"},"to":{"type":"string"},"max":{"type":"integer"}}}`, true, false),
		tool("get_event", "Read an event", "One event by id, with attendees and description.", `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`, true, false),
		tool("list_calendars", "List calendars", "The calendars of the account.", `{"type":"object","properties":{}}`, true, false),
	}
	if !cfg.ReadOnly() {
		t = append(t, tool("create_event", "Create an event", "Create an event in the default calendar; attendees are invited by email. Use RFC 3339 times, or YYYY-MM-DD for an all-day event.", `{"type":"object","properties":{"subject":{"type":"string"},"start":{"type":"string"},"end":{"type":"string"},"description":{"type":"string"},"location":{"type":"string"},"attendees":{"type":"array","items":{"type":"string"}}},"required":["subject","start","end"]}`, false, false))
	}
	return t
}

type mscalSession struct{ *graphSession }

func (mscalConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	s, err := openGraph(ctx, g, cfg, secret)
	if err != nil {
		return nil, err
	}
	return &mscalSession{s}, nil
}

type graphWhen struct {
	DateTime string `json:"dateTime"`
	TimeZone string `json:"timeZone"`
}

func (w graphWhen) String() string {
	if w.DateTime == "" {
		return ""
	}
	s := w.DateTime
	if i := strings.Index(s, "."); i > 0 {
		s = s[:i] // Graph adds seven fraction digits
	}
	if w.TimeZone != "" && w.TimeZone != "UTC" {
		return s + " " + w.TimeZone
	}
	return s + "Z"
}

type graphEvent struct {
	ID          string    `json:"id"`
	Subject     string    `json:"subject"`
	Start       graphWhen `json:"start"`
	End         graphWhen `json:"end"`
	IsAllDay    bool      `json:"isAllDay"`
	IsCancelled bool      `json:"isCancelled"`
	WebLink     string    `json:"webLink"`
	BodyPreview string    `json:"bodyPreview"`
	Location    struct {
		DisplayName string `json:"displayName"`
	} `json:"location"`
	Organizer graphAddress `json:"organizer"`
	Attendees []struct {
		graphAddress
		Status struct {
			Response string `json:"response"`
		} `json:"status"`
	} `json:"attendees"`
	Body struct {
		ContentType string `json:"contentType"`
		Content     string `json:"content"`
	} `json:"body"`
}

const eventSelect = "id,subject,start,end,isAllDay,isCancelled,webLink,bodyPreview,location,organizer,attendees"

func (s *mscalSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	def := s.cfg.integer("maxResults", 25, 1, 100)
	switch name {
	case "list_events":
		start, end, err := defaultRange(a.str("from"), a.str("to"))
		if err != nil {
			return errResult("%v", err), nil
		}
		q := url.Values{"startDateTime": {start.UTC().Format(time.RFC3339)}, "endDateTime": {end.UTC().Format(time.RFC3339)}, "$orderby": {"start/dateTime"}, "$top": {strconv.Itoa(a.integer("max", def, 1, 100))}, "$select": {eventSelect}}
		var out struct {
			Value []graphEvent `json:"value"`
			Next  string       `json:"@odata.nextLink"`
		}
		if err := s.h.getJSON(ctx, "/v1.0/me/calendarView", q, &out); err != nil {
			return errResult("%v", err), nil
		}
		if len(out.Value) == 0 {
			return &Result{Text: fmt.Sprintf("No event between %s and %s.", start.UTC().Format("2006-01-02 15:04"), end.UTC().Format("2006-01-02 15:04"))}, nil
		}
		rows := make([][]any, 0, len(out.Value))
		for _, e := range out.Value {
			rows = append(rows, []any{e.ID, e.Start.String(), e.End.String(), e.Subject, e.Location.DisplayName, e.Organizer.EmailAddress.Address, len(e.Attendees)})
		}
		return &Result{Text: table([]string{"id", "start", "end", "subject", "location", "organizer", "attendees"}, rows, out.Next != "")}, nil
	case "get_event":
		id := strings.TrimSpace(a.str("id"))
		if id == "" {
			return errResult("id is required"), nil
		}
		st, data, err := s.h.do(ctx, "GET", "/v1.0/me/events/"+pathID(id), url.Values{"$select": {eventSelect + ",body"}}, nil, map[string]string{"Prefer": `outlook.body-content-type="text"`})
		if err != nil {
			return errResult("%v", err), nil
		}
		if st >= 300 {
			return errResult("%v", httpErr(st, data)), nil
		}
		var e graphEvent
		if err := json.Unmarshal(data, &e); err != nil {
			return errResult("unexpected answer from Microsoft Graph"), nil
		}
		att := make([]string, 0, len(e.Attendees))
		for _, x := range e.Attendees {
			att = append(att, x.EmailAddress.Address+" ("+x.Status.Response+")")
		}
		body := e.Body.Content
		if strings.EqualFold(e.Body.ContentType, "html") {
			body = htmlToText(body)
		}
		text := fmt.Sprintf("%s\nWhen: %s → %s (all day: %t)\nCancelled: %t\nLocation: %s\nOrganizer: %s\nAttendees: %s\nLink: %s\n\n%s", e.Subject, e.Start.String(), e.End.String(), e.IsAllDay, e.IsCancelled, e.Location.DisplayName, e.Organizer.String(), strings.Join(att, ", "), e.WebLink, clipText(strings.TrimSpace(body)))
		return &Result{Text: clipOutput(text)}, nil
	case "list_calendars":
		var out struct {
			Value []struct {
				ID        string `json:"id"`
				Name      string `json:"name"`
				IsDefault bool   `json:"isDefaultCalendar"`
				CanEdit   bool   `json:"canEdit"`
			} `json:"value"`
		}
		if err := s.h.getJSON(ctx, "/v1.0/me/calendars", url.Values{"$select": {"id,name,isDefaultCalendar,canEdit"}}, &out); err != nil {
			return errResult("%v", err), nil
		}
		rows := make([][]any, 0, len(out.Value))
		for _, c := range out.Value {
			rows = append(rows, []any{c.ID, c.Name, c.IsDefault, c.CanEdit})
		}
		return &Result{Text: table([]string{"id", "name", "default", "editable"}, rows, false)}, nil
	case "create_event":
		if s.cfg.ReadOnly() {
			return nil, ErrReadOnly
		}
		subject := strings.TrimSpace(a.str("subject"))
		if subject == "" {
			return errResult("subject is required"), nil
		}
		start, allDay, err := when(a.str("start"))
		if err != nil {
			return errResult("start: %v", err), nil
		}
		end, endAllDay, err := when(a.str("end"))
		if err != nil {
			return errResult("end: %v", err), nil
		}
		ev := map[string]any{"subject": subject}
		const layout = "2006-01-02T15:04:05"
		if allDay || endAllDay {
			if end.Equal(start) {
				end = start.Add(24 * time.Hour)
			}
			ev["isAllDay"] = true
			ev["start"], ev["end"] = graphWhen{start.Format("2006-01-02T00:00:00"), "UTC"}, graphWhen{end.Format("2006-01-02T00:00:00"), "UTC"}
		} else {
			if !end.After(start) {
				return errResult("the end must be after the start"), nil
			}
			ev["start"], ev["end"] = graphWhen{start.UTC().Format(layout), "UTC"}, graphWhen{end.UTC().Format(layout), "UTC"}
		}
		if d := strings.TrimSpace(a.str("description")); d != "" {
			ev["body"] = map[string]string{"contentType": "Text", "content": d}
		}
		if l := strings.TrimSpace(a.str("location")); l != "" {
			ev["location"] = map[string]string{"displayName": l}
		}
		if emails := a.strings("attendees"); len(emails) > 0 {
			list := make([]map[string]any, 0, len(emails))
			for _, e := range emails {
				if e = strings.TrimSpace(e); e != "" {
					list = append(list, map[string]any{"emailAddress": map[string]string{"address": e}, "type": "required"})
				}
			}
			ev["attendees"] = list
		}
		var created graphEvent
		if err := s.post(ctx, "/v1.0/me/events", ev, &created); err != nil {
			return errResult("%v", err), nil
		}
		return &Result{Text: fmt.Sprintf("Event created: %s (%s → %s), id %s\n%s", created.Subject, created.Start.String(), created.End.String(), created.ID, created.WebLink)}, nil
	}
	return nil, ErrUnknownTool
}

var _ OAuthConnector = outlookConnector{}
var _ OAuthConnector = onedriveConnector{}
var _ OAuthConnector = mscalConnector{}
