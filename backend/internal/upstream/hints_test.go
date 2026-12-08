package upstream

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/Exorails/exorails/backend/internal/model"
)

func TestCredentialHint(t *testing.T) {
	none := []model.ToolSnapshot{{Name: "resolve-library-id", Description: "Resolves a package name to a Context7 id."}, {Name: "query-docs", Description: "Fetch documentation."}}
	if h := CredentialHint(none); h != "" {
		t.Fatalf("no hint expected, got %q", h)
	}
	gateway := []model.ToolSnapshot{
		{Name: "deep_research", Description: "ACCOUNT REQUIRED (free — sign in via GitHub at https://example.dev/signup)."},
		{Name: "gmail_list_messages", Description: "List messages in your inbox."},
	}
	if h := CredentialHint(gateway); !strings.Contains(h, "account or a key") {
		t.Fatalf("account hint expected, got %q", h)
	}
	viaTool := []model.ToolSnapshot{
		{Name: "connect_google", Description: "Start the OAuth flow and return the authorization URL."},
		{Name: "list_files", Description: "List files."},
	}
	if h := CredentialHint(viaTool); !strings.Contains(h, "connect_google") {
		t.Fatalf("tool name expected in hint, got %q", h)
	}
}

// An upstream is a system the customer registered, not one we control. A
// response is read whole by the MCP client, so it has to be bounded or one
// hostile server could take a replica down for every environment it serves.
func TestUpstreamResponseIsBounded(t *testing.T) {
	body := io.NopCloser(strings.NewReader(strings.Repeat("a", 64)))
	b := &boundedBody{ReadCloser: body, left: 16}
	n, err := io.Copy(io.Discard, b)
	if n != 16 || !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("read %d bytes, err %v", n, err)
	}
	// A response inside the ceiling reads to its end, unchanged.
	small := &boundedBody{ReadCloser: io.NopCloser(strings.NewReader("hello")), left: MaxUpstreamResponse}
	out, err := io.ReadAll(small)
	if err != nil || string(out) != "hello" {
		t.Fatalf("small body: %q %v", out, err)
	}
}
