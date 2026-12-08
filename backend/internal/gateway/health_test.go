package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// TestGatewayHealth: /health says the replica is up and which version it
// runs, and nothing else.
func TestGatewayHealth(t *testing.T) {
	_, st := testutil.DB(t)
	cfg := testutil.Config()
	gw := New(cfg, st, testutil.Redis(t), testutil.Vault(t), mailer.Log{})
	rec := httptest.NewRecorder()
	gw.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if body["ok"] != true || body["version"] != cfg.GitSHA || len(body) != 2 {
		t.Fatalf("health: %v", body)
	}
}
