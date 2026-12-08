package connectors

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
)

func init() { register(s3Connector{}) }

type s3Connector struct{}

func (s3Connector) Spec() Spec {
	return Spec{
		Type: "s3", Name: "Object storage (S3)", SecretKind: "credentials",
		Description: "List buckets and objects, read and (optionally) write objects on Amazon S3 or any S3-compatible store (MinIO, R2, Spaces). The gateway signs the requests for you.",
		SecretLabel: "Access key and secret", SecretHint: `AKIA…:wJalr…  (or {"accessKeyId":"…","secretAccessKey":"…","sessionToken":"…"})`,
		Fields: []Field{
			{Key: "endpoint", Label: "Endpoint", Type: "text", Placeholder: "https://s3.us-east-1.amazonaws.com", Hint: "Leave empty for AWS in the region below. Set it for MinIO, Cloudflare R2, DigitalOcean Spaces…"},
			{Key: "region", Label: "Region", Type: "text", Default: "us-east-1"},
			{Key: "bucket", Label: "Default bucket", Type: "text", Placeholder: "my-bucket", Hint: "Used when a tool does not name one."},
			{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: "List and read only. Turn off to expose put_object and delete_object."},
		},
		Docs: "/docs/connectors#s3",
	}
}

func (s3Connector) Validate(cfg Config) (Config, error) {
	endpoint := strings.TrimRight(cfg.str("endpoint", ""), "/")
	if endpoint != "" && !hasHTTPScheme(endpoint) {
		return nil, errors.New("endpoint must be an https URL")
	}
	region := cfg.str("region", "us-east-1")
	if endpoint == "" {
		endpoint = "https://s3." + region + ".amazonaws.com"
	}
	return Config{
		"endpoint": endpoint,
		"region":   region,
		"bucket":   cfg.str("bucket", ""),
		"readOnly": cfg.ReadOnly(),
	}, nil
}

func (s3Connector) Tools(cfg Config) []model.ToolSnapshot {
	ro := cfg.ReadOnly()
	tools := []model.ToolSnapshot{
		tool("list_buckets", "List buckets", "List the buckets the credential can see.", `{"type":"object","properties":{}}`, true, false),
		tool("list_objects", "List objects", "List objects under a prefix. Returns keys with size and last-modified, plus a continuation token when there are more.",
			`{"type":"object","properties":{"bucket":{"type":"string"},"prefix":{"type":"string"},"delimiter":{"type":"string"},"continuationToken":{"type":"string"},"maxKeys":{"type":"integer"}}}`, true, false),
		tool("get_object", "Read an object", "Return the content of a text object (bounded to maxBytes, default 64 KB). Binary objects are reported, not returned.",
			`{"type":"object","properties":{"bucket":{"type":"string"},"key":{"type":"string"},"maxBytes":{"type":"integer"}},"required":["key"]}`, true, false),
		tool("stat_object", "Object metadata", "Return the size, type and last-modified of an object without downloading it.",
			`{"type":"object","properties":{"bucket":{"type":"string"},"key":{"type":"string"}},"required":["key"]}`, true, false),
	}
	if !ro {
		tools = append(tools,
			tool("put_object", "Write an object", "Upload a text object. Overwrites any object with the same key.", `{"type":"object","properties":{"bucket":{"type":"string"},"key":{"type":"string"},"content":{"type":"string"},"contentType":{"type":"string"}},"required":["key","content"]}`, false, true),
			tool("delete_object", "Delete an object", "Delete one object. Irreversible.", `{"type":"object","properties":{"bucket":{"type":"string"},"key":{"type":"string"}},"required":["key"]}`, false, true),
		)
	}
	return tools
}

type s3Creds struct {
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
	SessionToken    string `json:"sessionToken"`
}

type s3Session struct {
	http     *http.Client
	endpoint string
	host     string
	region   string
	cfg      Config
	creds    s3Creds
}

func (s3Connector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	raw := strings.TrimSpace(string(secret))
	if raw == "" {
		return nil, errors.New("access key and secret are required")
	}
	var creds s3Creds
	if strings.HasPrefix(raw, "{") {
		if err := json.Unmarshal([]byte(raw), &creds); err != nil {
			return nil, errors.New("credentials JSON is not valid")
		}
	} else if i := strings.Index(raw, ":"); i > 0 {
		creds.AccessKeyID, creds.SecretAccessKey = raw[:i], raw[i+1:]
	}
	if creds.AccessKeyID == "" || creds.SecretAccessKey == "" {
		return nil, errors.New("both an access key id and a secret access key are required")
	}
	endpoint := cfg.str("endpoint", "")
	u, err := g.ValidateURL(endpoint)
	if err != nil {
		return nil, err
	}
	s := &s3Session{
		http:     &http.Client{Transport: g.Transport(), CheckRedirect: g.CheckRedirect, Timeout: 30 * time.Second},
		endpoint: strings.TrimRight(endpoint, "/"), host: u.Host, region: cfg.str("region", "us-east-1"), cfg: cfg, creds: creds,
	}
	pctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	// Prove the credential works: list buckets, or head the default bucket.
	if _, err := s.do(pctx, "GET", "/", nil, nil, nil); err != nil {
		if b := cfg.str("bucket", ""); b != "" {
			if _, err2 := s.do(pctx, "GET", "/"+b, url.Values{"list-type": {"2"}, "max-keys": {"1"}}, nil, nil); err2 != nil {
				return nil, err
			}
		} else {
			return nil, err
		}
	}
	return s, nil
}

func (s *s3Session) Facts() map[string]any { return map[string]any{} }
func (s *s3Session) Ping(ctx context.Context) error {
	_, err := s.do(ctx, "GET", "/", url.Values{"max-keys": {"0"}}, nil, nil)
	return err
}
func (s *s3Session) Close() error { return nil }

// objectPath escapes each segment of a key. Object keys legally contain
// characters a URL reads as syntax: a percent breaks the parse, a question
// mark or a hash silently truncates the key and, with it, the signature.
func objectPath(bucket, key string) string {
	out := "/" + url.PathEscape(bucket)
	for _, seg := range strings.Split(key, "/") {
		out += "/" + url.PathEscape(seg)
	}
	return out
}

func (s *s3Session) bucket(a args) (string, error) {
	b := strings.TrimSpace(a.str("bucket"))
	if b == "" {
		b = s.cfg.str("bucket", "")
	}
	if b == "" {
		return "", errors.New("a bucket is required (no default is set)")
	}
	return b, nil
}

func (s *s3Session) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	switch name {
	case "list_buckets":
		return s.listBuckets(ctx)
	case "list_objects":
		return s.listObjects(ctx, a)
	case "get_object":
		return s.getObject(ctx, a)
	case "stat_object":
		return s.statObject(ctx, a)
	case "put_object":
		if s.cfg.ReadOnly() {
			return errResult("%v", ErrReadOnly), nil
		}
		return s.putObject(ctx, a)
	case "delete_object":
		if s.cfg.ReadOnly() {
			return errResult("%v", ErrReadOnly), nil
		}
		return s.deleteObject(ctx, a)
	}
	return nil, ErrUnknownTool
}

func (s *s3Session) listBuckets(ctx context.Context) (*Result, error) {
	body, err := s.do(ctx, "GET", "/", nil, nil, nil)
	if err != nil {
		return errResult("%v", err), nil
	}
	var out struct {
		Buckets struct {
			Bucket []struct {
				Name         string
				CreationDate string
			}
		}
	}
	_ = xml.Unmarshal(body, &out)
	var rows [][]any
	for _, b := range out.Buckets.Bucket {
		rows = append(rows, []any{b.Name, b.CreationDate})
	}
	return &Result{Text: table([]string{"bucket", "created"}, rows, false)}, nil
}

func (s *s3Session) listObjects(ctx context.Context, a args) (*Result, error) {
	bucket, err := s.bucket(a)
	if err != nil {
		return errResult("%v", err), nil
	}
	q := url.Values{"list-type": {"2"}}
	if p := a.str("prefix"); p != "" {
		q.Set("prefix", p)
	}
	if d := a.str("delimiter"); d != "" {
		q.Set("delimiter", d)
	}
	if t := a.str("continuationToken"); t != "" {
		q.Set("continuation-token", t)
	}
	q.Set("max-keys", fmt.Sprint(a.integer("maxKeys", 200, 1, 1000)))
	body, err := s.do(ctx, "GET", "/"+bucket, q, nil, nil)
	if err != nil {
		return errResult("%v", err), nil
	}
	var out struct {
		Contents []struct {
			Key          string
			Size         int64
			LastModified string
		}
		CommonPrefixes        []struct{ Prefix string }
		IsTruncated           bool
		NextContinuationToken string
	}
	_ = xml.Unmarshal(body, &out)
	var rows [][]any
	for _, p := range out.CommonPrefixes {
		rows = append(rows, []any{p.Prefix, "", "(prefix)"})
	}
	for _, o := range out.Contents {
		rows = append(rows, []any{o.Key, o.Size, o.LastModified})
	}
	text := table([]string{"key", "size", "modified"}, rows, false)
	if out.IsTruncated {
		text += "\ncontinuation token: " + out.NextContinuationToken
	}
	return &Result{Text: text}, nil
}

func (s *s3Session) getObject(ctx context.Context, a args) (*Result, error) {
	bucket, err := s.bucket(a)
	if err != nil {
		return errResult("%v", err), nil
	}
	key := strings.TrimLeft(a.str("key"), "/")
	if key == "" {
		return errResult("key is required"), nil
	}
	max := a.integer("maxBytes", 64<<10, 1, MaxOutput)
	body, err := s.do(ctx, "GET", objectPath(bucket, key), nil, nil, &max)
	if err != nil {
		return errResult("%v", err), nil
	}
	if !looksTextual(body) {
		return errResult("object %s is binary (%d bytes read); this tool returns text only", key, len(body)), nil
	}
	return &Result{Text: clipOutput(string(body))}, nil
}

func (s *s3Session) statObject(ctx context.Context, a args) (*Result, error) {
	bucket, err := s.bucket(a)
	if err != nil {
		return errResult("%v", err), nil
	}
	key := strings.TrimLeft(a.str("key"), "/")
	if key == "" {
		return errResult("key is required"), nil
	}
	res, err := s.request(ctx, "HEAD", objectPath(bucket, key), nil, nil)
	if err != nil {
		return errResult("%v", err), nil
	}
	res.Body.Close()
	if res.StatusCode == 404 {
		return errResult("object %s not found", key), nil
	}
	if res.StatusCode >= 300 {
		return errResult("stat failed (%d)", res.StatusCode), nil
	}
	j, _ := json.MarshalIndent(map[string]any{"key": key, "contentLength": res.Header.Get("Content-Length"), "contentType": res.Header.Get("Content-Type"), "lastModified": res.Header.Get("Last-Modified"), "etag": res.Header.Get("ETag")}, "", "  ")
	return &Result{Text: string(j)}, nil
}

func (s *s3Session) putObject(ctx context.Context, a args) (*Result, error) {
	bucket, err := s.bucket(a)
	if err != nil {
		return errResult("%v", err), nil
	}
	key := strings.TrimLeft(a.str("key"), "/")
	if key == "" {
		return errResult("key is required"), nil
	}
	ct := a.str("contentType")
	if ct == "" {
		ct = "text/plain; charset=utf-8"
	}
	if _, err := s.do(ctx, "PUT", objectPath(bucket, key), nil, []byte(a.str("content")), nil, withHeader("Content-Type", ct)); err != nil {
		return errResult("%v", err), nil
	}
	return &Result{Text: fmt.Sprintf("wrote %s/%s", bucket, key)}, nil
}

func (s *s3Session) deleteObject(ctx context.Context, a args) (*Result, error) {
	bucket, err := s.bucket(a)
	if err != nil {
		return errResult("%v", err), nil
	}
	key := strings.TrimLeft(a.str("key"), "/")
	if key == "" {
		return errResult("key is required"), nil
	}
	if _, err := s.do(ctx, "DELETE", objectPath(bucket, key), nil, nil, nil); err != nil {
		return errResult("%v", err), nil
	}
	return &Result{Text: fmt.Sprintf("deleted %s/%s", bucket, key)}, nil
}

type reqOpt func(*http.Request)

func withHeader(k, v string) reqOpt { return func(r *http.Request) { r.Header.Set(k, v) } }

// do sends a signed request and returns the (bounded) body, mapping S3 error
// XML to a readable message.
func (s *s3Session) do(ctx context.Context, method, path string, query url.Values, body []byte, maxBytes *int, opts ...reqOpt) ([]byte, error) {
	res, err := s.request(ctx, method, path, query, body, opts...)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	limit := int64(MaxOutput)
	if maxBytes != nil {
		limit = int64(*maxBytes)
	}
	data, _ := io.ReadAll(io.LimitReader(res.Body, limit))
	if res.StatusCode >= 300 {
		return nil, s3Error(res.StatusCode, data)
	}
	return data, nil
}

func (s *s3Session) request(ctx context.Context, method, path string, query url.Values, body []byte, opts ...reqOpt) (*http.Response, error) {
	u := s.endpoint + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Exorails-Connector/1")
	for _, o := range opts {
		o(req)
	}
	s.sign(req, body)
	return s.http.Do(req)
}

// sign applies AWS Signature Version 4 for the s3 service.
func (s *s3Session) sign(req *http.Request, body []byte) {
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	payloadHash := hexSHA256(body)

	req.Header.Set("Host", s.host)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	if s.creds.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", s.creds.SessionToken)
	}

	// Signed headers: host, x-amz-*.
	var signed []string
	headerMap := map[string]string{"host": s.host}
	for k, v := range req.Header {
		lk := strings.ToLower(k)
		if lk == "x-amz-date" || lk == "x-amz-content-sha256" || lk == "x-amz-security-token" || lk == "content-type" {
			headerMap[lk] = strings.TrimSpace(v[0])
		}
	}
	for k := range headerMap {
		signed = append(signed, k)
	}
	sort.Strings(signed)
	var canonHeaders strings.Builder
	for _, k := range signed {
		canonHeaders.WriteString(k + ":" + headerMap[k] + "\n")
	}
	signedHeaders := strings.Join(signed, ";")

	canonicalURI := s3URIEncode(req.URL.EscapedPath(), false)
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalQuery := canonicalQueryString(req.URL.Query())
	canonicalRequest := strings.Join([]string{req.Method, canonicalURI, canonicalQuery, canonHeaders.String(), signedHeaders, payloadHash}, "\n")

	scope := strings.Join([]string{dateStamp, s.region, "s3", "aws4_request"}, "/")
	stringToSign := strings.Join([]string{"AWS4-HMAC-SHA256", amzDate, scope, hexSHA256([]byte(canonicalRequest))}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+s.creds.SecretAccessKey), dateStamp)
	kRegion := hmacSHA256(kDate, s.region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", s.creds.AccessKeyID, scope, signedHeaders, signature))
}

func canonicalQueryString(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vals := append([]string(nil), q[k]...)
		sort.Strings(vals)
		for _, v := range vals {
			parts = append(parts, s3URIEncode(k, true)+"="+s3URIEncode(v, true))
		}
	}
	return strings.Join(parts, "&")
}

// s3URIEncode encodes per AWS rules; encodeSlash false keeps "/" in paths.
func s3URIEncode(s string, encodeSlash bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~':
			b.WriteByte(c)
		case c == '/' && !encodeSlash:
			b.WriteByte(c)
		default:
			b.WriteString(fmt.Sprintf("%%%02X", c))
		}
	}
	return b.String()
}

func hexSHA256(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func s3Error(status int, body []byte) error {
	var e struct {
		Code    string
		Message string
	}
	_ = xml.Unmarshal(body, &e)
	switch {
	case e.Code == "AccessDenied" || e.Code == "InvalidAccessKeyId" || e.Code == "SignatureDoesNotMatch":
		return errors.New("authentication failed (" + e.Code + ")")
	case e.Code == "NoSuchBucket":
		return errors.New("bucket not found")
	case e.Code == "NoSuchKey":
		return errors.New("object not found")
	case e.Code != "":
		return errors.New(e.Code + ": " + e.Message)
	}
	return fmt.Errorf("request failed (%d)", status)
}

func looksTextual(b []byte) bool {
	if len(b) == 0 {
		return true
	}
	n := len(b)
	if n > 8192 {
		n = 8192
	}
	ct := http.DetectContentType(b[:n])
	if strings.HasPrefix(ct, "text/") || strings.Contains(ct, "json") || strings.Contains(ct, "xml") || strings.Contains(ct, "javascript") || strings.Contains(ct, "csv") {
		return true
	}
	for _, c := range b[:n] {
		if c == 0 {
			return false
		}
	}
	return true
}
