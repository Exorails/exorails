package connectors

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// fakeK8s emulates the API server routes the connector uses and records
// write requests.
func fakeK8s(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var writes []string
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sa-token" {
			w.WriteHeader(401)
			w.Write([]byte(`{"kind":"Status","message":"Unauthorized","reason":"Unauthorized"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case p == "/version":
			w.Write([]byte(`{"gitVersion":"v1.30.2"}`))
		case p == "/api/v1/namespaces":
			w.Write([]byte(`{"items":[{"metadata":{"name":"default","creationTimestamp":"2026-01-01T00:00:00Z"},"status":{"phase":"Active"}}]}`))
		case p == "/api/v1/namespaces/prod/pods" && r.Method == "GET":
			sel := r.URL.Query().Get("labelSelector")
			w.Write([]byte(`{"items":[{"metadata":{"name":"web-1","creationTimestamp":"2026-01-02T00:00:00Z"},"spec":{"nodeName":"node-a"},"status":{"phase":"Running","containerStatuses":[{"ready":true,"restartCount":2}]},"sel":"` + sel + `"}]}`))
		case p == "/apis/apps/v1/namespaces/prod/deployments":
			w.Write([]byte(`{"items":[{"metadata":{"name":"web"},"spec":{"replicas":3,"template":{"spec":{"containers":[{"image":"ghcr.io/acme/web:1.2"}]}}},"status":{"readyReplicas":3}}]}`))
		case p == "/api/v1/namespaces/prod/services":
			w.Write([]byte(`{"items":[{"metadata":{"name":"web"},"spec":{"type":"ClusterIP","clusterIP":"10.0.0.7","ports":[{"port":80,"protocol":"TCP"}]}}]}`))
		case p == "/api/v1/namespaces/prod/pods/web-1/log":
			w.Header().Set("Content-Type", "text/plain")
			w.Write([]byte("line 1\nline 2 tail=" + r.URL.Query().Get("tailLines") + " container=" + r.URL.Query().Get("container")))
		case p == "/api/v1/namespaces/prod/pods/web-1" && r.Method == "GET":
			w.Write([]byte(`{"kind":"Pod","metadata":{"name":"web-1","managedFields":[{"manager":"kubectl"}]},"spec":{"nodeName":"node-a"}}`))
		case p == "/api/v1/namespaces/prod/events":
			w.Write([]byte(`{"items":[{"lastTimestamp":"2026-01-03T00:00:00Z","type":"Warning","reason":"BackOff","involvedObject":{"kind":"Pod","name":"web-1"},"message":"Back-off restarting failed container"}]}`))
		case p == "/apis/apps/v1/namespaces/prod/deployments/web/scale" && r.Method == "PATCH":
			body, _ := io.ReadAll(r.Body)
			writes = append(writes, "scale:"+r.Header.Get("Content-Type")+":"+string(body))
			w.Write([]byte(`{"spec":{"replicas":5}}`))
		case p == "/apis/apps/v1/namespaces/prod/deployments/web" && r.Method == "PATCH":
			body, _ := io.ReadAll(r.Body)
			writes = append(writes, "restart:"+r.Header.Get("Content-Type")+":"+string(body))
			w.Write([]byte(`{"metadata":{"name":"web"}}`))
		case p == "/api/v1/namespaces/prod/pods/web-1" && r.Method == "DELETE":
			writes = append(writes, "delete:web-1")
			w.Write([]byte(`{"kind":"Status","status":"Success"}`))
		default:
			w.WriteHeader(404)
			w.Write([]byte(`{"kind":"Status","message":"not found","reason":"NotFound"}`))
		}
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts, &writes
}

// selfSignedPEM makes a throwaway CA certificate so the caCert option is
// exercised end to end.
func selfSignedPEM(t *testing.T) string {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-ca"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestKubernetesConnector(t *testing.T) {
	srv, writes := fakeK8s(t)
	g := &netguard.Guard{AllowPrivate: true}
	c, _ := Get("kubernetes")
	ctx := context.Background()

	if _, err := c.Validate(Config{"apiServer": ""}); err == nil {
		t.Fatal("apiServer is required")
	}
	if _, err := c.Validate(Config{"apiServer": srv.URL, "caCert": "not a pem"}); err == nil {
		t.Fatal("caCert must be PEM")
	}
	cfg, err := c.Validate(Config{"apiServer": srv.URL, "namespace": "prod", "readOnly": true, "caCert": selfSignedPEM(t)})
	if err != nil {
		t.Fatal(err)
	}
	if names := toolNames(c.Tools(cfg)); names["scale"] || names["restart"] || names["delete_pod"] {
		t.Fatalf("read-only hides writes: %v", names)
	}
	if _, err := c.Open(ctx, g, cfg, []byte("wrong")); err == nil || !strings.Contains(err.Error(), "authentication failed") {
		t.Fatalf("wrong token: %v", err)
	}
	sess, err := c.Open(ctx, g, cfg, []byte("sa-token"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer sess.Close()
	if v, _ := sess.Facts()["serverVersion"].(string); v != "v1.30.2" {
		t.Fatalf("server version fact: %q", v)
	}
	call := func(tool, args string) *Result {
		t.Helper()
		r, err := sess.Call(ctx, tool, json.RawMessage(args))
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		return r
	}
	if r := call("namespaces", `{}`); r.IsError || !strings.Contains(r.Text, "default") || !strings.Contains(r.Text, "Active") {
		t.Fatalf("namespaces: %+v", r)
	}
	if r := call("pods", `{"selector":"app=web"}`); r.IsError || !strings.Contains(r.Text, "web-1") || !strings.Contains(r.Text, "1/1") || !strings.Contains(r.Text, "node-a") {
		t.Fatalf("pods: %+v", r)
	}
	if r := call("deployments", `{}`); r.IsError || !strings.Contains(r.Text, "3/3") || !strings.Contains(r.Text, "ghcr.io/acme/web:1.2") {
		t.Fatalf("deployments: %+v", r)
	}
	if r := call("services", `{}`); r.IsError || !strings.Contains(r.Text, "ClusterIP") || !strings.Contains(r.Text, "80/TCP") {
		t.Fatalf("services: %+v", r)
	}
	if r := call("logs", `{"pod":"web-1","container":"app","tail":50}`); r.IsError || !strings.Contains(r.Text, "line 2 tail=50 container=app") {
		t.Fatalf("logs: %+v", r)
	}
	if r := call("describe", `{"kind":"pod","name":"web-1"}`); r.IsError || !strings.Contains(r.Text, `"nodeName": "node-a"`) || strings.Contains(r.Text, "managedFields") {
		t.Fatalf("describe (managedFields dropped): %+v", r)
	}
	if r := call("describe", `{"kind":"widget","name":"x"}`); !r.IsError {
		t.Fatalf("unknown kind: %+v", r)
	}
	if r := call("events", `{}`); r.IsError || !strings.Contains(r.Text, "BackOff") || !strings.Contains(r.Text, "Pod/web-1") {
		t.Fatalf("events: %+v", r)
	}
	if r := call("scale", `{"deployment":"web","replicas":5}`); !r.IsError || !strings.Contains(r.Text, "read-only") {
		t.Fatalf("scale refused in read-only: %+v", r)
	}

	// Writable: scale, restart, delete_pod hit the API.
	rw, _ := c.Validate(Config{"apiServer": srv.URL, "namespace": "prod", "readOnly": false})
	sess2, err := c.Open(ctx, g, rw, []byte("sa-token"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess2.Close()
	if r, _ := sess2.Call(ctx, "scale", json.RawMessage(`{"deployment":"web","replicas":5}`)); r.IsError || !strings.Contains(r.Text, "scaled web to 5") {
		t.Fatalf("scale: %+v", r)
	}
	if r, _ := sess2.Call(ctx, "restart", json.RawMessage(`{"deployment":"web"}`)); r.IsError {
		t.Fatalf("restart: %+v", r)
	}
	if r, _ := sess2.Call(ctx, "delete_pod", json.RawMessage(`{"pod":"web-1"}`)); r.IsError {
		t.Fatalf("delete_pod: %+v", r)
	}
	if len(*writes) != 3 || !strings.HasPrefix((*writes)[0], "scale:application/merge-patch+json:{\"spec\":{\"replicas\":5}}") || !strings.Contains((*writes)[1], "restartedAt") || (*writes)[2] != "delete:web-1" {
		t.Fatalf("writes: %v", *writes)
	}
}
