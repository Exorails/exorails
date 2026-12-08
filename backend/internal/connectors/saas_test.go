package connectors

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// The SaaS connectors pin their base URLs to the providers; the tests
// swap them for a fake through the package variables would be one more
// seam, so they exercise the sessions directly on an httpBase pointed at
// the fake and the pure helpers around them.

func fakeGoogle(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var seen []string
	mux := http.NewServeMux()
	jsonOK := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/gmail/v1/users/me/profile", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
		if r.Header.Get("Authorization") != "Bearer ya29.good" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":{"code":401,"message":"Request had invalid authentication credentials.","status":"UNAUTHENTICATED"}}`))
			return
		}
		jsonOK(w, map[string]any{"emailAddress": "ada@acme.com", "messagesTotal": 12})
	})
	mux.HandleFunc("/gmail/v1/users/me/messages", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, "q="+r.URL.Query().Get("q")+" max="+r.URL.Query().Get("maxResults"))
		jsonOK(w, map[string]any{"messages": []map[string]string{{"id": "m1"}, {"id": "m2"}}, "resultSizeEstimate": 2})
	})
	mux.HandleFunc("/gmail/v1/users/me/messages/m1", func(w http.ResponseWriter, r *http.Request) {
		body := base64.RawURLEncoding.EncodeToString([]byte("Hello Ada,\nthe invoice is attached."))
		jsonOK(w, map[string]any{
			"id": "m1", "threadId": "t1", "snippet": "the invoice is attached", "internalDate": "1700000000000", "labelIds": []string{"INBOX"},
			"payload": map[string]any{
				"mimeType": "multipart/mixed",
				"headers":  []map[string]string{{"name": "From", "value": "Bob <bob@acme.com>"}, {"name": "Subject", "value": "Invoice 42"}, {"name": "Date", "value": "Tue, 14 Nov 2023"}},
				"parts": []map[string]any{
					{"mimeType": "text/plain", "body": map[string]any{"data": body, "size": 34}},
					{"mimeType": "application/pdf", "filename": "invoice.pdf", "body": map[string]any{"size": 1234, "attachmentId": "a1"}},
				},
			},
		})
	})
	mux.HandleFunc("/gmail/v1/users/me/messages/m2", func(w http.ResponseWriter, r *http.Request) {
		html := base64.RawURLEncoding.EncodeToString([]byte("<html><body><p>Only <b>HTML</b> here.</p><p>Second line.</p></body></html>"))
		jsonOK(w, map[string]any{"id": "m2", "snippet": "Only HTML here.", "internalDate": "1700000100000", "payload": map[string]any{"mimeType": "text/html", "headers": []map[string]string{{"name": "From", "value": "carol@acme.com"}, {"name": "Subject", "value": "Hi"}}, "body": map[string]any{"data": html, "size": 60}}})
	})
	mux.HandleFunc("/gmail/v1/users/me/messages/send", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Raw string `json:"raw"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		raw, _ := base64.RawURLEncoding.DecodeString(in.Raw)
		seen = append(seen, "send:"+string(raw))
		jsonOK(w, map[string]any{"id": "sent1"})
	})
	mux.HandleFunc("/gmail/v1/users/me/drafts", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, "draft")
		jsonOK(w, map[string]any{"id": "d1", "message": map[string]string{"id": "dm1"}})
	})
	mux.HandleFunc("/drive/v3/about", func(w http.ResponseWriter, r *http.Request) {
		jsonOK(w, map[string]any{"user": map[string]string{"emailAddress": "ada@acme.com"}})
	})
	mux.HandleFunc("/drive/v3/files", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, "drive q="+r.URL.Query().Get("q"))
		// Drive does not sort a search by content: it ranks it.
		if r.URL.Query().Get("orderBy") != "" && strings.Contains(r.URL.Query().Get("q"), "fullText") {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Sorting is not supported for queries with fullText terms. Results are always in descending relevance order.","errors":[{"reason":"invalid"}]}}`))
			return
		}
		jsonOK(w, map[string]any{"files": []map[string]any{{"id": "f1", "name": "Roadmap", "mimeType": "application/vnd.google-apps.document", "modifiedTime": "2026-01-02T03:04:05Z", "webViewLink": "https://docs.google.com/d/f1", "owners": []map[string]string{{"emailAddress": "ada@acme.com"}}}}})
	})
	mux.HandleFunc("/drive/v3/files/f1", func(w http.ResponseWriter, r *http.Request) {
		jsonOK(w, map[string]any{"id": "f1", "name": "Roadmap", "mimeType": "application/vnd.google-apps.document", "modifiedTime": "2026-01-02T03:04:05Z", "webViewLink": "https://docs.google.com/d/f1"})
	})
	mux.HandleFunc("/drive/v3/files/f1/export", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, "export "+r.URL.Query().Get("mimeType"))
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("Q1: ship the assistant\nQ2: integrations"))
	})
	mux.HandleFunc("/calendar/v3/calendars/primary", func(w http.ResponseWriter, r *http.Request) {
		jsonOK(w, map[string]any{"id": "ada@acme.com", "timeZone": "Europe/Paris"})
	})
	mux.HandleFunc("/calendar/v3/calendars/primary/events", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			seen = append(seen, "create "+string(b)+" sendUpdates="+r.URL.Query().Get("sendUpdates"))
			jsonOK(w, map[string]any{"id": "e9", "summary": "Kickoff", "start": map[string]string{"dateTime": "2026-03-04T15:00:00+01:00"}, "end": map[string]string{"dateTime": "2026-03-04T16:00:00+01:00"}, "htmlLink": "https://calendar.google.com/e9"})
			return
		}
		seen = append(seen, "events "+r.URL.Query().Get("timeMin")+" q="+r.URL.Query().Get("q"))
		jsonOK(w, map[string]any{"items": []map[string]any{{"id": "e1", "summary": "Standup", "start": map[string]string{"dateTime": "2026-03-02T09:00:00+01:00"}, "end": map[string]string{"dateTime": "2026-03-02T09:15:00+01:00"}, "organizer": map[string]string{"email": "ada@acme.com"}}}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &seen
}

func TestGmailConnector(t *testing.T) {
	srv, seen := fakeGoogle(t)
	g := &netguard.Guard{AllowPrivate: true}
	ctx := context.Background()
	c, ok := GetOAuth("gmail")
	if !ok {
		t.Fatal("gmail is not an OAuth connector")
	}
	if c.Spec().SecretKind != SecretKindOAuth {
		t.Fatalf("secret kind: %s", c.Spec().SecretKind)
	}
	ro, _ := c.Validate(Config{})
	if len(c.Tools(ro)) != 3 || !strings.Contains(strings.Join(c.OAuth(ro).Scopes, " "), "gmail.readonly") || strings.Contains(strings.Join(c.OAuth(ro).Scopes, " "), "compose") {
		t.Fatalf("read-only tools/scopes: %d %v", len(c.Tools(ro)), c.OAuth(ro).Scopes)
	}
	rw, _ := c.Validate(Config{"readOnly": false, "maxResults": 500})
	if len(c.Tools(rw)) != 5 || !strings.Contains(strings.Join(c.OAuth(rw).Scopes, " "), "gmail.compose") || rw["maxResults"] != 50 {
		t.Fatalf("write tools/scopes: %d %v %v", len(c.Tools(rw)), c.OAuth(rw).Scopes, rw["maxResults"])
	}
	if p := c.OAuth(rw).Params; p["access_type"] != "offline" || p["prompt"] != "consent" {
		t.Fatalf("google params: %v", p)
	}

	// The session on the fake, as the gateway opens it with the token.
	h, err := openBearer(g, srv.URL, []byte("ya29.good"))
	if err != nil {
		t.Fatal(err)
	}
	s := &gmailSession{h: h, cfg: rw}
	if err := s.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if s.Facts()["account"] != "ada@acme.com" {
		t.Fatalf("facts: %v", s.Facts())
	}
	res, err := s.Call(ctx, "search_messages", json.RawMessage(`{"query":"from:bob newer_than:7d","max":2}`))
	if err != nil || res.IsError {
		t.Fatalf("search: %v %+v", err, res)
	}
	if !strings.Contains(res.Text, "| m1 |") || !strings.Contains(res.Text, "Invoice 42") || !strings.Contains(res.Text, "2023-11-14") || !strings.Contains(res.Text, "carol@acme.com") {
		t.Fatalf("search table:\n%s", res.Text)
	}
	res, _ = s.Call(ctx, "read_message", json.RawMessage(`{"id":"m1"}`))
	if res.IsError || !strings.Contains(res.Text, "Subject: Invoice 42") || !strings.Contains(res.Text, "the invoice is attached.") || !strings.Contains(res.Text, "invoice.pdf (application/pdf, 1234 bytes)") {
		t.Fatalf("read:\n%s", res.Text)
	}
	res, _ = s.Call(ctx, "read_message", json.RawMessage(`{"id":"m2"}`))
	if res.IsError || !strings.Contains(res.Text, "Only HTML here.\n\nSecond line.") || strings.Contains(res.Text, "<b>") {
		t.Fatalf("html read:\n%s", res.Text)
	}
	res, _ = s.Call(ctx, "send_message", json.RawMessage(`{"to":"bob@acme.com; carol@acme.com","subject":"Re: Invoice 42 — reçu","body":"Merci, c’est noté.\n"}`))
	if res.IsError || !strings.Contains(res.Text, "Sent to bob@acme.com; carol@acme.com") {
		t.Fatalf("send: %+v", res)
	}
	raw := (*seen)[len(*seen)-1]
	if !strings.Contains(raw, "To: bob@acme.com, carol@acme.com\r\n") || !strings.Contains(raw, "Subject: =?UTF-8?q?") || !strings.Contains(raw, "Content-Transfer-Encoding: quoted-printable") || !strings.Contains(raw, "Merci, c=E2=80=99est not=C3=A9.") {
		t.Fatalf("rfc822:\n%s", raw)
	}
	res, _ = s.Call(ctx, "create_draft", json.RawMessage(`{"to":"bob@acme.com","subject":"Draft","body":"x"}`))
	if res.IsError || !strings.Contains(res.Text, "Draft saved (draft d1)") {
		t.Fatalf("draft: %+v", res)
	}
	// Read-only refuses the write tools even when asked.
	if _, err := (&gmailSession{h: h, cfg: ro}).Call(ctx, "send_message", json.RawMessage(`{"to":"a@b.c","subject":"s","body":"b"}`)); err != ErrReadOnly {
		t.Fatalf("read-only send: %v", err)
	}
	if _, err := s.Call(ctx, "nope", nil); err != ErrUnknownTool {
		t.Fatalf("unknown tool: %v", err)
	}
	// A rejected token reads as an authentication failure, which the
	// service and gateway turn into needs_auth.
	bad, _ := openBearer(g, srv.URL, []byte("ya29.expired"))
	if err := (&gmailSession{h: bad}).Ping(ctx); err == nil || !strings.Contains(err.Error(), "authentication failed (401): Request had invalid authentication credentials.") {
		t.Fatalf("bad token: %v", err)
	}
	if _, err := openBearer(g, srv.URL, []byte("  ")); err == nil || !strings.Contains(err.Error(), "authentication failed") {
		t.Fatalf("empty token: %v", err)
	}
}

func TestGoogleDriveAndCalendar(t *testing.T) {
	srv, seen := fakeGoogle(t)
	g := &netguard.Guard{AllowPrivate: true}
	ctx := context.Background()
	h, _ := openBearer(g, srv.URL, []byte("ya29.good"))

	d := &gdriveSession{h: h, cfg: Config{"maxResults": 20}}
	if err := d.Ping(ctx); err != nil || d.account != "ada@acme.com" {
		t.Fatalf("drive ping: %v %s", err, d.account)
	}
	res, _ := d.Call(ctx, "search_files", json.RawMessage(`{"query":"road'map","type":"doc"}`))
	if res.IsError || !strings.Contains(res.Text, "| f1 | Roadmap | doc |") {
		t.Fatalf("drive search:\n%s", res.Text)
	}
	if q := (*seen)[len(*seen)-1]; !strings.Contains(q, `name contains 'road\'map'`) || !strings.Contains(q, "mimeType = 'application/vnd.google-apps.document'") || !strings.Contains(q, "trashed = false") {
		t.Fatalf("drive query: %s", q)
	}
	res, _ = d.Call(ctx, "read_file", json.RawMessage(`{"id":"f1"}`))
	if res.IsError || !strings.Contains(res.Text, "Roadmap (doc, modified") || !strings.Contains(res.Text, "Q2: integrations") {
		t.Fatalf("drive read:\n%s", res.Text)
	}
	// Docs are exported as markdown, which keeps their headings and tables.
	if e := (*seen)[len(*seen)-1]; e != "export text/markdown" {
		t.Fatalf("export: %s", e)
	}
	if c, _ := GetOAuth("gdrive"); len(c.Tools(nil)) != 3 || c.OAuth(nil).Scopes[0] != "https://www.googleapis.com/auth/drive.readonly" {
		t.Fatalf("drive tools/scopes")
	}

	cal := &gcalSession{h: h, cfg: Config{"readOnly": false, "maxResults": 25}}
	if err := cal.Ping(ctx); err != nil || cal.Facts()["timeZone"] != "Europe/Paris" {
		t.Fatalf("calendar ping: %v %v", err, cal.Facts())
	}
	res, _ = cal.Call(ctx, "list_events", json.RawMessage(`{"from":"2026-03-02","to":"2026-03-08","query":"standup"}`))
	if res.IsError || !strings.Contains(res.Text, "| e1 | 2026-03-02T09:00:00+01:00 |") {
		t.Fatalf("events:\n%s", res.Text)
	}
	if q := (*seen)[len(*seen)-1]; q != "events 2026-03-02T00:00:00Z q=standup" {
		t.Fatalf("events query: %s", q)
	}
	res, _ = cal.Call(ctx, "create_event", json.RawMessage(`{"summary":"Kickoff","start":"2026-03-04T15:00:00+01:00","end":"2026-03-04T16:00:00+01:00","attendees":["bob@acme.com"],"location":"Paris"}`))
	if res.IsError || !strings.Contains(res.Text, "Event created: Kickoff") {
		t.Fatalf("create: %+v", res)
	}
	if c := (*seen)[len(*seen)-1]; !strings.Contains(c, `"attendees":[{"email":"bob@acme.com"}]`) || !strings.Contains(c, `"dateTime":"2026-03-04T15:00:00+01:00"`) || !strings.HasSuffix(c, "sendUpdates=all") {
		t.Fatalf("create body: %s", c)
	}
	res, _ = cal.Call(ctx, "create_event", json.RawMessage(`{"summary":"Offsite","start":"2026-05-01","end":"2026-05-01"}`))
	if res.IsError {
		t.Fatalf("all-day: %+v", res)
	}
	if c := (*seen)[len(*seen)-1]; !strings.Contains(c, `"start":{"date":"2026-05-01"}`) || !strings.Contains(c, `"end":{"date":"2026-05-02"}`) {
		t.Fatalf("all-day body: %s", c)
	}
	if res, _ := cal.Call(ctx, "create_event", json.RawMessage(`{"summary":"x","start":"tomorrow","end":"later"}`)); !res.IsError || !strings.Contains(res.Text, "unreadable date") {
		t.Fatalf("bad date: %+v", res)
	}
	if c, _ := GetOAuth("gcal"); len(c.Tools(Config{"readOnly": true})) != 3 || len(c.Tools(Config{"readOnly": false})) != 4 || !strings.Contains(strings.Join(c.OAuth(Config{"readOnly": false}).Scopes, " "), "calendar.events") {
		t.Fatalf("calendar tools/scopes")
	}
}

func fakeGraph(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var seen []string
	mux := http.NewServeMux()
	jsonOK := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/v1.0/me", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer eyJ.good" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":{"code":"InvalidAuthenticationToken","message":"Access token has expired or is not yet valid."}}`))
			return
		}
		jsonOK(w, map[string]any{"mail": "ada@acme.com", "userPrincipalName": "ada@acme.onmicrosoft.com"})
	})
	mux.HandleFunc("/v1.0/me/messages", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			seen = append(seen, "draft "+string(b))
			w.WriteHeader(201)
			jsonOK(w, map[string]any{"id": "d1", "webLink": "https://outlook.office.com/d1"})
			return
		}
		seen = append(seen, "search="+r.URL.Query().Get("$search")+" orderby="+r.URL.Query().Get("$orderby")+" top="+r.URL.Query().Get("$top"))
		jsonOK(w, map[string]any{"value": []map[string]any{{"id": "m1", "subject": "Invoice 42", "receivedDateTime": "2026-02-01T10:00:00Z", "bodyPreview": "attached", "from": map[string]any{"emailAddress": map[string]string{"name": "Bob", "address": "bob@acme.com"}}}}})
	})
	mux.HandleFunc("/v1.0/me/messages/m1", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, "prefer="+r.Header.Get("Prefer"))
		jsonOK(w, map[string]any{"id": "m1", "subject": "Invoice 42", "receivedDateTime": "2026-02-01T10:00:00Z", "body": map[string]string{"contentType": "html", "content": "<p>Hello<br>World</p>"}, "from": map[string]any{"emailAddress": map[string]string{"address": "bob@acme.com"}}, "toRecipients": []map[string]any{{"emailAddress": map[string]string{"name": "Ada", "address": "ada@acme.com"}}}})
	})
	mux.HandleFunc("/v1.0/me/sendMail", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen = append(seen, "send "+string(b))
		w.WriteHeader(202)
	})
	mux.HandleFunc("/v1.0/me/drive/root/search(q='budget%202026')", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, "drive search")
		jsonOK(w, map[string]any{"value": []map[string]any{{"id": "i1", "name": "budget.csv", "size": 120, "file": map[string]string{"mimeType": "text/csv"}, "webUrl": "https://acme-my.sharepoint.com/i1"}}})
	})
	mux.HandleFunc("/v1.0/me/drive/items/i1", func(w http.ResponseWriter, r *http.Request) {
		jsonOK(w, map[string]any{"id": "i1", "name": "budget.csv", "size": 120, "file": map[string]string{"mimeType": "text/csv"}, "webUrl": "https://acme-my.sharepoint.com/i1"})
	})
	mux.HandleFunc("/v1.0/me/drive/items/i1/content", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/download/i1", http.StatusFound)
	})
	mux.HandleFunc("/download/i1", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, "download auth="+r.Header.Get("Authorization"))
		_, _ = w.Write([]byte("line,amount\nrent,1200"))
	})
	mux.HandleFunc("/v1.0/me/calendarView", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, "view "+r.URL.Query().Get("startDateTime")+" -> "+r.URL.Query().Get("endDateTime"))
		jsonOK(w, map[string]any{"value": []map[string]any{{"id": "e1", "subject": "Board", "start": map[string]string{"dateTime": "2026-03-02T09:00:00.0000000", "timeZone": "UTC"}, "end": map[string]string{"dateTime": "2026-03-02T10:00:00.0000000", "timeZone": "UTC"}, "organizer": map[string]any{"emailAddress": map[string]string{"address": "ada@acme.com"}}}}})
	})
	mux.HandleFunc("/v1.0/me/events", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen = append(seen, "create "+string(b))
		w.WriteHeader(201)
		jsonOK(w, map[string]any{"id": "e9", "subject": "Kickoff", "start": map[string]string{"dateTime": "2026-03-04T14:00:00.0000000", "timeZone": "UTC"}, "end": map[string]string{"dateTime": "2026-03-04T15:00:00.0000000", "timeZone": "UTC"}, "webLink": "https://outlook.office.com/e9"})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &seen
}

func TestMicrosoft365Connectors(t *testing.T) {
	srv, seen := fakeGraph(t)
	g := &netguard.Guard{AllowPrivate: true}
	ctx := context.Background()
	for _, typ := range []string{"outlook", "onedrive", "mscalendar"} {
		c, ok := GetOAuth(typ)
		if !ok || c.Spec().SecretKind != SecretKindOAuth || c.OAuth(nil).Issuer != MicrosoftIssuer {
			t.Fatalf("%s: not a Microsoft OAuth connector", typ)
		}
		if sc := strings.Join(c.OAuth(nil).Scopes, " "); !strings.Contains(sc, "offline_access") || !strings.Contains(sc, "User.Read") {
			t.Fatalf("%s scopes: %s", typ, sc)
		}
	}
	h, _ := openBearer(g, srv.URL, []byte("eyJ.good"))
	base := &graphSession{h: h, cfg: Config{"readOnly": false, "maxResults": 20}}
	if err := base.Ping(ctx); err != nil || base.account != "ada@acme.com" {
		t.Fatalf("ping: %v %s", err, base.account)
	}

	mail := &outlookSession{base}
	res, _ := mail.Call(ctx, "search_messages", json.RawMessage(`{"query":"invoice \"42\"","max":5}`))
	if res.IsError || !strings.Contains(res.Text, "| m1 | 2026-02-01T10:00:00Z | Bob <bob@acme.com> | Invoice 42 |") {
		t.Fatalf("search:\n%s", res.Text)
	}
	if q := (*seen)[len(*seen)-1]; q != `search="invoice "42"" orderby= top=5` {
		t.Fatalf("search query: %s", q)
	}
	res, _ = mail.Call(ctx, "search_messages", json.RawMessage(`{}`))
	if q := (*seen)[len(*seen)-1]; res.IsError || q != "search= orderby=receivedDateTime desc top=20" {
		t.Fatalf("recent query: %s", q)
	}
	res, _ = mail.Call(ctx, "read_message", json.RawMessage(`{"id":"m1"}`))
	if res.IsError || !strings.Contains(res.Text, "To: Ada <ada@acme.com>") || !strings.Contains(res.Text, "Hello\nWorld") || (*seen)[len(*seen)-1] != `prefer=outlook.body-content-type="text"` {
		t.Fatalf("read:\n%s\n%v", res.Text, (*seen)[len(*seen)-1])
	}
	res, _ = mail.Call(ctx, "send_message", json.RawMessage(`{"to":"bob@acme.com","cc":"carol@acme.com","subject":"Re: 42","body":"ok"}`))
	if res.IsError || !strings.Contains(res.Text, "Sent to bob@acme.com") {
		t.Fatalf("send: %+v", res)
	}
	if b := (*seen)[len(*seen)-1]; !strings.Contains(b, `"toRecipients":[{"emailAddress":{"address":"bob@acme.com"}}]`) || !strings.Contains(b, `"ccRecipients":[{"emailAddress":{"address":"carol@acme.com"}}]`) || !strings.Contains(b, `"saveToSentItems":true`) {
		t.Fatalf("send body: %s", b)
	}
	res, _ = mail.Call(ctx, "create_draft", json.RawMessage(`{"to":"bob@acme.com","subject":"D","body":"x"}`))
	if res.IsError || !strings.Contains(res.Text, "Draft saved for bob@acme.com: D (id d1)") {
		t.Fatalf("draft: %+v", res)
	}
	if _, err := (&outlookSession{&graphSession{h: h, cfg: Config{"readOnly": true}}}).Call(ctx, "send_message", json.RawMessage(`{"to":"a@b.c","subject":"s","body":"b"}`)); err != ErrReadOnly {
		t.Fatalf("read-only send: %v", err)
	}

	files := &onedriveSession{base}
	res, _ = files.Call(ctx, "search_files", json.RawMessage(`{"query":"budget 2026"}`))
	if res.IsError || !strings.Contains(res.Text, "| i1 | budget.csv | text/csv | 120 |") {
		t.Fatalf("drive search:\n%s", res.Text)
	}
	res, _ = files.Call(ctx, "read_file", json.RawMessage(`{"id":"i1"}`))
	if res.IsError || !strings.Contains(res.Text, "budget.csv (text/csv, 120 bytes") || !strings.Contains(res.Text, "rent,1200") {
		t.Fatalf("drive read:\n%s", res.Text)
	}
	if d := (*seen)[len(*seen)-1]; !strings.HasPrefix(d, "download auth=") {
		t.Fatalf("download: %s", d)
	}

	cal := &mscalSession{base}
	res, _ = cal.Call(ctx, "list_events", json.RawMessage(`{"from":"2026-03-02T00:00:00Z","to":"2026-03-03"}`))
	if res.IsError || !strings.Contains(res.Text, "| e1 | 2026-03-02T09:00:00Z | 2026-03-02T10:00:00Z | Board |") {
		t.Fatalf("events:\n%s", res.Text)
	}
	if v := (*seen)[len(*seen)-1]; v != "view 2026-03-02T00:00:00Z -> 2026-03-04T00:00:00Z" {
		t.Fatalf("view range: %s", v)
	}
	res, _ = cal.Call(ctx, "create_event", json.RawMessage(`{"subject":"Kickoff","start":"2026-03-04T15:00:00+01:00","end":"2026-03-04T16:00:00+01:00","attendees":["bob@acme.com"]}`))
	if res.IsError || !strings.Contains(res.Text, "Event created: Kickoff (2026-03-04T14:00:00Z → 2026-03-04T15:00:00Z)") {
		t.Fatalf("create: %+v", res)
	}
	if b := (*seen)[len(*seen)-1]; !strings.Contains(b, `"start":{"dateTime":"2026-03-04T14:00:00","timeZone":"UTC"}`) || !strings.Contains(b, `"type":"required"`) {
		t.Fatalf("create body: %s", b)
	}

	// An expired token is an authentication failure for the gateway.
	bad, _ := openBearer(g, srv.URL, []byte("eyJ.old"))
	if err := (&graphSession{h: bad}).Ping(ctx); err == nil || !strings.Contains(err.Error(), "authentication failed (401): Access token has expired") {
		t.Fatalf("expired: %v", err)
	}
}

func TestSaaSHelpers(t *testing.T) {
	if got := htmlToText("<html><head><title>x</title></head><div>Hello&nbsp;<b>Ada</b>,<br/>see <a href='x'>this</a>.</div><style>p{}</style><!-- c --><p>Bye</p><table><tr><td>a</td><td>b</td></tr></table>"); got != "Hello Ada,\nsee this.\n\nBye\n\na b" {
		t.Fatalf("htmlToText: %q", got)
	}
	if !ScopesCover("a b c", []string{"a", "c"}) || ScopesCover("a b", []string{"a", "c"}) || !ScopesCover("", nil) {
		t.Fatal("ScopesCover")
	}
	if _, all, err := when("2026-05-01"); err != nil || !all {
		t.Fatalf("all-day: %v %v", all, err)
	}
	if tm, all, err := when("2026-05-01T10:30"); err != nil || all || tm.Hour() != 10 {
		t.Fatalf("local: %v %v %v", tm, all, err)
	}
	start, end, err := defaultRange("", "")
	if err != nil || end.Sub(start) != 7*24*3600e9 {
		t.Fatalf("default range: %v %v %v", start, end, err)
	}
	if got := splitAddresses("a@x.com, b@y.com;c@z.com\n"); len(got) != 3 || got[2] != "c@z.com" {
		t.Fatalf("addresses: %v", got)
	}
	if !textLike("application/octet-stream", "notes.md") || textLike("application/pdf", "x.pdf") || !textLike("text/plain", "x") {
		t.Fatal("textLike")
	}
	if got := shortMime("application/vnd.google-apps.spreadsheet"); got != "sheet" {
		t.Fatalf("shortMime: %s", got)
	}
}
