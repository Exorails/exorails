package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestUpdateDownload: the published checksum is read from its file, and a
// download whose SHA-256 differs is refused.
func TestUpdateDownload(t *testing.T) {
	bin := []byte("#!/bin/sh\necho exorails-connect test\n")
	h := sha256.Sum256(bin)
	sum := hex.EncodeToString(h[:])
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/connect/dist/agent.sha256":
			_, _ = w.Write([]byte(sum + "  exorails-connect-linux-amd64\n"))
		case "/connect/dist/bad.sha256":
			_, _ = w.Write([]byte("not-a-sum\n"))
		case "/connect/dist/agent":
			_, _ = w.Write(bin)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	c := srv.Client()

	got, err := fetchSum(ctx, c, srv.URL+"/connect/dist/agent.sha256")
	if err != nil || got != sum {
		t.Fatalf("fetchSum = %q, %v", got, err)
	}
	if _, err := fetchSum(ctx, c, srv.URL+"/connect/dist/bad.sha256"); err == nil {
		t.Fatal("a malformed checksum was accepted")
	}
	if _, err := fetchSum(ctx, c, srv.URL+"/connect/dist/missing.sha256"); err == nil {
		t.Fatal("a missing checksum was accepted")
	}
	var buf bytes.Buffer
	if err := download(ctx, c, srv.URL+"/connect/dist/agent", &buf, sum); err != nil || !bytes.Equal(buf.Bytes(), bin) {
		t.Fatalf("download: %v", err)
	}
	err = download(ctx, c, srv.URL+"/connect/dist/agent", &bytes.Buffer{}, strings.Repeat("0", 64))
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("a binary with another checksum was accepted: %v", err)
	}
}
