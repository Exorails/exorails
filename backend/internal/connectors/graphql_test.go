package connectors

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// fakeGraphQL answers introspection for a tiny schema and echoes queries.
func fakeGraphQL(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var seen []string
	mux := http.NewServeMux()
	mux.HandleFunc("/graphql", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Query     string          `json:"query"`
			Variables json.RawMessage `json:"variables"`
		}
		_ = json.Unmarshal(body, &req)
		seen = append(seen, r.Header.Get("Authorization")+" | "+strings.TrimSpace(req.Query))
		w.Header().Set("Content-Type", "application/json")
		q := req.Query
		switch {
		case strings.Contains(q, "__typename"):
			w.Write([]byte(`{"data":{"__typename":"Query"}}`))
		case strings.Contains(q, "__schema"):
			w.Write([]byte(`{"data":{"__schema":{"queryType":{"name":"Query"},"mutationType":{"name":"Mutation"}}}}`))
		case strings.Contains(q, "__type"):
			var vars struct{ Name string }
			_ = json.Unmarshal(req.Variables, &vars)
			switch vars.Name {
			case "Query":
				w.Write([]byte(`{"data":{"__type":{"name":"Query","kind":"OBJECT","description":"Root","fields":[{"name":"user","description":"One user","args":[{"name":"id","type":{"kind":"NON_NULL","name":null,"ofType":{"kind":"SCALAR","name":"ID"}}}],"type":{"kind":"OBJECT","name":"User"}},{"name":"users","args":[],"type":{"kind":"LIST","name":null,"ofType":{"kind":"OBJECT","name":"User"}}}]}}}`))
			case "Mutation":
				w.Write([]byte(`{"data":{"__type":{"name":"Mutation","kind":"OBJECT","fields":[{"name":"deleteUser","args":[{"name":"id","type":{"kind":"SCALAR","name":"ID"}}],"type":{"kind":"SCALAR","name":"Boolean"}}]}}}`))
			case "User":
				w.Write([]byte(`{"data":{"__type":{"name":"User","kind":"OBJECT","fields":[{"name":"id","args":[],"type":{"kind":"SCALAR","name":"ID"}},{"name":"role","args":[],"type":{"kind":"ENUM","name":"Role"}}]}}}`))
			case "Role":
				w.Write([]byte(`{"data":{"__type":{"name":"Role","kind":"ENUM","enumValues":[{"name":"OWNER"},{"name":"ADMIN"}]}}}`))
			default:
				w.Write([]byte(`{"data":{"__type":null}}`))
			}
		case strings.HasPrefix(strings.TrimSpace(q), "mutation"):
			w.Write([]byte(`{"data":{"deleteUser":true}}`))
		case strings.Contains(q, "boom"):
			w.Write([]byte(`{"errors":[{"message":"Cannot query field boom"}],"data":null}`))
		default:
			w.Write([]byte(`{"data":{"user":{"id":"42","vars":` + string(orNull(req.Variables)) + `}}}`))
		}
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts, &seen
}

func orNull(b json.RawMessage) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage("null")
	}
	return b
}

func TestGraphQLConnector(t *testing.T) {
	srv, seen := fakeGraphQL(t)
	g := &netguard.Guard{AllowPrivate: true}
	c, _ := Get("graphql")
	ctx := context.Background()

	if _, err := c.Validate(Config{"endpoint": ""}); err == nil {
		t.Fatal("endpoint is required")
	}
	cfg, err := c.Validate(Config{"endpoint": srv.URL + "/graphql", "authScheme": "bearer", "readOnly": true})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := c.Open(ctx, g, cfg, []byte("tok"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer sess.Close()
	if last := (*seen)[len(*seen)-1]; !strings.HasPrefix(last, "Bearer tok | ") {
		t.Fatalf("bearer not injected on ping: %q", last)
	}
	call := func(tool, args string) *Result {
		t.Helper()
		r, err := sess.Call(ctx, tool, json.RawMessage(args))
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		return r
	}
	r := call("schema", `{}`)
	if r.IsError || !strings.Contains(r.Text, "Query (object Query)") || !strings.Contains(r.Text, "user(id: ID!): User") || !strings.Contains(r.Text, "users: [User]") || !strings.Contains(r.Text, "# One user") {
		t.Fatalf("schema rendering: %+v", r)
	}
	if strings.Contains(r.Text, "Mutation") {
		t.Fatalf("read-only schema must not list mutations: %s", r.Text)
	}
	if r := call("schema", `{"type":"Role"}`); r.IsError || !strings.Contains(r.Text, "values: ADMIN, OWNER") {
		t.Fatalf("enum type: %+v", r)
	}
	if r := call("schema", `{"type":"Nope"}`); !strings.Contains(r.Text, "not found") {
		t.Fatalf("unknown type: %+v", r)
	}
	if r := call("query", `{"query":"query($id: ID!) { user(id: $id) { id } }","variables":{"id":"42"}}`); r.IsError || !strings.Contains(r.Text, `"id": "42"`) || !strings.Contains(r.Text, `"vars"`) {
		t.Fatalf("query with variables: %+v", r)
	}
	if r := call("query", `{"query":"# comment\nmutation { deleteUser(id: \"1\") }"}`); !r.IsError || !strings.Contains(r.Text, "read-only") {
		t.Fatalf("mutation refused in read-only: %+v", r)
	}
	if r := call("query", `{"query":"{ boom }"}`); !r.IsError || !strings.Contains(r.Text, "Cannot query field boom") {
		t.Fatalf("graphql errors → IsError: %+v", r)
	}

	// Writable with header auth: mutations allowed, schema lists Mutation.
	rw, _ := c.Validate(Config{"endpoint": srv.URL + "/graphql", "authScheme": "header", "authName": "X-Shopify-Access-Token", "readOnly": false})
	sess2, err := c.Open(ctx, g, rw, []byte("shpat_1"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess2.Close()
	if r, _ := sess2.Call(ctx, "query", json.RawMessage(`{"query":"mutation { deleteUser(id: \"1\") }"}`)); r.IsError || !strings.Contains(r.Text, `"deleteUser": true`) {
		t.Fatalf("mutation when writable: %+v", r)
	}
	if r, _ := sess2.Call(ctx, "schema", json.RawMessage(`{}`)); r.IsError || !strings.Contains(r.Text, "Mutation (object Mutation)") || !strings.Contains(r.Text, "deleteUser(id: ID): Boolean") {
		t.Fatalf("writable schema lists mutations: %+v", r)
	}
	// Header auth must not leak into Authorization.
	if last := (*seen)[len(*seen)-1]; !strings.HasPrefix(last, " | ") {
		t.Fatalf("header auth must not set Authorization: %q", last)
	}
}

// The read-only guard has to read the document, not a line of it. A single
// line holding a query and a mutation defeated the anchored version, and
// `operationName` then chose the mutation.
func TestGraphQLReadOnlySeesEveryOperation(t *testing.T) {
	for _, doc := range []string{
		"mutation M { deleteUser(id: 1) { id } }",
		"query Q { __typename } mutation M { deleteEverything }",
		"  \n\t mutation { a }",
		"# a comment\nquery Q { me } mutation M { drop }",
		"query Q { me } # comment\nmutation M { drop }",
		"fragment F on User { id } mutation M { drop }",
	} {
		if !declaresMutation(doc) {
			t.Errorf("missed a mutation: %q", doc)
		}
	}
	for _, doc := range []string{
		"query Q { me { id } }",
		"{ me { id } }",
		`query Q { search(term: "mutation") { id } }`,        // the word inside a string
		`query Q { field(note: """a mutation of sorts""") }`, // and inside a block string
		"# mutation in a comment\nquery Q { me }",
		"query Q { mutation { id } }", // a field that happens to be named so
		"fragment F on User { mutation }",
	} {
		if declaresMutation(doc) {
			t.Errorf("refused a read: %q", doc)
		}
	}
}
