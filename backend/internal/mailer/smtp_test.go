package mailer

import (
	"bufio"
	"context"
	"io"
	"net"
	"strings"
	"testing"
)

func TestSMTP_SendPlainLocal(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var received strings.Builder
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, "220 mock.local ESMTP\r\n")
		br := bufio.NewReader(conn)
		inData := false
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			if inData {
				if line == ".\r\n" {
					inData = false
					_, _ = io.WriteString(conn, "250 2.0.0 Ok\r\n")
					continue
				}
				received.WriteString(line)
				continue
			}
			up := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(up, "EHLO"), strings.HasPrefix(up, "HELO"):
				_, _ = io.WriteString(conn, "250-mock.local\r\n250 SIZE 10485760\r\n")
			case strings.HasPrefix(up, "MAIL FROM:"):
				_, _ = io.WriteString(conn, "250 Ok\r\n")
			case strings.HasPrefix(up, "RCPT TO:"):
				_, _ = io.WriteString(conn, "250 Ok\r\n")
			case up == "DATA":
				inData = true
				_, _ = io.WriteString(conn, "354 End data with <CR><LF>.<CR><LF>\r\n")
			case up == "QUIT":
				_, _ = io.WriteString(conn, "221 Bye\r\n")
				return
			default:
				_, _ = io.WriteString(conn, "250 Ok\r\n")
			}
		}
	}()

	addr := ln.Addr().(*net.TCPAddr)
	s := &SMTP{
		Host: "127.0.0.1",
		Port: addr.Port,
		From: "Exorails <no-reply@example.com>",
		TLS:  "none",
	}
	if err := s.Send(context.Background(), Message{
		To:      "alice@example.com",
		Subject: "Hello Café",
		Text:    "Plain body",
		HTML:    "<p>HTML body</p>",
	}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	<-done
	got := received.String()
	if !strings.Contains(got, "Plain body") || !strings.Contains(got, "<p>HTML body</p>") || !strings.Contains(got, "multipart/alternative") {
		t.Fatalf("unexpected MIME payload:\n%s", got)
	}
}
