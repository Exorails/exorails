// Package mailer sends transactional email through Resend, or logs it when
// no provider is configured (development, CI).
package mailer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// Message is one email.
type Message struct {
	To      string
	Subject string
	Text    string
	HTML    string
}

// Mailer delivers messages.
type Mailer interface {
	Send(ctx context.Context, m Message) error
}

// Log prints emails instead of sending them.
type Log struct{}

func (Log) Send(_ context.Context, m Message) error {
	slog.Info("email (log transport)", "to", m.To, "subject", m.Subject, "text", m.Text)
	return nil
}

// Resend sends through the Resend HTTP API.
type Resend struct {
	APIKey string
	From   string
	HTTP   *http.Client
}

func (r *Resend) Send(ctx context.Context, m Message) error {
	payload, _ := json.Marshal(map[string]any{"from": r.From, "to": []string{m.To}, "subject": m.Subject, "text": m.Text, "html": m.HTML})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.resend.com/emails", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.APIKey)
	req.Header.Set("Content-Type", "application/json")
	c := r.HTTP
	if c == nil {
		c = &http.Client{Timeout: 15 * time.Second}
	}
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return fmt.Errorf("resend: %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}
