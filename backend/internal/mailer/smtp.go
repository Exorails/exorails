package mailer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/config"
)

// FromConfig builds the configured Mailer transport (log, resend, or smtp).
func FromConfig(cfg *config.Config) Mailer {
	if cfg != nil {
		SetPublicURLs(cfg.PublicWebURL, cfg.PublicAppURL)
	}
	switch cfg.MailTransport {
	case "resend":
		return &Resend{APIKey: cfg.ResendAPIKey, From: cfg.MailFrom}
	case "smtp":
		return &SMTP{
			Host: cfg.SMTPHost,
			Port: cfg.SMTPPort,
			User: cfg.SMTPUser,
			Pass: cfg.SMTPPass,
			From: cfg.MailFrom,
			TLS:  cfg.SMTPTLS,
		}
	default:
		return Log{}
	}
}

// SMTP delivers transactional emails over a standard SMTP server (STARTTLS on
// port 587, implicit TLS on port 465, or plaintext relay on localhost/internal
// Docker networks when TLS == "none").
type SMTP struct {
	Host string
	Port int
	User string
	Pass string
	From string
	TLS  string // starttls (default) | tls | none
}

func (s *SMTP) Send(ctx context.Context, m Message) error {
	if s.Host == "" {
		return errors.New("smtp: host is empty")
	}
	fromAddr, err := mail.ParseAddress(s.From)
	if err != nil {
		return fmt.Errorf("smtp: invalid MAIL_FROM: %w", err)
	}
	toAddr, err := mail.ParseAddress(m.To)
	if err != nil {
		return fmt.Errorf("smtp: invalid recipient: %w", err)
	}
	if strings.ContainsAny(m.Subject, "\r\n") || strings.ContainsAny(fromAddr.Address, "\r\n") || strings.ContainsAny(toAddr.Address, "\r\n") {
		return errors.New("smtp: header contains invalid newline")
	}

	port := s.Port
	if port <= 0 {
		port = 587
	}
	addr := net.JoinHostPort(s.Host, strconv.Itoa(port))
	d := &net.Dialer{Timeout: 15 * time.Second}
	rawConn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("smtp: dial %s: %w", addr, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = rawConn.SetDeadline(dl)
	} else {
		_ = rawConn.SetDeadline(time.Now().Add(20 * time.Second))
	}

	tlsCfg := &tls.Config{ServerName: s.Host, MinVersion: tls.VersionTLS12}
	mode := strings.ToLower(strings.TrimSpace(s.TLS))
	if mode == "" {
		mode = "starttls"
	}

	var client *smtp.Client
	if mode == "tls" {
		tc := tls.Client(rawConn, tlsCfg)
		if err := tc.HandshakeContext(ctx); err != nil {
			rawConn.Close()
			return fmt.Errorf("smtp: tls handshake: %w", err)
		}
		client, err = smtp.NewClient(tc, s.Host)
		if err != nil {
			tc.Close()
			return fmt.Errorf("smtp: client: %w", err)
		}
	} else {
		client, err = smtp.NewClient(rawConn, s.Host)
		if err != nil {
			rawConn.Close()
			return fmt.Errorf("smtp: client: %w", err)
		}
		if mode == "starttls" {
			if ok, _ := client.Extension("STARTTLS"); !ok {
				client.Close()
				return errors.New("smtp: server does not advertise STARTTLS (set SMTP_TLS=tls or SMTP_TLS=none)")
			}
			if err := client.StartTLS(tlsCfg); err != nil {
				client.Close()
				return fmt.Errorf("smtp: starttls: %w", err)
			}
		}
	}
	defer client.Close()

	if s.User != "" {
		if err := client.Auth(smtp.PlainAuth("", s.User, s.Pass, s.Host)); err != nil {
			return fmt.Errorf("smtp: auth: %w", err)
		}
	}
	if err := client.Mail(fromAddr.Address); err != nil {
		return fmt.Errorf("smtp: MAIL FROM: %w", err)
	}
	if err := client.Rcpt(toAddr.Address); err != nil {
		return fmt.Errorf("smtp: RCPT TO: %w", err)
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp: DATA: %w", err)
	}
	if _, err := w.Write(buildSMTPMessage(s.From, toAddr.Address, m)); err != nil {
		return fmt.Errorf("smtp: write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp: close data: %w", err)
	}
	_ = client.Quit()
	return nil
}

func buildSMTPMessage(fromHeader, to string, m Message) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\n", fromHeader)
	fmt.Fprintf(&b, "To: %s\r\n", to)
	fmt.Fprintf(&b, "Date: %s\r\n", time.Now().UTC().Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", m.Subject))
	b.WriteString("MIME-Version: 1.0\r\n")
	if m.HTML != "" {
		rb := make([]byte, 12)
		_, _ = rand.Read(rb)
		boundary := "exo_" + hex.EncodeToString(rb)
		fmt.Fprintf(&b, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", boundary)
		fmt.Fprintf(&b, "--%s\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s\r\n", boundary, normalizeCRLF(m.Text))
		fmt.Fprintf(&b, "--%s\r\nContent-Type: text/html; charset=UTF-8\r\n\r\n%s\r\n", boundary, normalizeCRLF(m.HTML))
		fmt.Fprintf(&b, "--%s--\r\n", boundary)
	} else {
		b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n\r\n")
		b.WriteString(normalizeCRLF(m.Text))
	}
	return b.Bytes()
}

func normalizeCRLF(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")
}
