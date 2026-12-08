package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Exorails/exorails/backend/internal/extract"
	"github.com/Exorails/exorails/backend/internal/model"
)

// Microsoft Teams, SharePoint and Excel through Microsoft Graph, on the
// same Microsoft authorization as the Outlook connectors.

func init() {
	register(teamsConnector{})
	register(sharepointConnector{})
	register(excelConnector{})
}

// graphSearch runs the Microsoft Search API for one entity type.
func (s *graphSession) graphSearch(ctx context.Context, entity, query string, size int) ([]json.RawMessage, bool, error) {
	body := map[string]any{"requests": []map[string]any{{"entityTypes": []string{entity}, "query": map[string]string{"queryString": query}, "from": 0, "size": size}}}
	var out struct {
		Value []struct {
			HitsContainers []struct {
				Hits []struct {
					Resource json.RawMessage `json:"resource"`
				} `json:"hits"`
				MoreResultsAvailable bool `json:"moreResultsAvailable"`
			} `json:"hitsContainers"`
		} `json:"value"`
	}
	if err := s.post(ctx, "/v1.0/search/query", body, &out); err != nil {
		return nil, false, err
	}
	var hits []json.RawMessage
	more := false
	for _, v := range out.Value {
		for _, c := range v.HitsContainers {
			more = more || c.MoreResultsAvailable
			for _, h := range c.Hits {
				hits = append(hits, h.Resource)
			}
		}
	}
	return hits, more, nil
}

// ---- Microsoft Teams ----

type teamsConnector struct{}

func (teamsConnector) Spec() Spec {
	return Spec{
		Type: "teams", Name: "Microsoft Teams", SecretKind: SecretKindOAuth,
		Description: "Read the teams, channels and chats of the Microsoft 365 account you authorize; post messages when read-only is off. Authorized with Microsoft, nothing to paste.",
		SecretLabel: "Microsoft account", SecretHint: "Authorized with Microsoft",
		Fields: microsoftFields("On: read teams, channels, chats and search messages. Off: agents can also post messages. Changing this asks for a new authorization.", 25),
		Docs:   "/docs/connectors#microsoft-teams",
	}
}

func (teamsConnector) Validate(cfg Config) (Config, error) {
	return Config{"readOnly": cfg.ReadOnly(), "maxResults": cfg.integer("maxResults", 25, 1, 50)}, nil
}

func (teamsConnector) OAuth(cfg Config) OAuthProvider {
	scopes := []string{"https://graph.microsoft.com/Team.ReadBasic.All", "https://graph.microsoft.com/Channel.ReadBasic.All", "https://graph.microsoft.com/ChannelMessage.Read.All", "https://graph.microsoft.com/Chat.Read"}
	if !cfg.ReadOnly() {
		scopes = append(scopes, "https://graph.microsoft.com/ChannelMessage.Send", "https://graph.microsoft.com/ChatMessage.Send")
	}
	return microsoftOAuth(scopes...)
}

func (teamsConnector) Tools(cfg Config) []model.ToolSnapshot {
	t := []model.ToolSnapshot{
		tool("list_teams", "List teams", "The teams the account belongs to.", `{"type":"object","properties":{}}`, true, false),
		tool("list_channels", "List channels", "The channels of a team.", `{"type":"object","properties":{"team":{"type":"string","description":"team id"}},"required":["team"]}`, true, false),
		tool("read_channel", "Read a channel", "The latest messages of a channel, newest first, with their replies.", `{"type":"object","properties":{"team":{"type":"string"},"channel":{"type":"string"},"max":{"type":"integer"}},"required":["team","channel"]}`, true, false),
		tool("list_chats", "List chats", "The account's recent chats (direct and group).", `{"type":"object","properties":{"max":{"type":"integer"}}}`, true, false),
		tool("read_chat", "Read a chat", "The latest messages of a chat, newest first.", `{"type":"object","properties":{"chat":{"type":"string"},"max":{"type":"integer"}},"required":["chat"]}`, true, false),
		tool("search_messages", "Search messages", "Messages across teams and chats matching the words.", `{"type":"object","properties":{"query":{"type":"string"},"max":{"type":"integer"}},"required":["query"]}`, true, false),
	}
	if !cfg.ReadOnly() {
		t = append(t,
			tool("post_channel_message", "Post in a channel", "Post a message in a channel, as the authorized account.", `{"type":"object","properties":{"team":{"type":"string"},"channel":{"type":"string"},"text":{"type":"string"}},"required":["team","channel","text"]}`, false, false),
			tool("post_chat_message", "Send in a chat", "Send a message in a chat, as the authorized account.", `{"type":"object","properties":{"chat":{"type":"string"},"text":{"type":"string"}},"required":["chat","text"]}`, false, false),
		)
	}
	return t
}

type teamsSession struct{ *graphSession }

func (teamsConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	s, err := openGraph(ctx, g, cfg, secret)
	if err != nil {
		return nil, err
	}
	return &teamsSession{s}, nil
}

type chatMessage struct {
	ID              string `json:"id"`
	CreatedDateTime string `json:"createdDateTime"`
	MessageType     string `json:"messageType"`
	WebURL          string `json:"webUrl"`
	Summary         string `json:"summary"`
	From            struct {
		User struct {
			DisplayName string `json:"displayName"`
		} `json:"user"`
		Application *struct {
			DisplayName string `json:"displayName"`
		} `json:"application"`
		EmailAddress *struct {
			Name    string `json:"name"`
			Address string `json:"address"`
		} `json:"emailAddress"`
	} `json:"from"`
	Body struct {
		ContentType string `json:"contentType"`
		Content     string `json:"content"`
	} `json:"body"`
	Attachments []struct {
		Name string `json:"name"`
	} `json:"attachments"`
	Replies         []chatMessage `json:"replies"`
	ChannelIdentity *struct {
		TeamID    string `json:"teamId"`
		ChannelID string `json:"channelId"`
	} `json:"channelIdentity"`
	ChatID string `json:"chatId"`
}

func (m *chatMessage) author() string {
	switch {
	case m.From.User.DisplayName != "":
		return m.From.User.DisplayName
	case m.From.Application != nil && m.From.Application.DisplayName != "":
		return m.From.Application.DisplayName + " (app)"
	case m.From.EmailAddress != nil:
		if m.From.EmailAddress.Name != "" {
			return m.From.EmailAddress.Name
		}
		return m.From.EmailAddress.Address
	}
	return "system"
}

func (m *chatMessage) text() string {
	if strings.EqualFold(m.Body.ContentType, "html") {
		return htmlToText(m.Body.Content)
	}
	if m.Body.Content == "" {
		return m.Summary
	}
	return strings.TrimSpace(m.Body.Content)
}

// renderMessages lists messages as a table with a bounded body.
func renderMessages(list []chatMessage, more bool) string {
	rows := make([][]any, 0, len(list))
	for _, m := range list {
		if m.MessageType != "" && m.MessageType != "message" {
			continue // joins, renames…
		}
		body := m.text()
		if len(body) > 1500 {
			body = body[:1500] + "…"
		}
		extra := ""
		if n := len(m.Replies); n > 0 {
			extra = fmt.Sprintf("%d replies", n)
		}
		if n := len(m.Attachments); n > 0 {
			if extra != "" {
				extra += ", "
			}
			extra += fmt.Sprintf("%d attachments", n)
		}
		rows = append(rows, []any{m.ID, m.CreatedDateTime, m.author(), body, extra})
	}
	if len(rows) == 0 {
		return "No message."
	}
	return table([]string{"id", "date", "from", "message", "notes"}, rows, more)
}

func (s *teamsSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	def := s.cfg.integer("maxResults", 25, 1, 50)
	switch name {
	case "list_teams":
		var out struct {
			Value []struct {
				ID          string `json:"id"`
				DisplayName string `json:"displayName"`
				Description string `json:"description"`
			} `json:"value"`
		}
		if err := s.h.getJSON(ctx, "/v1.0/me/joinedTeams", url.Values{"$select": {"id,displayName,description"}}, &out); err != nil {
			return errResult("%v", err), nil
		}
		rows := make([][]any, 0, len(out.Value))
		for _, t := range out.Value {
			rows = append(rows, []any{t.ID, t.DisplayName, t.Description})
		}
		return &Result{Text: table([]string{"id", "team", "description"}, rows, false)}, nil
	case "list_channels":
		team := strings.TrimSpace(a.str("team"))
		if team == "" {
			return errResult("team is required"), nil
		}
		var out struct {
			Value []struct {
				ID             string `json:"id"`
				DisplayName    string `json:"displayName"`
				Description    string `json:"description"`
				MembershipType string `json:"membershipType"`
			} `json:"value"`
		}
		if err := s.h.getJSON(ctx, "/v1.0/teams/"+pathID(team)+"/channels", url.Values{"$select": {"id,displayName,description,membershipType"}}, &out); err != nil {
			return errResult("%v", err), nil
		}
		rows := make([][]any, 0, len(out.Value))
		for _, c := range out.Value {
			rows = append(rows, []any{c.ID, c.DisplayName, c.MembershipType, c.Description})
		}
		return &Result{Text: table([]string{"id", "channel", "type", "description"}, rows, false)}, nil
	case "read_channel":
		team, ch := strings.TrimSpace(a.str("team")), strings.TrimSpace(a.str("channel"))
		if team == "" || ch == "" {
			return errResult("team and channel are required"), nil
		}
		var out struct {
			Value []chatMessage `json:"value"`
			Next  string        `json:"@odata.nextLink"`
		}
		if err := s.h.getJSON(ctx, "/v1.0/teams/"+pathID(team)+"/channels/"+pathID(ch)+"/messages", url.Values{"$top": {strconv.Itoa(a.integer("max", def, 1, 50))}, "$expand": {"replies"}}, &out); err != nil {
			return errResult("%v", err), nil
		}
		return &Result{Text: renderMessages(out.Value, out.Next != "")}, nil
	case "list_chats":
		var out struct {
			Value []struct {
				ID                  string `json:"id"`
				Topic               string `json:"topic"`
				ChatType            string `json:"chatType"`
				LastUpdatedDateTime string `json:"lastUpdatedDateTime"`
				Members             []struct {
					DisplayName string `json:"displayName"`
				} `json:"members"`
			} `json:"value"`
			Next string `json:"@odata.nextLink"`
		}
		if err := s.h.getJSON(ctx, "/v1.0/me/chats", url.Values{"$top": {strconv.Itoa(a.integer("max", def, 1, 50))}, "$expand": {"members"}, "$orderby": {"lastMessagePreview/createdDateTime desc"}}, &out); err != nil {
			return errResult("%v", err), nil
		}
		rows := make([][]any, 0, len(out.Value))
		for _, c := range out.Value {
			names := make([]string, 0, len(c.Members))
			for _, m := range c.Members {
				names = append(names, m.DisplayName)
			}
			rows = append(rows, []any{c.ID, c.ChatType, c.Topic, strings.Join(names, ", "), c.LastUpdatedDateTime})
		}
		return &Result{Text: table([]string{"id", "type", "topic", "members", "updated"}, rows, out.Next != "")}, nil
	case "read_chat":
		chat := strings.TrimSpace(a.str("chat"))
		if chat == "" {
			return errResult("chat is required"), nil
		}
		var out struct {
			Value []chatMessage `json:"value"`
			Next  string        `json:"@odata.nextLink"`
		}
		if err := s.h.getJSON(ctx, "/v1.0/chats/"+pathID(chat)+"/messages", url.Values{"$top": {strconv.Itoa(a.integer("max", def, 1, 50))}}, &out); err != nil {
			return errResult("%v", err), nil
		}
		return &Result{Text: renderMessages(out.Value, out.Next != "")}, nil
	case "search_messages":
		q := strings.TrimSpace(a.str("query"))
		if q == "" {
			return errResult("query is required"), nil
		}
		hits, more, err := s.graphSearch(ctx, "chatMessage", q, a.integer("max", def, 1, 50))
		if err != nil {
			return errResult("%v", err), nil
		}
		list := make([]chatMessage, 0, len(hits))
		for _, h := range hits {
			var m chatMessage
			if json.Unmarshal(h, &m) == nil {
				list = append(list, m)
			}
		}
		rows := make([][]any, 0, len(list))
		for _, m := range list {
			where := ""
			switch {
			case m.ChannelIdentity != nil:
				where = "team " + m.ChannelIdentity.TeamID + " · channel " + m.ChannelIdentity.ChannelID
			case m.ChatID != "":
				where = "chat " + m.ChatID
			}
			body := m.text()
			if len(body) > 800 {
				body = body[:800] + "…"
			}
			rows = append(rows, []any{m.ID, m.CreatedDateTime, m.author(), where, body, m.WebURL})
		}
		if len(rows) == 0 {
			return &Result{Text: "No message matches " + q + "."}, nil
		}
		return &Result{Text: table([]string{"id", "date", "from", "where", "message", "link"}, rows, more)}, nil
	case "post_channel_message", "post_chat_message":
		if s.cfg.ReadOnly() {
			return nil, ErrReadOnly
		}
		text := strings.TrimSpace(a.str("text"))
		if text == "" {
			return errResult("text is required"), nil
		}
		path := ""
		if name == "post_channel_message" {
			team, ch := strings.TrimSpace(a.str("team")), strings.TrimSpace(a.str("channel"))
			if team == "" || ch == "" {
				return errResult("team and channel are required"), nil
			}
			path = "/v1.0/teams/" + pathID(team) + "/channels/" + pathID(ch) + "/messages"
		} else {
			chat := strings.TrimSpace(a.str("chat"))
			if chat == "" {
				return errResult("chat is required"), nil
			}
			path = "/v1.0/chats/" + pathID(chat) + "/messages"
		}
		var created struct {
			ID     string `json:"id"`
			WebURL string `json:"webUrl"`
		}
		if err := s.post(ctx, path, map[string]any{"body": map[string]string{"contentType": "text", "content": text}}, &created); err != nil {
			return errResult("%v", err), nil
		}
		return &Result{Text: "Posted (message " + created.ID + ")."}, nil
	}
	return nil, ErrUnknownTool
}

// ---- SharePoint ----

// sharepointConnector reads the SharePoint sites of the account authorized
// for it, live across every site.
type sharepointConnector struct{}

func (sharepointConnector) Spec() Spec {
	return Spec{
		Type: "sharepoint", Name: "SharePoint", SecretKind: SecretKindOAuth,
		Description: "Search the SharePoint sites and document libraries the Microsoft 365 account you authorize can see, and read their documents: Word, PowerPoint, Excel, PDF and text. Read-only. Authorized with Microsoft, nothing to paste.",
		SecretLabel: "Microsoft account", SecretHint: "Authorized with Microsoft",
		Fields: microsoftFields("", 20),
		Docs:   "/docs/connectors#sharepoint",
	}
}

func (sharepointConnector) Validate(cfg Config) (Config, error) {
	return Config{"readOnly": true, "maxResults": cfg.integer("maxResults", 20, 1, 50)}, nil
}

func (sharepointConnector) OAuth(Config) OAuthProvider {
	return microsoftOAuth("https://graph.microsoft.com/Sites.Read.All", "https://graph.microsoft.com/Files.Read.All")
}

func (sharepointConnector) Tools(Config) []model.ToolSnapshot {
	return []model.ToolSnapshot{
		tool("search_sites", "Find sites", "SharePoint sites matching the words.", `{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}`, true, false),
		tool("search_files", "Search documents", "Documents across SharePoint and OneDrive matching the words (name and content). Each result carries the drive and item ids to read it.", `{"type":"object","properties":{"query":{"type":"string"},"max":{"type":"integer"}},"required":["query"]}`, true, false),
		tool("list_files", "Browse a site library", "The files and folders of a site's document library, at the root or in a folder.", `{"type":"object","properties":{"site":{"type":"string","description":"site id"},"folder":{"type":"string","description":"folder item id, root when empty"}},"required":["site"]}`, true, false),
		tool("read_file", "Read a document", "The text of a document by drive and item id: Word, PowerPoint, Excel, PDF and text files (txt, md, csv, json…). Other formats give their details and link.", `{"type":"object","properties":{"drive":{"type":"string"},"id":{"type":"string"}},"required":["drive","id"]}`, true, false),
	}
}

type sharepointSession struct{ *graphSession }

func (sharepointConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	s, err := openGraph(ctx, g, cfg, secret)
	if err != nil {
		return nil, err
	}
	return &sharepointSession{s}, nil
}

// Bounds of a live read. A text file is read when it is at most 2 MB, and
// its first 200 KB are what a tool result can hold, as always. Word,
// PowerPoint, Excel and PDF files are downloaded whole, up to 25 MiB, or
// less when the extraction child takes less.
const (
	graphLiveTextMax   = 2 << 20
	graphLiveOfficeMax = 25 << 20
)

// graphCannotRead is what a live read says of a file it cannot show as
// text.
const graphCannotRead = "This format cannot be read as text here; open the link."

// graphLiveOfficeLimit is the largest Office or PDF file a live read
// downloads: what the extraction child takes, at most 25 MiB.
func graphLiveOfficeLimit() int64 {
	if r := extract.Default(); r != nil && r.Limits.MaxBytes > 0 && r.Limits.MaxBytes < graphLiveOfficeMax {
		return r.Limits.MaxBytes
	}
	return graphLiveOfficeMax
}

// graphLiveReads reports whether a live read extracts a binary kind here.
// A PDF is parsed only in the extraction child, which holds no secret and
// is killed when it takes too long; the zipped Office formats are read by
// bounded readers, in this process when there is no child, as SharePoint
// always read Word and PowerPoint files.
func graphLiveReads(kind string) bool {
	return kind != "pdf" || extract.Default() != nil
}

// readDriveItem reads an item of any drive for the live tools: text files
// as they are, Word, PowerPoint, Excel and PDF files through extraction,
// anything else described with its link. folderNote is what a folder
// gets, with its number of items.
func (s *graphSession) readDriveItem(ctx context.Context, itemPath, folderNote string) (*Result, error) {
	var d driveItem
	if err := s.h.getJSON(ctx, itemPath, url.Values{"$select": {driveItemSelect}}, &d); err != nil {
		return errResult("%v", err), nil
	}
	head := fmt.Sprintf("%s (%s, %d bytes, modified %s)\n%s\n\n", d.Name, d.kind(), d.Size, d.LastModified, d.WebURL)
	if d.Folder != nil {
		return &Result{Text: head + fmt.Sprintf(folderNote, d.Folder.ChildCount)}, nil
	}
	mime := ""
	if d.File != nil {
		mime = d.File.MimeType
	}
	kind := extract.KindOf(mime, d.Name)
	office := extract.Binary(kind)
	switch {
	case office && !graphLiveReads(kind), !office && !textLike(d.kind(), d.Name):
		return &Result{Text: head + graphCannotRead}, nil
	}
	limit, read := int64(graphLiveTextMax), int64(MaxOutput)
	if office {
		limit = graphLiveOfficeLimit()
		read = limit
	}
	tooLarge := fmt.Sprintf("The file is larger than %d MB; open the link.", limit>>20)
	if d.Size > limit {
		return &Result{Text: head + tooLarge}, nil
	}
	// The content answer is a redirect to a pre-authorized download URL;
	// the guard re-validates it and Go drops the bearer across hosts.
	st, data, hdr, trunc, err := s.h.fetch(ctx, http.MethodGet, itemPath+"/content", nil, nil, read, map[string]string{"Accept": "*/*"})
	if err != nil {
		return errResult("%v", err), nil
	}
	if st >= 300 {
		return errResult("%v", classify(st, data, hdr)), nil
	}
	if !office {
		return &Result{Text: clipOutput(head + clipText(strings.TrimSpace(string(data))))}, nil
	}
	if trunc {
		return &Result{Text: head + tooLarge}, nil
	}
	doc, err := extract.Extract(ctx, kind, data)
	switch {
	case errors.Is(err, extract.ErrNoText):
		return &Result{Text: head + "No text could be read from this file: it may be a scanned document; open the link."}, nil
	case errors.Is(err, extract.ErrEncrypted):
		return &Result{Text: head + "The file is protected by a password; open the link."}, nil
	case errors.Is(err, extract.ErrTooLarge):
		return &Result{Text: head + "The file is too large to be read here; open the link."}, nil
	case errors.Is(err, extract.ErrTimeout):
		return &Result{Text: head + "Reading the file took too long; open the link."}, nil
	case errors.Is(err, extract.ErrKilled):
		return &Result{Text: head + "Reading the file was interrupted on our side; try again in a moment, or open the link."}, nil
	case errors.Is(err, extract.ErrUnsupported), errors.Is(err, extract.ErrCorrupt):
		return &Result{Text: head + "The document could not be unpacked; open the link."}, nil
	case err != nil:
		return errResult("the file could not be read: %v", err), nil
	}
	return &Result{Text: clipOutput(head + clipText(doc.Text()))}, nil
}

func (s *sharepointSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	def := s.cfg.integer("maxResults", 20, 1, 50)
	switch name {
	case "search_sites":
		q := strings.TrimSpace(a.str("query"))
		if q == "" {
			return errResult("query is required"), nil
		}
		var out struct {
			Value []struct {
				ID          string `json:"id"`
				DisplayName string `json:"displayName"`
				Name        string `json:"name"`
				WebURL      string `json:"webUrl"`
				Description string `json:"description"`
			} `json:"value"`
		}
		if err := s.h.getJSON(ctx, "/v1.0/sites", url.Values{"search": {q}, "$select": {"id,displayName,name,webUrl,description"}, "$top": {strconv.Itoa(def)}}, &out); err != nil {
			return errResult("%v", err), nil
		}
		rows := make([][]any, 0, len(out.Value))
		for _, site := range out.Value {
			rows = append(rows, []any{site.ID, site.DisplayName, site.WebURL, site.Description})
		}
		if len(rows) == 0 {
			return &Result{Text: "No site matches " + q + "."}, nil
		}
		return &Result{Text: table([]string{"id", "site", "link", "description"}, rows, false)}, nil
	case "search_files":
		q := strings.TrimSpace(a.str("query"))
		if q == "" {
			return errResult("query is required"), nil
		}
		hits, more, err := s.graphSearch(ctx, "driveItem", q, a.integer("max", def, 1, 50))
		if err != nil {
			return errResult("%v", err), nil
		}
		rows := make([][]any, 0, len(hits))
		for _, h := range hits {
			var d struct {
				driveItem
				ParentReference struct {
					DriveID string `json:"driveId"`
					SiteID  string `json:"siteId"`
				} `json:"parentReference"`
			}
			if json.Unmarshal(h, &d) != nil {
				continue
			}
			rows = append(rows, []any{d.ParentReference.DriveID, d.ID, d.Name, d.kind(), d.Size, d.LastModified, d.WebURL})
		}
		if len(rows) == 0 {
			return &Result{Text: "No document matches " + q + "."}, nil
		}
		return &Result{Text: table([]string{"drive", "id", "name", "type", "bytes", "modified", "link"}, rows, more)}, nil
	case "list_files":
		site := strings.TrimSpace(a.str("site"))
		if site == "" {
			return errResult("site is required"), nil
		}
		path := "/v1.0/sites/" + pathID(site) + "/drive/root/children"
		if f := strings.TrimSpace(a.str("folder")); f != "" {
			path = "/v1.0/sites/" + pathID(site) + "/drive/items/" + pathID(f) + "/children"
		}
		var out struct {
			Value []struct {
				driveItem
				ParentReference struct {
					DriveID string `json:"driveId"`
				} `json:"parentReference"`
			} `json:"value"`
			Next string `json:"@odata.nextLink"`
		}
		if err := s.h.getJSON(ctx, path, url.Values{"$top": {strconv.Itoa(def)}, "$select": {driveItemSelect}}, &out); err != nil {
			return errResult("%v", err), nil
		}
		rows := make([][]any, 0, len(out.Value))
		for _, d := range out.Value {
			rows = append(rows, []any{d.ParentReference.DriveID, d.ID, d.Name, d.kind(), d.Size, d.LastModified})
		}
		if len(rows) == 0 {
			return &Result{Text: "Empty."}, nil
		}
		return &Result{Text: table([]string{"drive", "id", "name", "type", "bytes", "modified"}, rows, out.Next != "")}, nil
	case "read_file":
		drive, id := strings.TrimSpace(a.str("drive")), strings.TrimSpace(a.str("id"))
		if drive == "" || id == "" {
			return errResult("drive and id are required"), nil
		}
		return s.readDriveItem(ctx, "/v1.0/drives/"+pathID(drive)+"/items/"+pathID(id), "A folder with %d items.")
	}
	return nil, ErrUnknownTool
}

// ---- Excel ----

type excelConnector struct{}

func (excelConnector) Spec() Spec {
	return Spec{
		Type: "excel", Name: "Microsoft Excel", SecretKind: SecretKindOAuth,
		Description: "Find and read the Excel workbooks in the OneDrive and SharePoint of the Microsoft 365 account you authorize; write cells when read-only is off. Authorized with Microsoft, nothing to paste.",
		SecretLabel: "Microsoft account", SecretHint: "Authorized with Microsoft",
		Fields: []Field{
			{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: "On: find and read. Off: agents can also write cells. Changing this asks for a new authorization."},
			{Key: "maxRows", Label: "Row limit", Type: "number", Default: 200, Hint: "Rows returned per read (max 2000)."},
		},
		Docs: "/docs/connectors#microsoft-excel",
	}
}

func (excelConnector) Validate(cfg Config) (Config, error) {
	return Config{"readOnly": cfg.ReadOnly(), "maxRows": cfg.integer("maxRows", 200, 1, 2000)}, nil
}

func (excelConnector) OAuth(cfg Config) OAuthProvider {
	scopes := []string{"https://graph.microsoft.com/Files.Read.All", "https://graph.microsoft.com/Sites.Read.All"}
	if !cfg.ReadOnly() {
		scopes = append(scopes, "https://graph.microsoft.com/Files.ReadWrite.All")
	}
	return microsoftOAuth(scopes...)
}

func (excelConnector) Tools(cfg Config) []model.ToolSnapshot {
	t := []model.ToolSnapshot{
		tool("search_workbooks", "Find workbooks", "Excel workbooks across OneDrive and SharePoint matching the words. Each result carries the drive and item ids.", `{"type":"object","properties":{"query":{"type":"string"},"max":{"type":"integer"}}}`, true, false),
		tool("list_sheets", "List the sheets", "The worksheets and tables of a workbook.", `{"type":"object","properties":{"drive":{"type":"string"},"id":{"type":"string"}},"required":["drive","id"]}`, true, false),
		tool("read_range", "Read cells", "The values of a worksheet (its used range) or of an address like A1:F50, capped by the row limit.", `{"type":"object","properties":{"drive":{"type":"string"},"id":{"type":"string"},"sheet":{"type":"string"},"address":{"type":"string"}},"required":["drive","id","sheet"]}`, true, false),
	}
	if !cfg.ReadOnly() {
		t = append(t, tool("update_range", "Write cells", "Replace the values of an address with rows of cells.", `{"type":"object","properties":{"drive":{"type":"string"},"id":{"type":"string"},"sheet":{"type":"string"},"address":{"type":"string"},"rows":{"type":"array","items":{"type":"array","items":{}}}},"required":["drive","id","sheet","address","rows"]}`, false, true))
	}
	return t
}

type excelSession struct{ *graphSession }

func (excelConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	s, err := openGraph(ctx, g, cfg, secret)
	if err != nil {
		return nil, err
	}
	return &excelSession{s}, nil
}

func workbookPath(drive, id string) string {
	return "/v1.0/drives/" + pathID(drive) + "/items/" + pathID(id) + "/workbook"
}

func (s *excelSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	limit := s.cfg.integer("maxRows", 200, 1, 2000)
	switch name {
	case "search_workbooks":
		q := strings.TrimSpace(a.str("query"))
		kql := "filetype:xlsx OR filetype:xlsm"
		if q != "" {
			kql = q + " AND (" + kql + ")"
		}
		hits, more, err := s.graphSearch(ctx, "driveItem", kql, a.integer("max", 20, 1, 50))
		if err != nil {
			return errResult("%v", err), nil
		}
		rows := make([][]any, 0, len(hits))
		for _, h := range hits {
			var d struct {
				driveItem
				ParentReference struct {
					DriveID string `json:"driveId"`
				} `json:"parentReference"`
			}
			if json.Unmarshal(h, &d) != nil {
				continue
			}
			rows = append(rows, []any{d.ParentReference.DriveID, d.ID, d.Name, d.LastModified, d.WebURL})
		}
		if len(rows) == 0 {
			return &Result{Text: "No workbook found."}, nil
		}
		return &Result{Text: table([]string{"drive", "id", "name", "modified", "link"}, rows, more)}, nil
	case "list_sheets":
		drive, id := strings.TrimSpace(a.str("drive")), strings.TrimSpace(a.str("id"))
		if drive == "" || id == "" {
			return errResult("drive and id are required"), nil
		}
		var sheets struct {
			Value []struct {
				Name       string `json:"name"`
				Visibility string `json:"visibility"`
			} `json:"value"`
		}
		if err := s.h.getJSON(ctx, workbookPath(drive, id)+"/worksheets", url.Values{"$select": {"name,visibility"}}, &sheets); err != nil {
			return errResult("%v", err), nil
		}
		var tables struct {
			Value []struct {
				Name string `json:"name"`
			} `json:"value"`
		}
		_ = s.h.getJSON(ctx, workbookPath(drive, id)+"/tables", url.Values{"$select": {"name"}}, &tables)
		var b strings.Builder
		b.WriteString("Worksheets:\n")
		for _, sh := range sheets.Value {
			b.WriteString("- " + sh.Name)
			if sh.Visibility != "" && sh.Visibility != "Visible" {
				b.WriteString(" (" + strings.ToLower(sh.Visibility) + ")")
			}
			b.WriteByte('\n')
		}
		if len(tables.Value) > 0 {
			b.WriteString("Tables:\n")
			for _, t := range tables.Value {
				b.WriteString("- " + t.Name + "\n")
			}
		}
		return &Result{Text: strings.TrimSpace(b.String())}, nil
	case "read_range":
		drive, id, sheet := strings.TrimSpace(a.str("drive")), strings.TrimSpace(a.str("id")), strings.TrimSpace(a.str("sheet"))
		if drive == "" || id == "" || sheet == "" {
			return errResult("drive, id and sheet are required"), nil
		}
		path := workbookPath(drive, id) + "/worksheets/" + url.PathEscape(sheet)
		if addr := strings.TrimSpace(a.str("address")); addr != "" {
			path += "/range(address='" + url.PathEscape(strings.ReplaceAll(addr, "'", "''")) + "')"
		} else {
			path += "/usedRange(valuesOnly=true)"
		}
		var out struct {
			Address string  `json:"address"`
			Text    [][]any `json:"text"`
		}
		if err := s.h.getJSON(ctx, path, url.Values{"$select": {"address,text"}}, &out); err != nil {
			return errResult("%v", err), nil
		}
		if len(out.Text) == 0 {
			return &Result{Text: out.Address + " is empty."}, nil
		}
		return &Result{Text: out.Address + "\n\n" + grid(out.Text, limit)}, nil
	case "update_range":
		if s.cfg.ReadOnly() {
			return nil, ErrReadOnly
		}
		drive, id, sheet, addr := strings.TrimSpace(a.str("drive")), strings.TrimSpace(a.str("id")), strings.TrimSpace(a.str("sheet")), strings.TrimSpace(a.str("address"))
		rows, err := rowsArg(a, "rows")
		if drive == "" || id == "" || sheet == "" || addr == "" || err != nil {
			return errResult("drive, id, sheet, address and rows are required"), nil
		}
		// Excel reads a value that starts with "=" as a formula, like Sheets.
		rows, guarded := guardRows(rows)
		b, _ := json.Marshal(map[string]any{"values": rows})
		path := workbookPath(drive, id) + "/worksheets/" + url.PathEscape(sheet) + "/range(address='" + url.PathEscape(strings.ReplaceAll(addr, "'", "''")) + "')"
		st, data, err := s.h.do(ctx, http.MethodPatch, path, nil, b, nil)
		if err != nil {
			return errResult("%v", err), nil
		}
		if st >= 300 {
			return errResult("%v", httpErr(st, data)), nil
		}
		var out struct {
			Address string `json:"address"`
		}
		_ = json.Unmarshal(data, &out)
		text := "Updated " + out.Address + "."
		if note := guardNote(guarded, out.Address); note != "" {
			text += "\n" + note
		}
		return &Result{Text: text}, nil
	}
	return nil, ErrUnknownTool
}

var _ OAuthConnector = teamsConnector{}
var _ OAuthConnector = sharepointConnector{}
var _ OAuthConnector = excelConnector{}
