package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/Exorails/exorails/backend/internal/model"
)

func init() { register(mongoConnector{}) }

type mongoConnector struct{}

func (mongoConnector) Spec() Spec {
	return Spec{
		Type: "mongodb", Name: "MongoDB", SecretKind: "url",
		Description: "Query collections, inspect the schema and aggregate on your MongoDB from the agent. Paste the connection string; the gateway connects for you.",
		SecretLabel: "Connection string", SecretHint: "mongodb+srv://user:password@cluster.example.net/?retryWrites=true",
		Fields: []Field{
			{Key: "database", Label: "Default database", Type: "text", Placeholder: "app", Hint: "Used when a tool does not name one."},
			{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: "Only find, aggregate, count and schema tools. Turn off to expose insert, update and delete."},
			{Key: "maxDocs", Label: "Document limit", Type: "number", Default: 100, Hint: "Documents returned per query (max 1000)."},
		},
		Docs: "/docs/connectors#mongodb",
	}
}

func (mongoConnector) Validate(cfg Config) (Config, error) {
	out := Config{
		"database": cfg.str("database", ""),
		"readOnly": cfg.ReadOnly(),
		"maxDocs":  cfg.integer("maxDocs", 100, 1, 1000),
	}
	if v, ok := cfg["serverVersion"]; ok {
		out["serverVersion"] = v
	}
	return out, nil
}

func (mongoConnector) Tools(cfg Config) []model.ToolSnapshot {
	ro := cfg.ReadOnly()
	dbNote := ""
	if cfg.str("database", "") == "" {
		dbNote = " A database must be given (no default is set)."
	}
	tools := []model.ToolSnapshot{
		tool("find", "Query a collection", "Return documents matching a filter (extended JSON). Supports projection, sort and a document limit."+dbNote,
			`{"type":"object","properties":{"collection":{"type":"string"},"filter":{"type":"object"},"projection":{"type":"object"},"sort":{"type":"object"},"limit":{"type":"integer"},"database":{"type":"string"}},"required":["collection"]}`, true, false),
		tool("aggregate", "Run an aggregation", "Run a read-only aggregation pipeline (extended JSON array). $out and $merge stages are refused.",
			`{"type":"object","properties":{"collection":{"type":"string"},"pipeline":{"type":"array","items":{"type":"object"}},"database":{"type":"string"}},"required":["collection","pipeline"]}`, true, false),
		tool("count", "Count documents", "Count the documents matching a filter.",
			`{"type":"object","properties":{"collection":{"type":"string"},"filter":{"type":"object"},"database":{"type":"string"}},"required":["collection"]}`, true, false),
		tool("distinct", "Distinct values", "Return the distinct values of a field.",
			`{"type":"object","properties":{"collection":{"type":"string"},"field":{"type":"string"},"filter":{"type":"object"},"database":{"type":"string"}},"required":["collection","field"]}`, true, false),
		tool("schema", "Inspect the schema", "List databases, or the collections of a database, or infer the fields of a collection from a sample when `collection` is given.",
			`{"type":"object","properties":{"database":{"type":"string"},"collection":{"type":"string"}}}`, true, false),
	}
	if !ro {
		tools = append(tools,
			tool("insert_one", "Insert a document", "Insert one document (extended JSON) into a collection.", `{"type":"object","properties":{"collection":{"type":"string"},"document":{"type":"object"},"database":{"type":"string"}},"required":["collection","document"]}`, false, false),
			tool("update_many", "Update documents", "Update every document matching a filter with an update document (e.g. {\"$set\":{…}}).", `{"type":"object","properties":{"collection":{"type":"string"},"filter":{"type":"object"},"update":{"type":"object"},"database":{"type":"string"}},"required":["collection","filter","update"]}`, false, true),
			tool("delete_many", "Delete documents", "Delete every document matching a filter. Irreversible.", `{"type":"object","properties":{"collection":{"type":"string"},"filter":{"type":"object"},"database":{"type":"string"}},"required":["collection","filter"]}`, false, true),
		)
	}
	return tools
}

type mongoSession struct {
	client *mongo.Client
	cfg    Config
	facts  map[string]any
}

func (mongoConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	uri := strings.TrimSpace(string(secret))
	if uri == "" {
		return nil, errors.New("connection string is empty")
	}
	if !strings.HasPrefix(uri, "mongodb://") && !strings.HasPrefix(uri, "mongodb+srv://") {
		return nil, errors.New("connection string must start with mongodb:// or mongodb+srv://")
	}
	for _, h := range mongoHosts(uri) {
		if err := guardHost(g, h); err != nil {
			return nil, err
		}
	}
	opt := options.Client().ApplyURI(uri).
		SetDialer(guardDialer{g}).
		SetConnectTimeout(8 * time.Second).
		SetServerSelectionTimeout(8 * time.Second).
		SetMaxPoolSize(4).
		SetAppName("exorails-connector")
	client, err := mongo.Connect(opt)
	if err != nil {
		return nil, sanitizeMongoErr(err)
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	s := &mongoSession{client: client, cfg: cfg, facts: map[string]any{}}
	var res bson.M
	if err := client.Database("admin").RunCommand(pctx, bson.D{{Key: "buildInfo", Value: 1}}).Decode(&res); err != nil {
		// buildInfo may be denied; a ping still proves connectivity.
		if err2 := client.Database(s.dbName("")).RunCommand(pctx, bson.D{{Key: "ping", Value: 1}}).Err(); err2 != nil {
			_ = client.Disconnect(context.Background())
			return nil, sanitizeMongoErr(err2)
		}
	} else if v, ok := res["version"].(string); ok {
		s.facts["serverVersion"] = v
	}
	return s, nil
}

func (s *mongoSession) Facts() map[string]any { return s.facts }
func (s *mongoSession) Ping(ctx context.Context) error {
	return s.client.Database(s.dbName("")).RunCommand(ctx, bson.D{{Key: "ping", Value: 1}}).Err()
}
func (s *mongoSession) Close() error { return s.client.Disconnect(context.Background()) }

func (s *mongoSession) dbName(override string) string {
	if override != "" {
		return override
	}
	if d := s.cfg.str("database", ""); d != "" {
		return d
	}
	return "admin"
}

func (s *mongoSession) coll(a args) (*mongo.Collection, error) {
	db := s.dbName(a.str("database"))
	if s.cfg.str("database", "") == "" && a.str("database") == "" {
		return nil, errors.New("a database is required (no default is set)")
	}
	name := strings.TrimSpace(a.str("collection"))
	if name == "" {
		return nil, errors.New("collection is required")
	}
	return s.client.Database(db).Collection(name), nil
}

func extJSON(v json.RawMessage, out any) error {
	if len(v) == 0 || string(v) == "null" {
		return bson.UnmarshalExtJSON([]byte("{}"), false, out)
	}
	return bson.UnmarshalExtJSON(v, false, out)
}

func (s *mongoSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	limit := int64(s.cfg.integer("maxDocs", 100, 1, 1000))
	switch name {
	case "find":
		return s.find(ctx, a, limit)
	case "aggregate":
		return s.aggregate(ctx, a, limit)
	case "count":
		return s.count(ctx, a)
	case "distinct":
		return s.distinct(ctx, a)
	case "schema":
		return s.schema(ctx, a)
	case "insert_one", "update_many", "delete_many":
		if s.cfg.ReadOnly() {
			return errResult("%v", ErrReadOnly), nil
		}
		return s.write(ctx, name, a)
	}
	return nil, ErrUnknownTool
}

func (s *mongoSession) find(ctx context.Context, a args, limit int64) (*Result, error) {
	coll, err := s.coll(a)
	if err != nil {
		return errResult("%v", err), nil
	}
	var filter, projection, sort bson.M
	if err := extJSON(a["filter"], &filter); err != nil {
		return errResult("filter is not valid JSON: %v", err), nil
	}
	opt := options.Find().SetLimit(int64(a.integer("limit", int(limit), 1, int(limit))))
	if len(a["projection"]) > 0 {
		_ = extJSON(a["projection"], &projection)
		opt.SetProjection(projection)
	}
	if len(a["sort"]) > 0 {
		_ = extJSON(a["sort"], &sort)
		opt.SetSort(sort)
	}
	cur, err := coll.Find(ctx, filter, opt)
	if err != nil {
		return errResult("%v", sanitizeMongoErr(err)), nil
	}
	return docsResult(ctx, cur)
}

func (s *mongoSession) aggregate(ctx context.Context, a args, limit int64) (*Result, error) {
	coll, err := s.coll(a)
	if err != nil {
		return errResult("%v", err), nil
	}
	var pipeline []bson.M
	if err := bson.UnmarshalExtJSON(a["pipeline"], false, &pipeline); err != nil {
		return errResult("pipeline is not valid JSON: %v", err), nil
	}
	for _, stage := range pipeline {
		for k := range stage {
			if k == "$out" || k == "$merge" {
				return errResult("%s writes data and is not allowed", k), nil
			}
		}
	}
	pipeline = append(pipeline, bson.M{"$limit": limit})
	cur, err := coll.Aggregate(ctx, pipeline)
	if err != nil {
		return errResult("%v", sanitizeMongoErr(err)), nil
	}
	return docsResult(ctx, cur)
}

func (s *mongoSession) count(ctx context.Context, a args) (*Result, error) {
	coll, err := s.coll(a)
	if err != nil {
		return errResult("%v", err), nil
	}
	var filter bson.M
	_ = extJSON(a["filter"], &filter)
	n, err := coll.CountDocuments(ctx, filter)
	if err != nil {
		return errResult("%v", sanitizeMongoErr(err)), nil
	}
	return &Result{Text: fmt.Sprintf("%d document(s)", n)}, nil
}

func (s *mongoSession) distinct(ctx context.Context, a args) (*Result, error) {
	coll, err := s.coll(a)
	if err != nil {
		return errResult("%v", err), nil
	}
	field := strings.TrimSpace(a.str("field"))
	if field == "" {
		return errResult("field is required"), nil
	}
	var filter bson.M
	_ = extJSON(a["filter"], &filter)
	var values []any
	if err := coll.Distinct(ctx, field, filter).Decode(&values); err != nil {
		return errResult("%v", sanitizeMongoErr(err)), nil
	}
	j, _ := bson.MarshalExtJSON(bson.M{"field": field, "values": values}, false, false)
	return &Result{Text: clipOutput(string(j))}, nil
}

func (s *mongoSession) schema(ctx context.Context, a args) (*Result, error) {
	dbOverride := strings.TrimSpace(a.str("database"))
	collName := strings.TrimSpace(a.str("collection"))
	if collName == "" && dbOverride == "" && s.cfg.str("database", "") == "" {
		names, err := s.client.ListDatabaseNames(ctx, bson.M{})
		if err != nil {
			return errResult("%v", sanitizeMongoErr(err)), nil
		}
		return &Result{Text: "Databases\n\n- " + strings.Join(names, "\n- ")}, nil
	}
	db := s.client.Database(s.dbName(dbOverride))
	if collName == "" {
		names, err := db.ListCollectionNames(ctx, bson.M{})
		if err != nil {
			return errResult("%v", sanitizeMongoErr(err)), nil
		}
		return &Result{Text: fmt.Sprintf("Collections in %s\n\n- %s", db.Name(), strings.Join(names, "\n- "))}, nil
	}
	// Infer fields from a sample of documents.
	cur, err := db.Collection(collName).Find(ctx, bson.M{}, options.Find().SetLimit(50))
	if err != nil {
		return errResult("%v", sanitizeMongoErr(err)), nil
	}
	var docs []bson.M
	if err := cur.All(ctx, &docs); err != nil {
		return errResult("%v", sanitizeMongoErr(err)), nil
	}
	fields := map[string]map[string]bool{}
	for _, d := range docs {
		for k, v := range d {
			if fields[k] == nil {
				fields[k] = map[string]bool{}
			}
			fields[k][bsonType(v)] = true
		}
	}
	var rows [][]any
	for k, types := range fields {
		ts := make([]string, 0, len(types))
		for t := range types {
			ts = append(ts, t)
		}
		rows = append(rows, []any{k, strings.Join(ts, " | ")})
	}
	return &Result{Text: fmt.Sprintf("Fields of %s.%s (from %d sampled documents)\n\n%s", db.Name(), collName, len(docs), table([]string{"field", "types"}, rows, false))}, nil
}

func (s *mongoSession) write(ctx context.Context, op string, a args) (*Result, error) {
	coll, err := s.coll(a)
	if err != nil {
		return errResult("%v", err), nil
	}
	switch op {
	case "insert_one":
		var doc bson.M
		if err := extJSON(a["document"], &doc); err != nil {
			return errResult("document is not valid JSON: %v", err), nil
		}
		res, err := coll.InsertOne(ctx, doc)
		if err != nil {
			return errResult("%v", sanitizeMongoErr(err)), nil
		}
		j, _ := bson.MarshalExtJSON(bson.M{"insertedId": res.InsertedID}, false, false)
		return &Result{Text: string(j)}, nil
	case "update_many":
		var filter, update bson.M
		_ = extJSON(a["filter"], &filter)
		if err := extJSON(a["update"], &update); err != nil {
			return errResult("update is not valid JSON: %v", err), nil
		}
		res, err := coll.UpdateMany(ctx, filter, update)
		if err != nil {
			return errResult("%v", sanitizeMongoErr(err)), nil
		}
		return &Result{Text: fmt.Sprintf("matched %d, modified %d", res.MatchedCount, res.ModifiedCount)}, nil
	case "delete_many":
		var filter bson.M
		if err := extJSON(a["filter"], &filter); err != nil {
			return errResult("filter is not valid JSON: %v", err), nil
		}
		res, err := coll.DeleteMany(ctx, filter)
		if err != nil {
			return errResult("%v", sanitizeMongoErr(err)), nil
		}
		return &Result{Text: fmt.Sprintf("%d document(s) deleted", res.DeletedCount)}, nil
	}
	return nil, ErrUnknownTool
}

func docsResult(ctx context.Context, cur *mongo.Cursor) (*Result, error) {
	defer cur.Close(ctx)
	var docs []bson.M
	if err := cur.All(ctx, &docs); err != nil {
		return errResult("%v", sanitizeMongoErr(err)), nil
	}
	j, err := bson.MarshalExtJSONIndent(bson.M{"count": len(docs), "documents": docs}, false, false, "", "  ")
	if err != nil {
		return errResult("%v", err), nil
	}
	return &Result{Text: clipOutput(string(j))}, nil
}

func bsonType(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case int32, int64, float64:
		return "number"
	case bool:
		return "bool"
	case bson.M, bson.D:
		return "object"
	case bson.A, []any:
		return "array"
	case nil:
		return "null"
	case bson.ObjectID:
		return "objectId"
	case bson.DateTime:
		return "date"
	}
	return fmt.Sprintf("%T", v)
}

// mongoHosts extracts the host:port list from a connection string.
func mongoHosts(uri string) []string {
	rest := uri
	for _, p := range []string{"mongodb+srv://", "mongodb://"} {
		rest = strings.TrimPrefix(rest, p)
	}
	if i := strings.LastIndex(rest, "@"); i >= 0 {
		rest = rest[i+1:]
	}
	if i := strings.IndexAny(rest, "/?"); i >= 0 {
		rest = rest[:i]
	}
	var out []string
	for _, h := range strings.Split(rest, ",") {
		if h = strings.TrimSpace(h); h != "" {
			if host, _, err := net.SplitHostPort(h); err == nil {
				out = append(out, host)
			} else {
				out = append(out, h)
			}
		}
	}
	return out
}

// guardDialer routes the mongo driver's TCP dials through the SSRF guard.
type guardDialer struct{ g Dialer }

func (d guardDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return d.g.DialContext(ctx, network, address)
}

func sanitizeMongoErr(err error) error {
	msg := err.Error()
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "auth") && (strings.Contains(low, "fail") || strings.Contains(low, "denied")):
		return errors.New("authentication failed")
	case strings.Contains(low, "destination not allowed"):
		return errors.New("destination not allowed")
	case strings.Contains(low, "server selection") || strings.Contains(low, "dial") || strings.Contains(msg, "://"):
		return errors.New("connection failed")
	}
	if len(msg) > 300 {
		msg = msg[:300]
	}
	return errors.New(msg)
}
