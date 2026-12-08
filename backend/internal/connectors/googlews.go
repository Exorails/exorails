package connectors

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Exorails/exorails/backend/internal/extract"
	"github.com/Exorails/exorails/backend/internal/model"
)

// Google Workspace: Gmail, Drive and Calendar on the account the customer
// authorizes. One OAuth client (the deployment's, or the customer's own
// Google Cloud app) serves the three; each connector asks for the scopes
// its configuration needs.

// GoogleIssuer is Google's OpenID issuer.
const GoogleIssuer = "https://accounts.google.com"

func init() {
	register(gmailConnector{})
	register(gdriveConnector{})
	register(gcalConnector{})
}

func googleOAuth(scopes ...string) OAuthProvider {
	// offline: a refresh token; consent: Google only issues one on a
	// consent screen, so re-authorizing always yields a working grant.
	return OAuthProvider{Issuer: GoogleIssuer, Scopes: scopes, Params: map[string]string{"access_type": "offline", "prompt": "consent", "include_granted_scopes": "true"}}
}

func googleFields(readOnlyHint string, maxDefault int) []Field {
	fields := []Field{}
	if readOnlyHint != "" {
		fields = append(fields, Field{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: readOnlyHint})
	}
	return append(fields, Field{Key: "maxResults", Label: "Results per search", Type: "number", Default: maxDefault, Hint: "1 to 50."})
}

// ---- Gmail ----

type gmailConnector struct{}

func (gmailConnector) Spec() Spec {
	return Spec{
		Type: "gmail", Name: "Gmail", SecretKind: SecretKindOAuth,
		Description: "Search and read the mail of the Google account you authorize; draft and send when read-only is off. Authorized with Google, nothing to paste.",
		SecretLabel: "Google account", SecretHint: "Authorized with Google",
		Fields: googleFields("On: search and read. Off: agents can also save drafts and send mail. Changing this asks for a new authorization.", 20),
		Docs:   "/docs/connectors#gmail",
	}
}

func (gmailConnector) Validate(cfg Config) (Config, error) {
	return Config{"readOnly": cfg.ReadOnly(), "maxResults": cfg.integer("maxResults", 20, 1, 50)}, nil
}

func (gmailConnector) OAuth(cfg Config) OAuthProvider {
	scopes := []string{"https://www.googleapis.com/auth/gmail.readonly"}
	if !cfg.ReadOnly() {
		scopes = append(scopes, "https://www.googleapis.com/auth/gmail.compose")
	}
	return googleOAuth(scopes...)
}

func (gmailConnector) Tools(cfg Config) []model.ToolSnapshot {
	t := []model.ToolSnapshot{
		tool("search_messages", "Search mail", "Search the mailbox with Gmail's query syntax: from:, to:, subject:, newer_than:7d, has:attachment, label:, is:unread, plain words. Returns id, date, sender, subject and a snippet per message.", `{"type":"object","properties":{"query":{"type":"string"},"max":{"type":"integer","description":"messages returned (default from the options)"}},"required":["query"]}`, true, false),
		tool("read_message", "Read a message", "The headers and full text of one message by id (from search_messages).", `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`, true, false),
		tool("list_labels", "List labels", "The labels of the mailbox.", `{"type":"object","properties":{}}`, true, false),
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

type gmailSession struct {
	h       *httpBase
	cfg     Config
	account string
}

func (gmailConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	h, err := openBearer(g, "https://gmail.googleapis.com", secret)
	if err != nil {
		return nil, err
	}
	s := &gmailSession{h: h, cfg: cfg}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.Ping(pctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *gmailSession) Ping(ctx context.Context) error {
	var out struct {
		EmailAddress string `json:"emailAddress"`
	}
	if err := s.h.getJSON(ctx, "/gmail/v1/users/me/profile", nil, &out); err != nil {
		return err
	}
	s.account = out.EmailAddress
	return nil
}

func (s *gmailSession) Facts() map[string]any {
	if s.account == "" {
		return nil
	}
	return map[string]any{"account": s.account}
}
func (s *gmailSession) Close() error { return nil }

type gmailHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type gmailPart struct {
	MimeType string `json:"mimeType"`
	Filename string `json:"filename"`
	Headers  []gmailHeader
	Body     struct {
		Size int    `json:"size"`
		Data string `json:"data"`
	} `json:"body"`
	Parts []gmailPart `json:"parts"`
}

type gmailMessage struct {
	ID           string    `json:"id"`
	ThreadID     string    `json:"threadId"`
	Snippet      string    `json:"snippet"`
	InternalDate string    `json:"internalDate"`
	LabelIDs     []string  `json:"labelIds"`
	Payload      gmailPart `json:"payload"`
}

func (m *gmailMessage) header(name string) string {
	for _, h := range m.Payload.Headers {
		if strings.EqualFold(h.Name, name) {
			return h.Value
		}
	}
	return ""
}

func (m *gmailMessage) date() string {
	if ms, err := strconv.ParseInt(m.InternalDate, 10, 64); err == nil && ms > 0 {
		return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04")
	}
	return m.header("Date")
}

// text picks the plain body, or the HTML one stripped, and lists attachments.
func (m *gmailMessage) text() (string, []string) {
	var plain, htmlBody string
	var files []string
	var walk func(p gmailPart)
	walk = func(p gmailPart) {
		if p.Filename != "" {
			files = append(files, fmt.Sprintf("%s (%s, %d bytes)", p.Filename, p.MimeType, p.Body.Size))
		} else if p.Body.Data != "" {
			switch {
			case strings.HasPrefix(p.MimeType, "text/plain") && plain == "":
				plain = b64url(p.Body.Data)
			case strings.HasPrefix(p.MimeType, "text/html") && htmlBody == "":
				htmlBody = b64url(p.Body.Data)
			}
		}
		for _, c := range p.Parts {
			walk(c)
		}
	}
	walk(m.Payload)
	if plain == "" && htmlBody != "" {
		plain = htmlToText(htmlBody)
	}
	return plain, files
}

func (s *gmailSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	def := s.cfg.integer("maxResults", 20, 1, 50)
	switch name {
	case "search_messages":
		q := strings.TrimSpace(a.str("query"))
		if q == "" {
			return errResult("query is required"), nil
		}
		var list struct {
			Messages []struct {
				ID string `json:"id"`
			} `json:"messages"`
			Estimate int `json:"resultSizeEstimate"`
		}
		n := a.integer("max", def, 1, 50)
		if err := s.h.getJSON(ctx, "/gmail/v1/users/me/messages", url.Values{"q": {q}, "maxResults": {strconv.Itoa(n)}}, &list); err != nil {
			return errResult("%v", err), nil
		}
		rows := make([][]any, 0, len(list.Messages))
		for _, m := range list.Messages {
			var msg gmailMessage
			if err := s.h.getJSON(ctx, "/gmail/v1/users/me/messages/"+pathID(m.ID), url.Values{"format": {"metadata"}, "metadataHeaders": {"From", "Subject", "Date"}}, &msg); err != nil {
				return errResult("%v", err), nil
			}
			rows = append(rows, []any{msg.ID, msg.date(), msg.header("From"), msg.header("Subject"), msg.Snippet})
		}
		if len(rows) == 0 {
			return &Result{Text: "No message matches " + q + "."}, nil
		}
		return &Result{Text: table([]string{"id", "date", "from", "subject", "snippet"}, rows, list.Estimate > len(rows))}, nil
	case "read_message":
		id := strings.TrimSpace(a.str("id"))
		if id == "" {
			return errResult("id is required"), nil
		}
		var msg gmailMessage
		if err := s.h.getJSON(ctx, "/gmail/v1/users/me/messages/"+pathID(id), url.Values{"format": {"full"}}, &msg); err != nil {
			return errResult("%v", err), nil
		}
		body, files := msg.text()
		var b strings.Builder
		for _, h := range []string{"From", "To", "Cc", "Date", "Subject"} {
			if v := msg.header(h); v != "" {
				b.WriteString(h + ": " + v + "\n")
			}
		}
		b.WriteString("Labels: " + strings.Join(msg.LabelIDs, ", ") + "\n")
		if len(files) > 0 {
			b.WriteString("Attachments: " + strings.Join(files, "; ") + "\n")
		}
		b.WriteString("\n" + clipText(strings.TrimSpace(body)))
		return &Result{Text: clipOutput(b.String())}, nil
	case "list_labels":
		var out struct {
			Labels []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"labels"`
		}
		if err := s.h.getJSON(ctx, "/gmail/v1/users/me/labels", nil, &out); err != nil {
			return errResult("%v", err), nil
		}
		rows := make([][]any, 0, len(out.Labels))
		for _, l := range out.Labels {
			rows = append(rows, []any{l.ID, l.Name, l.Type})
		}
		return &Result{Text: table([]string{"id", "name", "type"}, rows, false)}, nil
	case "create_draft", "send_message":
		if s.cfg.ReadOnly() {
			return nil, ErrReadOnly
		}
		to, subject, body := strings.TrimSpace(a.str("to")), strings.TrimSpace(a.str("subject")), a.str("body")
		if to == "" || subject == "" || strings.TrimSpace(body) == "" {
			return errResult("to, subject and body are required"), nil
		}
		raw := base64.RawURLEncoding.EncodeToString([]byte(rfc822("", strings.Join(splitAddresses(to), ", "), strings.Join(splitAddresses(a.str("cc")), ", "), subject, body)))
		path, payload := "/gmail/v1/users/me/messages/send", map[string]any{"raw": raw}
		if name == "create_draft" {
			path, payload = "/gmail/v1/users/me/drafts", map[string]any{"message": map[string]any{"raw": raw}}
		}
		b, _ := json.Marshal(payload)
		st, data, err := s.h.do(ctx, "POST", path, nil, b, nil)
		if err != nil {
			return errResult("%v", err), nil
		}
		if st >= 300 {
			return errResult("%v", httpErr(st, data)), nil
		}
		var out struct {
			ID      string `json:"id"`
			Message struct {
				ID string `json:"id"`
			} `json:"message"`
		}
		_ = json.Unmarshal(data, &out)
		if name == "create_draft" {
			return &Result{Text: fmt.Sprintf("Draft saved (draft %s) for %s: %s", out.ID, to, subject)}, nil
		}
		return &Result{Text: fmt.Sprintf("Sent to %s: %s (message %s)", to, subject, out.ID)}, nil
	}
	return nil, ErrUnknownTool
}

// ---- Google Drive ----

// googleAPI is where the Drive (and Gmail, Calendar) APIs answer.
const googleAPI = "https://www.googleapis.com"

// gdriveConnector reads the whole Drive of the account authorized for it,
// live: search, recent files and the text of a file.
type gdriveConnector struct {
	// base is the API's address: Google's when empty (tests point it at a
	// fake).
	base string
}

func (c gdriveConnector) api() string {
	if c.base != "" {
		return c.base
	}
	return googleAPI
}

func (gdriveConnector) Spec() Spec {
	return Spec{
		Type: "gdrive", Name: "Google Drive", SecretKind: SecretKindOAuth,
		Description: "Search the Drive of the Google account you authorize and read its files: Docs, Sheets, Slides, Word, PowerPoint, Excel, PDF and text. Read-only. Authorized with Google, nothing to paste.",
		SecretLabel: "Google account", SecretHint: "Authorized with Google",
		Fields: googleFields("", 20),
		Docs:   "/docs/connectors#google-drive",
	}
}

func (gdriveConnector) Validate(cfg Config) (Config, error) {
	return Config{"readOnly": true, "maxResults": cfg.integer("maxResults", 20, 1, 50)}, nil
}

func (gdriveConnector) OAuth(Config) OAuthProvider {
	return googleOAuth("https://www.googleapis.com/auth/drive.readonly")
}

func (gdriveConnector) Tools(Config) []model.ToolSnapshot {
	return []model.ToolSnapshot{
		tool("search_files", "Search files", "Files whose name or content matches the words, most relevant first. `type` narrows to doc, sheet, slides, pdf or folder.", `{"type":"object","properties":{"query":{"type":"string"},"type":{"type":"string","enum":["doc","sheet","slides","pdf","folder"]},"max":{"type":"integer"}},"required":["query"]}`, true, false),
		tool("list_recent", "Recent files", "The files modified most recently.", `{"type":"object","properties":{"max":{"type":"integer"}}}`, true, false),
		tool("read_file", "Read a file", "The text of a file by id: Google Docs, Sheets (as CSV) and Slides, Word, PowerPoint, Excel, PDF and text files. Other formats give their details and link.", `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`, true, false),
	}
}

// gdriveSession is a bearer client on one account's whole Drive.
type gdriveSession struct {
	h   *httpBase
	cfg Config

	mu      sync.Mutex
	account string

	// localExtract lets a test parse Office and PDF files in its own
	// process. A real session parses them only in the extraction child.
	localExtract bool
}

var _ Session = (*gdriveSession)(nil)

func (c gdriveConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	h, err := openBearer(g, c.api(), secret)
	if err != nil {
		return nil, err
	}
	s := &gdriveSession{h: h, cfg: cfg}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.Ping(pctx); err != nil {
		return nil, err
	}
	return s, nil
}

// Ping checks the credential and learns the account (a probe records it).
func (s *gdriveSession) Ping(ctx context.Context) error {
	var out struct {
		User struct {
			EmailAddress string `json:"emailAddress"`
		} `json:"user"`
	}
	if err := s.h.getJSON(ctx, "/drive/v3/about", url.Values{"fields": {"user(emailAddress)"}}, &out); err != nil {
		return err
	}
	s.mu.Lock()
	s.account = out.User.EmailAddress
	s.mu.Unlock()
	return nil
}

func (s *gdriveSession) Facts() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.account == "" {
		return nil
	}
	return map[string]any{"account": s.account}
}

func (s *gdriveSession) Close() error { return nil }

type driveFile struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	MimeType     string `json:"mimeType"`
	ModifiedTime string `json:"modifiedTime"`
	Size         string `json:"size"`
	WebViewLink  string `json:"webViewLink"`
	Owners       []struct {
		EmailAddress string `json:"emailAddress"`
	} `json:"owners"`
}

const driveFields = "files(id,name,mimeType,modifiedTime,size,webViewLink,owners(emailAddress)),incompleteSearch"

// Drive's MIME types for Google files.
const (
	driveDocMime    = "application/vnd.google-apps.document"
	driveSheetMime  = "application/vnd.google-apps.spreadsheet"
	driveSlidesMime = "application/vnd.google-apps.presentation"
	driveAppsPrefix = "application/vnd.google-apps."
)

var driveTypes = map[string]string{
	"doc":    driveDocMime,
	"sheet":  driveSheetMime,
	"slides": driveSlidesMime,
	"pdf":    "application/pdf",
	"folder": "application/vnd.google-apps.folder",
}

// list runs a live files.list. orderBy is left out when the query has
// fullText terms: Drive refuses to sort those and ranks them by relevance.
func (s *gdriveSession) list(ctx context.Context, q, orderBy string, n int) (*Result, error) {
	var out struct {
		Files      []driveFile `json:"files"`
		Incomplete bool        `json:"incompleteSearch"`
	}
	v := url.Values{"q": {q}, "pageSize": {strconv.Itoa(n)}, "fields": {driveFields}, "supportsAllDrives": {"true"}, "includeItemsFromAllDrives": {"true"}}
	if orderBy != "" {
		v.Set("orderBy", orderBy)
	}
	if err := s.h.getJSON(ctx, "/drive/v3/files", v, &out); err != nil {
		return errResult("%v", err), nil
	}
	if len(out.Files) == 0 {
		return &Result{Text: "No file found."}, nil
	}
	rows := make([][]any, 0, len(out.Files))
	for _, f := range out.Files {
		owner := ""
		if len(f.Owners) > 0 {
			owner = f.Owners[0].EmailAddress
		}
		rows = append(rows, []any{f.ID, f.Name, shortMime(f.MimeType), f.ModifiedTime, owner, f.WebViewLink})
	}
	return &Result{Text: table([]string{"id", "name", "type", "modified", "owner", "link"}, rows, out.Incomplete)}, nil
}

// shortMime names Google's document types plainly.
func shortMime(m string) string {
	for k, v := range driveTypes {
		if v == m {
			return k
		}
	}
	return m
}

func (s *gdriveSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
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
		q := fmt.Sprintf("(name contains '%s' or fullText contains '%s') and trashed = false", driveQuote(words), driveQuote(words))
		if m, ok := driveTypes[strings.ToLower(a.str("type"))]; ok {
			q += " and mimeType = '" + m + "'"
		}
		return s.list(ctx, q, "", a.integer("max", def, 1, 50))
	case "list_recent":
		return s.list(ctx, "trashed = false", "modifiedTime desc", a.integer("max", def, 1, 50))
	case "read_file":
		id := strings.TrimSpace(a.str("id"))
		if id == "" {
			return errResult("id is required"), nil
		}
		var f driveFile
		if err := s.h.getJSON(ctx, "/drive/v3/files/"+pathID(id), url.Values{"fields": {"id,name,mimeType,modifiedTime,size,webViewLink"}, "supportsAllDrives": {"true"}}, &f); err != nil {
			return errResult("%v", err), nil
		}
		head := fmt.Sprintf("%s (%s, modified %s)\n%s\n\n", f.Name, shortMime(f.MimeType), f.ModifiedTime, f.WebViewLink)
		text, note, err := s.liveRead(ctx, &f)
		if err != nil {
			return errResult("%v", err), nil
		}
		if note != "" {
			return &Result{Text: head + note}, nil
		}
		return &Result{Text: clipOutput(head + clipText(strings.TrimSpace(text)))}, nil
	}
	return nil, ErrUnknownTool
}

// Bounds of a live read: Google files are exported and text files read up
// to 2 MiB, Office files and PDFs downloaded up to 10 MiB (what the
// gateway's extraction takes), then cut to what a tool result holds.
const (
	liveTextMax   = 2 << 20
	liveBinaryMax = 10 << 20
)

// cannotRead is what a live read says of a file it cannot show as text.
const cannotRead = "This format cannot be read as text here; open the link."

// liveRead is the text of a file for a live read_file, or the note to give
// instead when it cannot be read here. Google Docs come as markdown (their
// structure kept, images left out), Sheets as CSV (the first sheet),
// Slides as text; Word, PowerPoint, Excel, PDF and HTML files go through
// extraction; other text files are read whole, as they are, up to 2 MiB.
func (s *gdriveSession) liveRead(ctx context.Context, f *driveFile) (text, note string, err error) {
	get := func(ctx context.Context, target string, q url.Values, max int64) ([]byte, bool, error) {
		st, data, hdr, trunc, err := s.h.fetch(ctx, http.MethodGet, target, q, nil, max, map[string]string{"Accept": "*/*"})
		if err != nil {
			return nil, false, err
		}
		if st >= 300 {
			return nil, false, driveErr(classify(st, data, hdr))
		}
		return data, trunc, nil
	}
	var formats []driveExport
	switch f.MimeType {
	case driveDocMime:
		formats = docExports
	case driveSheetMime:
		formats = []driveExport{{"text/csv", "csv"}}
	case driveSlidesMime:
		formats = []driveExport{{"text/plain", "text"}}
	}
	if formats != nil {
		b, err := exportChain(ctx, formats, liveTextMax, func(ctx context.Context, mime string, max int64) ([]byte, bool, error) {
			return get(ctx, "/drive/v3/files/"+pathID(f.ID)+"/export", url.Values{"mimeType": {mime}}, max)
		})
		if err != nil {
			return "", "", err
		}
		text, err := blobText(ctx, b)
		switch {
		case errors.Is(err, extract.ErrNoText):
			return "", "", nil
		case err != nil:
			return "", cannotRead, nil
		}
		return text, "", nil
	}
	kind := extract.KindOf(f.MimeType, f.Name)
	if kind == "" || strings.HasPrefix(f.MimeType, driveAppsPrefix) {
		return "", cannotRead, nil
	}
	max := int64(liveTextMax)
	if extract.Binary(kind) {
		if extract.Default() == nil && !s.localExtract {
			// Office and PDF files are parsed only in the extraction child,
			// which holds no secret; a process without one (a gateway not
			// set up for it) does not read them, as before.
			return "", cannotRead, nil
		}
		max = liveBinaryMax
	}
	tooLarge := fmt.Sprintf("The file is larger than %d MB; open the link.", max>>20)
	if size, _ := strconv.ParseInt(f.Size, 10, 64); size > max {
		return "", tooLarge, nil
	}
	data, trunc, err := get(ctx, "/drive/v3/files/"+pathID(f.ID), url.Values{"alt": {"media"}, "supportsAllDrives": {"true"}}, max)
	if err != nil {
		return "", "", err
	}
	b, err := blobOf(kind, data, trunc)
	if err != nil {
		return "", tooLarge, nil
	}
	if kind == "markdown" {
		// A markdown file is read as it is, its links kept; only a Google
		// Doc's export needs its inlined images taken out.
		b.Kind = "text"
	}
	text, err = blobText(ctx, b)
	switch {
	case errors.Is(err, extract.ErrNoText):
		return "", "No text could be read from this file: it may be a scanned document; open the link.", nil
	case errors.Is(err, extract.ErrEncrypted):
		return "", "The file is protected by a password; open the link.", nil
	case errors.Is(err, extract.ErrTooLarge):
		return "", "The file is too large to be read here; open the link.", nil
	case errors.Is(err, extract.ErrTimeout):
		return "", "Reading the file took too long; open the link.", nil
	case errors.Is(err, extract.ErrKilled):
		return "", "Reading the file was interrupted on our side; try again in a moment, or open the link.", nil
	case errors.Is(err, extract.ErrUnsupported), errors.Is(err, extract.ErrCorrupt):
		return "", cannotRead, nil
	case err != nil:
		return "", "", err
	}
	return text, "", nil
}

// blobText is the text of exported or downloaded content: markdown, HTML
// and the Office and PDF formats through extraction (images, markup and
// layout left out), plain text and CSV as they are.
func blobText(ctx context.Context, b *blob) (string, error) {
	switch b.Kind {
	case "text", "csv", "tsv":
		return extract.DecodeText(b.Data)
	}
	doc, err := extract.Extract(ctx, b.Kind, b.Data)
	if err != nil {
		return "", err
	}
	return doc.Text(), nil
}

// blob is a file's content, exported or downloaded.
type blob struct {
	Kind      string // extract kind: markdown | xlsx | pptx | docx | pdf | text | html | csv | tsv
	Data      []byte
	Truncated bool // the file was larger than the limit of the read
}

// driveExport is one format a Google file can be exported to, and the
// extract kind of the result.
type driveExport struct{ mime, kind string }

// A Doc is exported as markdown first (its structure kept), as plain text
// when Drive says the markdown is too large.
var docExports = []driveExport{{"text/markdown", "markdown"}, {"text/plain", "text"}}

// driveErr gives Drive's own refusals the kind they mean. The shared
// classifier reads an unknown 403 as a refused credential: a file whose
// owner turned off downloads, or one flagged as abusive, is a refusal for
// that file; a file's download quota passes.
func driveErr(err error) error {
	var pe *ProviderError
	if err == nil || !errors.As(err, &pe) {
		return err
	}
	kind := pe.Kind
	switch normReason(pe.Reason) {
	case "cannotdownloadfile", "cannotexportfile", "cannotdownloadabusivefile":
		kind = ErrKindDenied
	case "downloadquotaexceeded":
		kind = ErrKindTransient
	}
	if kind == pe.Kind {
		return err
	}
	cp := *pe
	cp.Kind = kind
	return &cp
}

func driveTooLarge() error {
	return &ProviderError{Kind: ErrKindTooLarge, Msg: "the file is larger than the limit"}
}

// exportChain tries the formats in order: a format Drive refuses as too
// large or cannot produce, or that is larger than max, gives way to the
// next. The last one that is text keeps its first lines.
func exportChain(ctx context.Context, formats []driveExport, max int64, get func(ctx context.Context, mime string, max int64) ([]byte, bool, error)) (*blob, error) {
	err := driveTooLarge()
	for i, f := range formats {
		last := i == len(formats)-1
		var data []byte
		var trunc bool
		data, trunc, err = get(ctx, f.mime, max)
		switch {
		case err == nil && (!trunc || last):
			return blobOf(f.kind, data, trunc)
		case err == nil:
			err = driveTooLarge()
		case last || !(IsKind(err, ErrKindTooLarge) || IsKind(err, ErrKindInvalid)):
			return nil, err
		}
	}
	return nil, err
}

// blobOf is content read up to a limit: a binary format cut short cannot
// be read at all; text keeps its whole lines.
func blobOf(kind string, data []byte, truncated bool) (*blob, error) {
	if !truncated {
		return &blob{Kind: kind, Data: data}, nil
	}
	if extract.Binary(kind) {
		return nil, driveTooLarge()
	}
	return &blob{Kind: kind, Data: cutAtLine(data), Truncated: true}, nil
}

// cutAtLine keeps the whole lines of a text cut at a byte limit, so that a
// partial file never ends inside a row or a character.
func cutAtLine(data []byte) []byte {
	if i := bytes.LastIndexByte(data, '\n'); i > 0 {
		return data[:i+1]
	}
	for len(data) > 0 && !utf8.Valid(data) {
		data = data[:len(data)-1]
	}
	return data
}

// driveFileID is the id of a Drive file given by its link, which a model
// sometimes passes instead of the id; anything else is returned as it is.
func driveFileID(s string) string {
	if !strings.HasPrefix(s, "https://") {
		return s
	}
	u, err := url.Parse(s)
	if err != nil {
		return s
	}
	switch strings.ToLower(u.Hostname()) {
	case "docs.google.com", "drive.google.com":
	default:
		return s
	}
	parts := strings.Split(u.Path, "/")
	for i, p := range parts {
		if p == "d" && i+1 < len(parts) && parts[i+1] != "" {
			return parts[i+1]
		}
	}
	if id := u.Query().Get("id"); id != "" {
		return id
	}
	return s
}

// textLike says whether a file's bytes can be shown as text.
func textLike(mimeType, name string) bool {
	if strings.HasPrefix(mimeType, "text/") || mimeType == "application/json" || mimeType == "application/xml" {
		return true
	}
	switch strings.ToLower(name[strings.LastIndex(name, ".")+1:]) {
	case "txt", "md", "csv", "json", "xml", "yaml", "yml", "log", "html", "htm", "tsv":
		return true
	}
	return false
}

// ---- Google Calendar ----

type gcalConnector struct{}

func (gcalConnector) Spec() Spec {
	return Spec{
		Type: "gcal", Name: "Google Calendar", SecretKind: SecretKindOAuth,
		Description: "Read the calendars of the Google account you authorize; create events when read-only is off. Authorized with Google, nothing to paste.",
		SecretLabel: "Google account", SecretHint: "Authorized with Google",
		Fields: googleFields("On: list and read events. Off: agents can also create events. Changing this asks for a new authorization.", 25),
		Docs:   "/docs/connectors#google-calendar",
	}
}

func (gcalConnector) Validate(cfg Config) (Config, error) {
	return Config{"readOnly": cfg.ReadOnly(), "maxResults": cfg.integer("maxResults", 25, 1, 100)}, nil
}

func (gcalConnector) OAuth(cfg Config) OAuthProvider {
	scopes := []string{"https://www.googleapis.com/auth/calendar.readonly"}
	if !cfg.ReadOnly() {
		scopes = append(scopes, "https://www.googleapis.com/auth/calendar.events")
	}
	return googleOAuth(scopes...)
}

func (gcalConnector) Tools(cfg Config) []model.ToolSnapshot {
	t := []model.ToolSnapshot{
		tool("list_events", "List events", "Events between two moments (default: the coming week), optionally matching words. Times are RFC 3339 with the calendar's zone.", `{"type":"object","properties":{"from":{"type":"string"},"to":{"type":"string"},"query":{"type":"string"},"calendar":{"type":"string","description":"calendar id, default primary"},"max":{"type":"integer"}}}`, true, false),
		tool("get_event", "Read an event", "One event by id, with attendees and description.", `{"type":"object","properties":{"id":{"type":"string"},"calendar":{"type":"string"}},"required":["id"]}`, true, false),
		tool("list_calendars", "List calendars", "The calendars the account can see.", `{"type":"object","properties":{}}`, true, false),
	}
	if !cfg.ReadOnly() {
		t = append(t, tool("create_event", "Create an event", "Create an event; attendees are invited by email. Use RFC 3339 times, or YYYY-MM-DD for an all-day event.", `{"type":"object","properties":{"summary":{"type":"string"},"start":{"type":"string"},"end":{"type":"string"},"description":{"type":"string"},"location":{"type":"string"},"attendees":{"type":"array","items":{"type":"string"}},"calendar":{"type":"string"}},"required":["summary","start","end"]}`, false, false))
	}
	return t
}

type gcalSession struct {
	h        *httpBase
	cfg      Config
	account  string
	timeZone string
}

func (gcalConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	h, err := openBearer(g, "https://www.googleapis.com", secret)
	if err != nil {
		return nil, err
	}
	s := &gcalSession{h: h, cfg: cfg}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.Ping(pctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *gcalSession) Ping(ctx context.Context) error {
	var out struct {
		ID       string `json:"id"`
		TimeZone string `json:"timeZone"`
	}
	if err := s.h.getJSON(ctx, "/calendar/v3/calendars/primary", nil, &out); err != nil {
		return err
	}
	s.account, s.timeZone = out.ID, out.TimeZone
	return nil
}

func (s *gcalSession) Facts() map[string]any {
	if s.account == "" {
		return nil
	}
	return map[string]any{"account": s.account, "timeZone": s.timeZone}
}
func (s *gcalSession) Close() error { return nil }

type gcalWhen struct {
	DateTime string `json:"dateTime,omitempty"`
	Date     string `json:"date,omitempty"`
	TimeZone string `json:"timeZone,omitempty"`
}

func (w gcalWhen) String() string {
	if w.Date != "" {
		return w.Date
	}
	return w.DateTime
}

type gcalEvent struct {
	ID          string   `json:"id"`
	Summary     string   `json:"summary"`
	Description string   `json:"description"`
	Location    string   `json:"location"`
	Status      string   `json:"status"`
	Start       gcalWhen `json:"start"`
	End         gcalWhen `json:"end"`
	HTMLLink    string   `json:"htmlLink"`
	Organizer   struct {
		Email string `json:"email"`
	} `json:"organizer"`
	Attendees []struct {
		Email          string `json:"email"`
		ResponseStatus string `json:"responseStatus"`
	} `json:"attendees"`
}

func (e *gcalEvent) attendees() string {
	parts := make([]string, 0, len(e.Attendees))
	for _, a := range e.Attendees {
		parts = append(parts, a.Email+" ("+a.ResponseStatus+")")
	}
	return strings.Join(parts, ", ")
}

func calendarOf(a args) string {
	if c := strings.TrimSpace(a.str("calendar")); c != "" {
		return c
	}
	return "primary"
}

func (s *gcalSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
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
		q := url.Values{"timeMin": {start.UTC().Format(time.RFC3339)}, "timeMax": {end.UTC().Format(time.RFC3339)}, "singleEvents": {"true"}, "orderBy": {"startTime"}, "maxResults": {strconv.Itoa(a.integer("max", def, 1, 100))}}
		if words := strings.TrimSpace(a.str("query")); words != "" {
			q.Set("q", words)
		}
		var out struct {
			Items         []gcalEvent `json:"items"`
			NextPageToken string      `json:"nextPageToken"`
		}
		if err := s.h.getJSON(ctx, "/calendar/v3/calendars/"+pathID(calendarOf(a))+"/events", q, &out); err != nil {
			return errResult("%v", err), nil
		}
		if len(out.Items) == 0 {
			return &Result{Text: fmt.Sprintf("No event between %s and %s.", start.Format("2006-01-02 15:04"), end.Format("2006-01-02 15:04"))}, nil
		}
		rows := make([][]any, 0, len(out.Items))
		for _, e := range out.Items {
			rows = append(rows, []any{e.ID, e.Start.String(), e.End.String(), e.Summary, e.Location, e.Organizer.Email, len(e.Attendees)})
		}
		return &Result{Text: table([]string{"id", "start", "end", "summary", "location", "organizer", "attendees"}, rows, out.NextPageToken != "")}, nil
	case "get_event":
		id := strings.TrimSpace(a.str("id"))
		if id == "" {
			return errResult("id is required"), nil
		}
		var e gcalEvent
		if err := s.h.getJSON(ctx, "/calendar/v3/calendars/"+pathID(calendarOf(a))+"/events/"+pathID(id), nil, &e); err != nil {
			return errResult("%v", err), nil
		}
		text := fmt.Sprintf("%s\nWhen: %s → %s\nStatus: %s\nLocation: %s\nOrganizer: %s\nAttendees: %s\nLink: %s\n\n%s", e.Summary, e.Start.String(), e.End.String(), e.Status, e.Location, e.Organizer.Email, e.attendees(), e.HTMLLink, clipText(htmlToText(e.Description)))
		return &Result{Text: clipOutput(text)}, nil
	case "list_calendars":
		var out struct {
			Items []struct {
				ID         string `json:"id"`
				Summary    string `json:"summary"`
				Primary    bool   `json:"primary"`
				AccessRole string `json:"accessRole"`
				TimeZone   string `json:"timeZone"`
			} `json:"items"`
		}
		if err := s.h.getJSON(ctx, "/calendar/v3/users/me/calendarList", nil, &out); err != nil {
			return errResult("%v", err), nil
		}
		rows := make([][]any, 0, len(out.Items))
		for _, c := range out.Items {
			rows = append(rows, []any{c.ID, c.Summary, c.Primary, c.AccessRole, c.TimeZone})
		}
		return &Result{Text: table([]string{"id", "name", "primary", "access", "timezone"}, rows, false)}, nil
	case "create_event":
		if s.cfg.ReadOnly() {
			return nil, ErrReadOnly
		}
		summary := strings.TrimSpace(a.str("summary"))
		if summary == "" {
			return errResult("summary is required"), nil
		}
		start, allDay, err := when(a.str("start"))
		if err != nil {
			return errResult("start: %v", err), nil
		}
		end, endAllDay, err := when(a.str("end"))
		if err != nil {
			return errResult("end: %v", err), nil
		}
		ev := map[string]any{"summary": summary}
		if allDay || endAllDay {
			if end.Equal(start) {
				end = start.Add(24 * time.Hour)
			}
			ev["start"], ev["end"] = gcalWhen{Date: start.Format("2006-01-02")}, gcalWhen{Date: end.Format("2006-01-02")}
		} else {
			if !end.After(start) {
				return errResult("the end must be after the start"), nil
			}
			ev["start"], ev["end"] = gcalWhen{DateTime: start.Format(time.RFC3339)}, gcalWhen{DateTime: end.Format(time.RFC3339)}
		}
		if d := strings.TrimSpace(a.str("description")); d != "" {
			ev["description"] = d
		}
		if l := strings.TrimSpace(a.str("location")); l != "" {
			ev["location"] = l
		}
		q := url.Values{}
		if emails := a.strings("attendees"); len(emails) > 0 {
			list := make([]map[string]string, 0, len(emails))
			for _, e := range emails {
				if e = strings.TrimSpace(e); e != "" {
					list = append(list, map[string]string{"email": e})
				}
			}
			ev["attendees"] = list
			q.Set("sendUpdates", "all")
		}
		body, _ := json.Marshal(ev)
		st, data, err := s.h.do(ctx, "POST", "/calendar/v3/calendars/"+pathID(calendarOf(a))+"/events", q, body, nil)
		if err != nil {
			return errResult("%v", err), nil
		}
		if st >= 300 {
			return errResult("%v", httpErr(st, data)), nil
		}
		var created gcalEvent
		_ = json.Unmarshal(data, &created)
		return &Result{Text: fmt.Sprintf("Event created: %s (%s → %s), id %s\n%s", created.Summary, created.Start.String(), created.End.String(), created.ID, created.HTMLLink)}, nil
	}
	return nil, ErrUnknownTool
}

var _ OAuthConnector = gmailConnector{}
var _ OAuthConnector = gdriveConnector{}
var _ OAuthConnector = gcalConnector{}
