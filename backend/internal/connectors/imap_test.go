package connectors

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

type localTestDialer struct{}

func (localTestDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, addr)
}
func (localTestDialer) Transport() *http.Transport                       { return &http.Transport{} }
func (localTestDialer) CheckRedirect(*http.Request, []*http.Request) error { return nil }
func (localTestDialer) ValidateURL(raw string) (*url.URL, error)         { return url.Parse(raw) }

func selfSignedTLS(t *testing.T) *tls.Config {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
}

func TestIMAPConnector_ValidateAndTools(t *testing.T) {
	c := imapConnector{}
	if _, err := c.Validate(Config{"imapHost": "imap.example.com"}); err == nil {
		t.Fatal("expected error when email missing")
	}
	cfg, err := c.Validate(Config{
		"email":    "alice@example.com",
		"imapHost": "imap.example.com",
		"smtpHost": "smtp.example.com",
		"readOnly": true,
	})
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	roTools := c.Tools(cfg)
	for _, ts := range roTools {
		if ts.Name == "send_email" {
			t.Fatal("send_email must not be exposed in read-only mode")
		}
	}
	cfg["readOnly"] = false
	rwTools := c.Tools(cfg)
	foundSend := false
	for _, ts := range rwTools {
		if ts.Name == "send_email" {
			foundSend = true
		}
	}
	if !foundSend {
		t.Fatal("send_email should be exposed when readOnly=false and smtpHost is set")
	}
}

func TestIMAPConnector_ReadAndParseMIME(t *testing.T) {
	raw := strings.Join([]string{
		"From: =?UTF-8?Q?Alice_Caf=C3=A9?= <alice@example.com>",
		"To: bob@example.com",
		"Subject: =?UTF-8?Q?Facture_d=C3=A9cembre?=",
		"Date: Mon, 06 Dec 2026 10:00:00 +0000",
		"MIME-Version: 1.0",
		`Content-Type: multipart/alternative; boundary="bnd123"`,
		"",
		"--bnd123",
		"Content-Type: text/plain; charset=UTF-8",
		"Content-Transfer-Encoding: quoted-printable",
		"",
		"Bonjour =C3=A0 tous!",
		"--bnd123",
		"Content-Type: text/html; charset=UTF-8",
		"",
		"<p>Bonjour <b>HTML</b></p>",
		"--bnd123--",
	}, "\r\n")

	formatted := formatEmailMessage(42, []byte(raw))
	if !strings.Contains(formatted, "Alice Café") || !strings.Contains(formatted, "Facture décembre") || !strings.Contains(formatted, "Bonjour à tous!") {
		t.Fatalf("unexpected formatted email:\n%s", formatted)
	}
}

func TestIMAPConnector_WireFlow(t *testing.T) {
	// Spin up an in-process mock IMAP4rev1 server speaking STARTTLS/plain TCP?
	// We test the protocol handler directly over net.Pipe with an authenticated imapConn.
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	sampleMsg := "From: sender@example.com\r\nTo: alice@example.com\r\nSubject: Hello Exorails\r\nDate: Mon, 06 Dec 2026 12:00:00 +0000\r\n\r\nBody text here."
	sampleHdr := "From: sender@example.com\r\nTo: alice@example.com\r\nSubject: Hello Exorails\r\nDate: Mon, 06 Dec 2026 12:00:00 +0000\r\n"

	go func() {
		br := bufio.NewReader(sConn)
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			parts := strings.SplitN(line, " ", 2)
			if len(parts) < 2 {
				continue
			}
			tag, cmd := parts[0], parts[1]
			switch {
			case cmd == "NOOP":
				_, _ = fmt.Fprintf(sConn, "%s OK NOOP completed\r\n", tag)
			case strings.HasPrefix(cmd, "LIST "):
				_, _ = fmt.Fprintf(sConn, "* LIST (\\HasNoChildren) \"/\" \"INBOX\"\r\n* LIST (\\Sent) \"/\" \"Sent\"\r\n%s OK LIST completed\r\n", tag)
			case strings.HasPrefix(cmd, "EXAMINE "):
				_, _ = fmt.Fprintf(sConn, "* 1 EXISTS\r\n%s OK [READ-ONLY] EXAMINE completed\r\n", tag)
			case strings.HasPrefix(cmd, "UID SEARCH "):
				_, _ = fmt.Fprintf(sConn, "* SEARCH 101\r\n%s OK SEARCH completed\r\n", tag)
			case strings.Contains(cmd, "HEADER.FIELDS"):
				_, _ = fmt.Fprintf(sConn, "* 1 FETCH (UID 101 BODY[HEADER.FIELDS (DATE FROM TO SUBJECT MESSAGE-ID)] {%d}\r\n%s)\r\n%s OK FETCH completed\r\n", len(sampleHdr), sampleHdr, tag)
			case strings.Contains(cmd, "BODY.PEEK[]"):
				_, _ = fmt.Fprintf(sConn, "* 1 FETCH (UID 101 BODY[] {%d}\r\n%s)\r\n%s OK FETCH completed\r\n", len(sampleMsg), sampleMsg, tag)
			case cmd == "LOGOUT":
				_, _ = fmt.Fprintf(sConn, "* BYE\r\n%s OK LOGOUT\r\n", tag)
				return
			default:
				_, _ = fmt.Fprintf(sConn, "%s BAD unknown %s\r\n", tag, cmd)
			}
		}
	}()

	sess := &imapSession{
		dialer: localTestDialer{},
		cfg:    Config{"email": "alice@example.com", "imapHost": "127.0.0.1", "imapPort": 993, "readOnly": true},
		client: &imapConn{conn: cConn, br: bufio.NewReader(cConn)},
	}
	ctx := context.Background()

	res, err := sess.Call(ctx, "list_mailboxes", nil)
	if err != nil || res.IsError || !strings.Contains(res.Text, "INBOX") || !strings.Contains(res.Text, "Sent") {
		t.Fatalf("list_mailboxes failed: res=%+v err=%v", res, err)
	}

	searchArgs, _ := json.Marshal(map[string]any{"query": "Hello"})
	res, err = sess.Call(ctx, "search_messages", searchArgs)
	if err != nil || res.IsError || !strings.Contains(res.Text, "UID 101") || !strings.Contains(res.Text, "Hello Exorails") {
		t.Fatalf("search_messages failed: res=%+v err=%v", res, err)
	}

	readArgs, _ := json.Marshal(map[string]any{"uid": 101})
	res, err = sess.Call(ctx, "read_message", readArgs)
	if err != nil || res.IsError || !strings.Contains(res.Text, "Body text here.") {
		t.Fatalf("read_message failed: res=%+v err=%v", res, err)
	}

	// Read-only refuses send_email.
	if _, err := sess.Call(ctx, "send_email", json.RawMessage(`{"to":["x@example.com"],"subject":"Hi","body":"yo"}`)); err != ErrReadOnly {
		t.Fatalf("expected ErrReadOnly, got %v", err)
	}

	// Ensure CRLF injection in mailbox/query is rejected.
	badArgs, _ := json.Marshal(map[string]any{"mailbox": "INBOX\r\nA009 DELETE Sent"})
	res, err = sess.Call(ctx, "search_messages", badArgs)
	if err != nil || !res.IsError {
		t.Fatalf("expected error on CRLF injection, got res=%+v err=%v", res, err)
	}

	_ = sess.Close()
	_ = strconv.Itoa(len(selfSignedTLS(t).Certificates))
}
