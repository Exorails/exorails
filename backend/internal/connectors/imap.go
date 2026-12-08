package connectors

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
)

func init() { register(imapConnector{}) }

type imapConnector struct{}

func (imapConnector) Spec() Spec {
	return Spec{
		Type: "imap", Name: "Email (IMAP / SMTP)", SecretKind: "credentials",
		Description: "Read, search, and optionally send emails over standard IMAP and SMTP using an App Password or mailbox password — works with Gmail App Passwords, OVH Mail, Infomaniak, Fastmail, Proton Bridge, or any self-hosted mail server without an OAuth app.",
		SecretLabel: "Mailbox or App Password",
		SecretHint:  "App password (e.g. Gmail 16-character app password) or mailbox password",
		SecretParts: []Field{
			{Key: "password", Label: "Password / App Password", Type: "password", Required: true, Hint: "Used to log in to IMAP (and SMTP unless a separate SMTP password is set)."},
			{Key: "smtpPassword", Label: "SMTP password (optional)", Type: "password", Hint: "Only if your SMTP server requires a different password from IMAP."},
		},
		Fields: []Field{
			{Key: "email", Label: "Email address", Type: "text", Placeholder: "you@example.com", Required: true},
			{Key: "username", Label: "Username (optional)", Type: "text", Placeholder: "Defaults to the email address", Hint: "Only set if your mail provider's login differs from your email address."},
			{Key: "imapHost", Label: "IMAP host", Type: "text", Placeholder: "imap.gmail.com", Required: true},
			{Key: "imapPort", Label: "IMAP port", Type: "number", Default: 993},
			{Key: "imapTls", Label: "IMAP security", Type: "select", Default: "tls", Options: []string{"tls", "starttls"}},
			{Key: "smtpHost", Label: "SMTP host (optional)", Type: "text", Placeholder: "smtp.gmail.com", Hint: "Needed only to send emails when read-only is turned off."},
			{Key: "smtpPort", Label: "SMTP port", Type: "number", Default: 587},
			{Key: "smtpTls", Label: "SMTP security", Type: "select", Default: "starttls", Options: []string{"starttls", "tls"}},
			{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: "When enabled, send_email is hidden and refused."},
		},
		Docs: "/docs/connectors#imap",
	}
}

func (imapConnector) Validate(cfg Config) (Config, error) {
	email := strings.TrimSpace(cfg.str("email", ""))
	if email == "" {
		return nil, errors.New("email address is required")
	}
	if _, err := mail.ParseAddress(email); err != nil {
		return nil, errors.New("enter a valid email address")
	}
	if hasCRLF(email) {
		return nil, errors.New("email address contains invalid characters")
	}
	imapHost := strings.ToLower(cfg.str("imapHost", ""))
	if imapHost == "" || strings.ContainsAny(imapHost, " /@\r\n") {
		return nil, errors.New("imapHost must be a valid hostname")
	}
	smtpHost := strings.ToLower(cfg.str("smtpHost", ""))
	if smtpHost != "" && strings.ContainsAny(smtpHost, " /@\r\n") {
		return nil, errors.New("smtpHost must be a valid hostname")
	}
	imapTLS := strings.ToLower(cfg.str("imapTls", "tls"))
	if imapTLS != "tls" && imapTLS != "starttls" {
		imapTLS = "tls"
	}
	smtpTLS := strings.ToLower(cfg.str("smtpTls", "starttls"))
	if smtpTLS != "tls" && smtpTLS != "starttls" {
		smtpTLS = "starttls"
	}
	user := cfg.str("username", "")
	if hasCRLF(user) {
		return nil, errors.New("username contains invalid characters")
	}
	return Config{
		"email":    email,
		"username": user,
		"imapHost": imapHost,
		"imapPort": cfg.integer("imapPort", 993, 1, 65535),
		"imapTls":  imapTLS,
		"smtpHost": smtpHost,
		"smtpPort": cfg.integer("smtpPort", 587, 1, 65535),
		"smtpTls":  smtpTLS,
		"readOnly": cfg.ReadOnly(),
	}, nil
}

func (imapConnector) Tools(cfg Config) []model.ToolSnapshot {
	list := []model.ToolSnapshot{
		tool("list_mailboxes", "List mailboxes", "List IMAP folders/mailboxes available in this email account (e.g. INBOX, Sent, Archive).",
			`{"type":"object","properties":{}}`, true, false),
		tool("search_messages", "Search emails", "Search emails in a mailbox (default INBOX) and return matching UIDs with sender, date, and subject.",
			`{"type":"object","properties":{"mailbox":{"type":"string","description":"Folder name, default INBOX"},"query":{"type":"string","description":"Free-text search in subject and body"},"from":{"type":"string","description":"Filter by sender address or name"},"subject":{"type":"string","description":"Filter by subject text"},"since":{"type":"string","description":"ISO date YYYY-MM-DD (messages on or after this date)"},"unseenOnly":{"type":"boolean","description":"Only return unread messages"},"limit":{"type":"integer","description":"Max messages to return (1-30, default 15)"}},"additionalProperties":false}`, true, false),
		tool("read_message", "Read email", "Read the full headers and text content of an email by its UID without marking it as read.",
			`{"type":"object","properties":{"uid":{"type":"integer","description":"Message UID returned by search_messages"},"mailbox":{"type":"string","description":"Folder name, default INBOX"}},"required":["uid"],"additionalProperties":false}`, true, false),
	}
	if !cfg.ReadOnly() && cfg.str("smtpHost", "") != "" {
		list = append(list, tool("send_email", "Send email", "Send an email over SMTP from the configured address.",
			`{"type":"object","properties":{"to":{"type":"array","items":{"type":"string"},"description":"Recipient email addresses"},"cc":{"type":"array","items":{"type":"string"},"description":"Optional CC email addresses"},"subject":{"type":"string","description":"Email subject line"},"body":{"type":"string","description":"Plain-text email body"},"inReplyTo":{"type":"string","description":"Optional Message-ID being replied to"}},"required":["to","subject","body"],"additionalProperties":false}`, false, true))
	}
	return list
}

type imapSecret struct {
	Password     string `json:"password"`
	SMTPPassword string `json:"smtpPassword"`
}

func parseIMAPSecret(raw []byte) imapSecret {
	s := strings.TrimSpace(string(raw))
	var sec imapSecret
	if strings.HasPrefix(s, "{") && json.Unmarshal([]byte(s), &sec) == nil {
		return sec
	}
	return imapSecret{Password: s}
}

type imapSession struct {
	mu      sync.Mutex
	dialer  Dialer
	cfg     Config
	user    string
	pass    string
	smtpPw  string
	client  *imapConn
	facts   map[string]any
}

func validateHostThroughDialer(d Dialer, host string) error {
	if ip := net.ParseIP(host); ip != nil {
		_, err := d.ValidateURL("https://" + net.JoinHostPort(host, "1"))
		return err
	}
	_, err := d.ValidateURL("https://" + host)
	return err
}

func (imapConnector) Open(ctx context.Context, d Dialer, cfg Config, secret []byte) (Session, error) {
	imapHost := cfg.str("imapHost", "")
	if err := validateHostThroughDialer(d, imapHost); err != nil {
		return nil, err
	}
	if smtpHost := cfg.str("smtpHost", ""); smtpHost != "" {
		if err := validateHostThroughDialer(d, smtpHost); err != nil {
			return nil, err
		}
	}
	sec := parseIMAPSecret(secret)
	if sec.Password == "" {
		return nil, errors.New("a mailbox password or app password is required")
	}
	user := cfg.str("username", "")
	if user == "" {
		user = cfg.str("email", "")
	}
	smtpPw := sec.SMTPPassword
	if smtpPw == "" {
		smtpPw = sec.Password
	}
	ic, err := dialIMAP(ctx, d, imapHost, cfg.integer("imapPort", 993, 1, 65535), cfg.str("imapTls", "tls"), user, sec.Password)
	if err != nil {
		return nil, err
	}
	return &imapSession{
		dialer: d,
		cfg:    cfg,
		user:   user,
		pass:   sec.Password,
		smtpPw: smtpPw,
		client: ic,
		facts:  map[string]any{"account": cfg.str("email", "")},
	}, nil
}

func (s *imapSession) Facts() map[string]any { return s.facts }

func (s *imapSession) Ping(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil {
		return errors.New("connection closed")
	}
	_, err := s.client.cmd(ctx, "NOOP")
	return err
}

func (s *imapSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		_ = s.client.close()
		s.client = nil
	}
	return nil
}

func (s *imapSession) ensureConn(ctx context.Context) (*imapConn, error) {
	if s.client != nil {
		if _, err := s.client.cmd(ctx, "NOOP"); err == nil {
			return s.client, nil
		}
		_ = s.client.close()
		s.client = nil
	}
	ic, err := dialIMAP(ctx, s.dialer, s.cfg.str("imapHost", ""), s.cfg.integer("imapPort", 993, 1, 65535), s.cfg.str("imapTls", "tls"), s.user, s.pass)
	if err != nil {
		return nil, err
	}
	s.client = ic
	return ic, nil
}

func (s *imapSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	switch name {
	case "list_mailboxes":
		return s.listMailboxes(ctx)
	case "search_messages":
		return s.searchMessages(ctx, a)
	case "read_message":
		return s.readMessage(ctx, a)
	case "send_email":
		if s.cfg.ReadOnly() {
			return nil, ErrReadOnly
		}
		if s.cfg.str("smtpHost", "") == "" {
			return errResult("SMTP host is not configured on this connector."), nil
		}
		return s.sendEmail(ctx, a)
	default:
		return nil, ErrUnknownTool
	}
}

func (s *imapSession) listMailboxes(ctx context.Context) (*Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ic, err := s.ensureConn(ctx)
	if err != nil {
		return nil, err
	}
	lines, err := ic.cmd(ctx, `LIST "" "*"`)
	if err != nil {
		return errResult("IMAP LIST failed: %v", err), nil
	}
	var boxes []string
	for _, ln := range lines {
		if mb := parseListLine(ln); mb != "" {
			boxes = append(boxes, mb)
		}
	}
	sort.Strings(boxes)
	if len(boxes) == 0 {
		return &Result{Text: "No mailboxes found."}, nil
	}
	return &Result{Text: "Mailboxes (" + strconv.Itoa(len(boxes)) + "):\n- " + strings.Join(boxes, "\n- ")}, nil
}

func (s *imapSession) searchMessages(ctx context.Context, a args) (*Result, error) {
	mailbox := strings.TrimSpace(a.str("mailbox"))
	if mailbox == "" {
		mailbox = "INBOX"
	}
	if hasCRLF(mailbox) {
		return errResult("invalid mailbox name"), nil
	}
	limit := a.integer("limit", 15, 1, 30)

	var criteria []string
	if a.boolean("unseenOnly") {
		criteria = append(criteria, "UNSEEN")
	}
	if from := strings.TrimSpace(a.str("from")); from != "" {
		if hasCRLF(from) {
			return errResult("invalid from filter"), nil
		}
		criteria = append(criteria, "FROM "+imapQuote(from))
	}
	if subj := strings.TrimSpace(a.str("subject")); subj != "" {
		if hasCRLF(subj) {
			return errResult("invalid subject filter"), nil
		}
		criteria = append(criteria, "SUBJECT "+imapQuote(subj))
	}
	if q := strings.TrimSpace(a.str("query")); q != "" {
		if hasCRLF(q) {
			return errResult("invalid search query"), nil
		}
		criteria = append(criteria, "TEXT "+imapQuote(q))
	}
	if since := strings.TrimSpace(a.str("since")); since != "" {
		tm, err := time.Parse("2006-01-02", since)
		if err != nil {
			return errResult("since must be formatted as YYYY-MM-DD"), nil
		}
		criteria = append(criteria, "SINCE "+tm.Format("02-Jan-2006"))
	}
	if len(criteria) == 0 {
		criteria = []string{"ALL"}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	ic, err := s.ensureConn(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := ic.cmd(ctx, "EXAMINE "+imapQuote(mailbox)); err != nil {
		return errResult("could not open mailbox %q: %v", mailbox, err), nil
	}
	lines, err := ic.cmd(ctx, "UID SEARCH "+strings.Join(criteria, " "))
	if err != nil {
		return errResult("IMAP search failed: %v", err), nil
	}
	uids := parseSearchUIDs(lines)
	if len(uids) == 0 {
		return &Result{Text: fmt.Sprintf("No matching messages in %s.", mailbox)}, nil
	}
	// Newest first (highest UIDs).
	sort.Slice(uids, func(i, j int) bool { return uids[i] > uids[j] })
	if len(uids) > limit {
		uids = uids[:limit]
	}

	uidStrings := make([]string, len(uids))
	for i, u := range uids {
		uidStrings[i] = strconv.FormatUint(u, 10)
	}
	fetched, err := ic.fetchLiterals(ctx, "UID FETCH "+strings.Join(uidStrings, ",")+" (UID BODY.PEEK[HEADER.FIELDS (DATE FROM TO SUBJECT MESSAGE-ID)])")
	if err != nil {
		return errResult("failed to fetch message headers: %v", err), nil
	}
	byUID := map[uint64][]byte{}
	for _, f := range fetched {
		if f.uid > 0 {
			byUID[f.uid] = f.body
		}
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Found %d message(s) in %s (showing up to %d newest):\n\n", len(uids), mailbox, limit)
	for _, u := range uids {
		hdr := parseHeaders(byUID[u])
		fmt.Fprintf(&out, "- UID %d | %s | From: %s | Subject: %s\n", u, hdr.Date, hdr.From, hdr.Subject)
	}
	return &Result{Text: clipOutput(out.String())}, nil
}

func (s *imapSession) readMessage(ctx context.Context, a args) (*Result, error) {
	uid := a.integer("uid", 0, 0, 1<<31-1)
	if uid <= 0 {
		return errResult("uid must be a positive integer"), nil
	}
	mailbox := strings.TrimSpace(a.str("mailbox"))
	if mailbox == "" {
		mailbox = "INBOX"
	}
	if hasCRLF(mailbox) {
		return errResult("invalid mailbox name"), nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	ic, err := s.ensureConn(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := ic.cmd(ctx, "EXAMINE "+imapQuote(mailbox)); err != nil {
		return errResult("could not open mailbox %q: %v", mailbox, err), nil
	}
	fetched, err := ic.fetchLiterals(ctx, fmt.Sprintf("UID FETCH %d (UID BODY.PEEK[])", uid))
	if err != nil {
		return errResult("failed to read message %d: %v", uid, err), nil
	}
	if len(fetched) == 0 || len(fetched[0].body) == 0 {
		return errResult("message UID %d not found in %s", uid, mailbox), nil
	}
	return &Result{Text: clipOutput(formatEmailMessage(uint64(uid), fetched[0].body))}, nil
}

func (s *imapSession) sendEmail(ctx context.Context, a args) (*Result, error) {
	toList := sanitizeAddresses(a.strings("to"))
	if len(toList) == 0 {
		return errResult("at least one valid recipient in 'to' is required"), nil
	}
	ccList := sanitizeAddresses(a.strings("cc"))
	subject := strings.TrimSpace(a.str("subject"))
	if subject == "" {
		return errResult("subject is required"), nil
	}
	if hasCRLF(subject) {
		return errResult("subject must be a single line"), nil
	}
	body := a.str("body")
	inReplyTo := strings.TrimSpace(a.str("inReplyTo"))
	if hasCRLF(inReplyTo) {
		return errResult("inReplyTo contains invalid characters"), nil
	}

	from := s.cfg.str("email", "")
	smtpHost := s.cfg.str("smtpHost", "")
	smtpPort := s.cfg.integer("smtpPort", 587, 1, 65535)
	smtpTLS := s.cfg.str("smtpTls", "starttls")
	addr := net.JoinHostPort(smtpHost, strconv.Itoa(smtpPort))

	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	rawConn, err := s.dialer.DialContext(dctx, "tcp", addr)
	if err != nil {
		return errResult("SMTP connection failed: %v", err), nil
	}
	tlsCfg := &tls.Config{ServerName: smtpHost, MinVersion: tls.VersionTLS12}
	var client *smtp.Client
	if smtpTLS == "tls" {
		tc := tls.Client(rawConn, tlsCfg)
		if err := tc.HandshakeContext(dctx); err != nil {
			rawConn.Close()
			return errResult("SMTP TLS handshake failed: %v", err), nil
		}
		client, err = smtp.NewClient(tc, smtpHost)
		if err != nil {
			tc.Close()
			return errResult("SMTP greeting failed: %v", err), nil
		}
	} else {
		client, err = smtp.NewClient(rawConn, smtpHost)
		if err != nil {
			rawConn.Close()
			return errResult("SMTP greeting failed: %v", err), nil
		}
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsCfg); err != nil {
				client.Close()
				return errResult("SMTP STARTTLS failed: %v", err), nil
			}
		} else {
			client.Close()
			return errResult("SMTP server does not support STARTTLS (use TLS on port 465 or enable STARTTLS)"), nil
		}
	}
	defer client.Close()

	auth := smtp.PlainAuth("", s.user, s.smtpPw, smtpHost)
	if err := client.Auth(auth); err != nil {
		return errResult("SMTP authentication failed: %v", err), nil
	}
	if err := client.Mail(from); err != nil {
		return errResult("SMTP MAIL FROM failed: %v", err), nil
	}
	allRcpts := append(append([]string{}, toList...), ccList...)
	for _, rcpt := range allRcpts {
		if err := client.Rcpt(rcpt); err != nil {
			return errResult("SMTP RCPT TO %s failed: %v", rcpt, err), nil
		}
	}
	w, err := client.Data()
	if err != nil {
		return errResult("SMTP DATA failed: %v", err), nil
	}
	var msg bytes.Buffer
	fmt.Fprintf(&msg, "From: %s\r\n", from)
	fmt.Fprintf(&msg, "To: %s\r\n", strings.Join(toList, ", "))
	if len(ccList) > 0 {
		fmt.Fprintf(&msg, "Cc: %s\r\n", strings.Join(ccList, ", "))
	}
	fmt.Fprintf(&msg, "Date: %s\r\n", time.Now().UTC().Format(time.RFC1123Z))
	fmt.Fprintf(&msg, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", subject))
	if inReplyTo != "" {
		fmt.Fprintf(&msg, "In-Reply-To: %s\r\n", inReplyTo)
		fmt.Fprintf(&msg, "References: %s\r\n", inReplyTo)
	}
	msg.WriteString("MIME-Version: 1.0\r\n")
	msg.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	msg.WriteString("Content-Transfer-Encoding: 8bit\r\n\r\n")
	msg.WriteString(strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n"))
	if _, err := w.Write(msg.Bytes()); err != nil {
		return errResult("SMTP write failed: %v", err), nil
	}
	if err := w.Close(); err != nil {
		return errResult("SMTP commit failed: %v", err), nil
	}
	_ = client.Quit()
	return &Result{Text: fmt.Sprintf("Email sent to %s (subject: %q).", strings.Join(allRcpts, ", "), subject)}, nil
}

// ---- Minimal RFC 3501 IMAP4rev1 wire client ----

const maxIMAPLiteral = 4 << 20 // 4 MiB safety cap per fetched message

type imapConn struct {
	conn net.Conn
	br   *bufio.Reader
	tag  int
}

type imapFetchItem struct {
	uid  uint64
	body []byte
}

func dialIMAP(ctx context.Context, d Dialer, host string, port int, tlsMode, user, pass string) (*imapConn, error) {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := d.DialContext(dctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("IMAP connect failed: %w", err)
	}
	tlsCfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	var conn net.Conn = raw
	if tlsMode == "tls" {
		tc := tls.Client(raw, tlsCfg)
		if err := tc.HandshakeContext(dctx); err != nil {
			raw.Close()
			return nil, fmt.Errorf("IMAP TLS handshake failed: %w", err)
		}
		conn = tc
	}
	ic := &imapConn{conn: conn, br: bufio.NewReaderSize(conn, 16*1024)}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	greeting, err := ic.readLine()
	if err != nil {
		ic.close()
		return nil, fmt.Errorf("IMAP greeting failed: %w", err)
	}
	if !strings.HasPrefix(greeting, "* OK") && !strings.HasPrefix(greeting, "* PREAUTH") {
		ic.close()
		return nil, fmt.Errorf("unexpected IMAP greeting: %s", greeting)
	}
	if tlsMode == "starttls" {
		if _, err := ic.cmd(dctx, "STARTTLS"); err != nil {
			ic.close()
			return nil, fmt.Errorf("IMAP STARTTLS failed: %w", err)
		}
		tc := tls.Client(conn, tlsCfg)
		if err := tc.HandshakeContext(dctx); err != nil {
			ic.close()
			return nil, fmt.Errorf("IMAP STARTTLS handshake failed: %w", err)
		}
		ic.conn = tc
		ic.br = bufio.NewReaderSize(tc, 16*1024)
	}
	if _, err := ic.cmd(dctx, "LOGIN "+imapQuote(user)+" "+imapQuote(pass)); err != nil {
		ic.close()
		return nil, &ProviderError{Kind: ErrKindAuth, Msg: "IMAP authentication failed: " + err.Error()}
	}
	return ic, nil
}

func (ic *imapConn) nextTag() string {
	ic.tag++
	return fmt.Sprintf("A%04d", ic.tag)
}

func (ic *imapConn) setDeadline(ctx context.Context) {
	if dl, ok := ctx.Deadline(); ok {
		_ = ic.conn.SetDeadline(dl)
	} else {
		_ = ic.conn.SetDeadline(time.Now().Add(25 * time.Second))
	}
}

func (ic *imapConn) readLine() (string, error) {
	line, err := ic.br.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func (ic *imapConn) cmd(ctx context.Context, command string) ([]string, error) {
	ic.setDeadline(ctx)
	tag := ic.nextTag()
	if _, err := io.WriteString(ic.conn, tag+" "+command+"\r\n"); err != nil {
		return nil, err
	}
	var untagged []string
	for {
		line, err := ic.readLine()
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(line, tag+" ") {
			rest := strings.TrimPrefix(line, tag+" ")
			if strings.HasPrefix(rest, "OK") {
				return untagged, nil
			}
			return nil, errors.New(rest)
		}
		untagged = append(untagged, line)
	}
}

var (
	imapLiteralSizeRe = regexp.MustCompile(`\{(\d+)\}$`)
	imapUIDRe         = regexp.MustCompile(`\bUID (\d+)\b`)
)

func (ic *imapConn) fetchLiterals(ctx context.Context, command string) ([]imapFetchItem, error) {
	ic.setDeadline(ctx)
	tag := ic.nextTag()
	if _, err := io.WriteString(ic.conn, tag+" "+command+"\r\n"); err != nil {
		return nil, err
	}
	var items []imapFetchItem
	for {
		line, err := ic.readLine()
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(line, tag+" ") {
			rest := strings.TrimPrefix(line, tag+" ")
			if strings.HasPrefix(rest, "OK") {
				return items, nil
			}
			return nil, errors.New(rest)
		}
		if m := imapLiteralSizeRe.FindStringSubmatch(line); m != nil {
			n, _ := strconv.Atoi(m[1])
			var uid uint64
			if um := imapUIDRe.FindStringSubmatch(line); um != nil {
				uid, _ = strconv.ParseUint(um[1], 10, 64)
			}
			if n < 0 {
				n = 0
			}
			readLen := min(n, maxIMAPLiteral)
			buf := make([]byte, readLen)
			if _, err := io.ReadFull(ic.br, buf); err != nil {
				return nil, err
			}
			if n > readLen {
				if _, err := io.CopyN(io.Discard, ic.br, int64(n-readLen)); err != nil {
					return nil, err
				}
			}
			// Read the trailing line closing the FETCH item (may also carry UID after the literal).
			trail, err := ic.readLine()
			if err != nil {
				return nil, err
			}
			if uid == 0 {
				if um := imapUIDRe.FindStringSubmatch(trail); um != nil {
					uid, _ = strconv.ParseUint(um[1], 10, 64)
				}
			}
			items = append(items, imapFetchItem{uid: uid, body: buf})
		}
	}
}

func (ic *imapConn) close() error {
	_ = ic.conn.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = io.WriteString(ic.conn, ic.nextTag()+" LOGOUT\r\n")
	return ic.conn.Close()
}

// ---- Parsing & formatting helpers ----

func hasCRLF(s string) bool {
	return strings.ContainsAny(s, "\r\n")
}

func imapQuote(s string) string {
	esc := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
	return `"` + esc + `"`
}

func parseListLine(line string) string {
	// Format: * LIST (\HasNoChildren) "/" "INBOX"  OR  * LIST () "." INBOX
	if !strings.HasPrefix(line, "* LIST ") {
		return ""
	}
	idx := strings.Index(line, ") ")
	if idx < 0 {
		return ""
	}
	rest := strings.TrimSpace(line[idx+2:])
	// Skip hierarchy delimiter token (NIL or "x").
	if strings.HasPrefix(rest, `"`) {
		end := strings.Index(rest[1:], `"`)
		if end < 0 {
			return ""
		}
		rest = strings.TrimSpace(rest[end+2:])
	} else {
		sp := strings.IndexByte(rest, ' ')
		if sp < 0 {
			return ""
		}
		rest = strings.TrimSpace(rest[sp+1:])
	}
	if strings.HasPrefix(rest, `"`) && strings.HasSuffix(rest, `"`) && len(rest) >= 2 {
		rest = strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(rest[1 : len(rest)-1])
	}
	return strings.TrimSpace(rest)
}

func parseSearchUIDs(lines []string) []uint64 {
	var out []uint64
	for _, ln := range lines {
		if !strings.HasPrefix(ln, "* SEARCH") {
			continue
		}
		for _, tok := range strings.Fields(strings.TrimPrefix(ln, "* SEARCH")) {
			if n, err := strconv.ParseUint(tok, 10, 64); err == nil && n > 0 {
				out = append(out, n)
			}
		}
	}
	return out
}

type emailSummary struct {
	Date      string
	From      string
	To        string
	Subject   string
	MessageID string
}

var wordDec = new(mime.WordDecoder)

func decodeHeader(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if dec, err := wordDec.DecodeHeader(v); err == nil {
		return dec
	}
	return v
}

func parseHeaders(raw []byte) emailSummary {
	if len(raw) == 0 {
		return emailSummary{Subject: "(no subject)"}
	}
	msg, err := mail.ReadMessage(bytes.NewReader(append(raw, []byte("\r\n\r\n")...)))
	if err != nil {
		return emailSummary{Subject: "(unparseable headers)"}
	}
	h := msg.Header
	subj := decodeHeader(h.Get("Subject"))
	if subj == "" {
		subj = "(no subject)"
	}
	return emailSummary{
		Date:      strings.TrimSpace(h.Get("Date")),
		From:      decodeHeader(h.Get("From")),
		To:        decodeHeader(h.Get("To")),
		Subject:   subj,
		MessageID: strings.TrimSpace(h.Get("Message-ID")),
	}
}

func formatEmailMessage(uid uint64, raw []byte) string {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return fmt.Sprintf("UID: %d\n\n%s", uid, string(raw))
	}
	h := msg.Header
	var out strings.Builder
	fmt.Fprintf(&out, "UID: %d\n", uid)
	if from := decodeHeader(h.Get("From")); from != "" {
		fmt.Fprintf(&out, "From: %s\n", from)
	}
	if to := decodeHeader(h.Get("To")); to != "" {
		fmt.Fprintf(&out, "To: %s\n", to)
	}
	if cc := decodeHeader(h.Get("Cc")); cc != "" {
		fmt.Fprintf(&out, "Cc: %s\n", cc)
	}
	if date := strings.TrimSpace(h.Get("Date")); date != "" {
		fmt.Fprintf(&out, "Date: %s\n", date)
	}
	if mid := strings.TrimSpace(h.Get("Message-ID")); mid != "" {
		fmt.Fprintf(&out, "Message-ID: %s\n", mid)
	}
	fmt.Fprintf(&out, "Subject: %s\n\n", decodeHeader(h.Get("Subject")))

	plain, htmlText := extractMIMEBody(h.Get("Content-Type"), h.Get("Content-Transfer-Encoding"), msg.Body, 0)
	if strings.TrimSpace(plain) != "" {
		out.WriteString(strings.TrimSpace(plain))
	} else if strings.TrimSpace(htmlText) != "" {
		out.WriteString(stripHTMLTags(htmlText))
	} else {
		out.WriteString("(no text body)")
	}
	return out.String()
}

func extractMIMEBody(contentType, transferEnc string, r io.Reader, depth int) (plain, htmlBody string) {
	if depth > 6 {
		return "", ""
	}
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType == "" {
		mediaType = "text/plain"
	}
	if strings.HasPrefix(mediaType, "multipart/") {
		boundary := params["boundary"]
		if boundary == "" {
			return "", ""
		}
		mr := multipart.NewReader(r, boundary)
		for {
			part, err := mr.NextPart()
			if err != nil {
				break
			}
			p, h := extractMIMEBody(part.Header.Get("Content-Type"), part.Header.Get("Content-Transfer-Encoding"), part, depth+1)
			_ = part.Close()
			if plain == "" && p != "" {
				plain = p
			}
			if htmlBody == "" && h != "" {
				htmlBody = h
			}
			if plain != "" {
				break
			}
		}
		return plain, htmlBody
	}
	if mediaType != "text/plain" && mediaType != "text/html" {
		return "", ""
	}
	dec := decodeTransferReader(transferEnc, io.LimitReader(r, MaxOutput))
	b, _ := io.ReadAll(io.LimitReader(dec, MaxOutput))
	if mediaType == "text/plain" {
		return string(b), ""
	}
	return "", string(b)
}

func decodeTransferReader(enc string, r io.Reader) io.Reader {
	switch strings.ToLower(strings.TrimSpace(enc)) {
	case "base64":
		return base64.NewDecoder(base64.StdEncoding, r)
	case "quoted-printable":
		return quotedprintable.NewReader(r)
	default:
		return r
	}
}

var (
	htmlScriptStyleRe = regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(script|style)>`)
	htmlTagRe         = regexp.MustCompile(`<[^>]+>`)
	multiSpaceRe      = regexp.MustCompile(`[ \t]+`)
)

func stripHTMLTags(s string) string {
	s = htmlScriptStyleRe.ReplaceAllString(s, " ")
	s = htmlTagRe.ReplaceAllString(s, "\n")
	s = html.UnescapeString(s)
	lines := strings.Split(s, "\n")
	var clean []string
	for _, ln := range lines {
		ln = strings.TrimSpace(multiSpaceRe.ReplaceAllString(ln, " "))
		if ln != "" {
			clean = append(clean, ln)
		}
	}
	return strings.Join(clean, "\n")
}

func sanitizeAddresses(in []string) []string {
	var out []string
	for _, raw := range in {
		raw = strings.TrimSpace(raw)
		if raw == "" || hasCRLF(raw) {
			continue
		}
		addr, err := mail.ParseAddress(raw)
		if err != nil || hasCRLF(addr.Address) {
			continue
		}
		out = append(out, addr.Address)
	}
	return out
}
