package connectors

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/netguard"
)

// docCreds are the keys of X's "Creating a signature" page.
var docCreds = oauth1Creds{
	ConsumerKey:    "xvz1evFS4wEEPTGEFPHBog",
	ConsumerSecret: "kAcSOqF21Fu85e7zjz7ZN2U4ZRhfV3WpwPAoE3Z7kBw",
	Token:          "370773112-GmHxMAgYyLbNEtIKZeRNFsMKPR9EyMZeS9weJAEb",
	TokenSecret:    "LswwdoUaIvS8ltyTt5jkRh4J50vUPVVHtR2YPi5kE",
}

func TestOAuth1DocumentedSignature(t *testing.T) {
	form := url.Values{"status": {"Hello Ladies + Gentlemen, a signed OAuth request!"}}
	const nonce, ts = "kYjzVBB8Y0ZFabxSWbWovY3uYSQ2pTgmZeNu2VS4cg", 1318622958
	// The classic example (api.twitter.com) and the one docs.x.com shows
	// today with the api.x.com host: same request, so a different base
	// string and signature.
	for _, c := range []struct{ host, sig string }{
		{"api.twitter.com", "hCtSmYh+iHYCEqBWrE7C7hYmtUk="},
		{"api.x.com", "Ls93hJiZbQ3akF3HF3x1Bz8/zU4="},
	} {
		u, _ := url.Parse("https://" + c.host + "/1.1/statuses/update.json?include_entities=true")
		params := url.Values{"oauth_consumer_key": {docCreds.ConsumerKey}, "oauth_nonce": {nonce}, "oauth_signature_method": {"HMAC-SHA1"}, "oauth_timestamp": {"1318622958"}, "oauth_token": {docCreds.Token}, "oauth_version": {"1.0"}}
		params.Set("include_entities", "true")
		params.Set("status", form.Get("status"))
		base := oauth1BaseString("post", u, params)
		if c.host == "api.x.com" {
			const want = "POST&https%3A%2F%2Fapi.x.com%2F1.1%2Fstatuses%2Fupdate.json&include_entities%3Dtrue%26oauth_consumer_key%3Dxvz1evFS4wEEPTGEFPHBog%26oauth_nonce%3DkYjzVBB8Y0ZFabxSWbWovY3uYSQ2pTgmZeNu2VS4cg%26oauth_signature_method%3DHMAC-SHA1%26oauth_timestamp%3D1318622958%26oauth_token%3D370773112-GmHxMAgYyLbNEtIKZeRNFsMKPR9EyMZeS9weJAEb%26oauth_version%3D1.0%26status%3DHello%2520Ladies%2520%252B%2520Gentlemen%252C%2520a%2520signed%2520OAuth%2520request%2521"
			if base != want {
				t.Fatalf("base string:\n%s\nwant\n%s", base, want)
			}
		}
		if got := oauth1Signature(docCreds, base); got != c.sig {
			t.Fatalf("%s signature %s, want %s", c.host, got, c.sig)
		}
		h := oauth1Authorization(docCreds, http.MethodPost, u, form, nonce, ts)
		want := `oauth_signature="` + oauth1Escape(c.sig) + `"`
		if !strings.HasPrefix(h, "OAuth ") || !strings.Contains(h, want) || !strings.Contains(h, `oauth_consumer_key="xvz1evFS4wEEPTGEFPHBog"`) || !strings.Contains(h, `oauth_timestamp="1318622958"`) || !strings.Contains(h, `oauth_version="1.0"`) {
			t.Fatalf("header: %s", h)
		}
	}
}

func TestOAuth1Escape(t *testing.T) {
	// X's "Percent encoding parameters" examples, and RFC 3986's
	// unreserved set.
	for in, want := range map[string]string{
		"Ladies + Gentlemen":  "Ladies%20%2B%20Gentlemen",
		"An encoded string!":  "An%20encoded%20string%21",
		"Dogs, Cats & Mice":   "Dogs%2C%20Cats%20%26%20Mice",
		"☃":                   "%E2%98%83",
		"AZaz09-._~":          "AZaz09-._~",
		"!*'();:@&=+$,/?#[]%": "%21%2A%27%28%29%3B%3A%40%26%3D%2B%24%2C%2F%3F%23%5B%5D%25",
	} {
		if got := oauth1Escape(in); got != want {
			t.Errorf("escape(%q) = %s, want %s", in, got, want)
		}
	}
	// The query sent is the one signed: sorted, %20 for a space.
	if q := oauth1Query(url.Values{"q": {"a b+c"}, "b": {"2", "1"}}); q != "b=1&b=2&q=a%20b%2Bc" {
		t.Fatalf("query: %s", q)
	}
	u, _ := url.Parse("HTTPS://API.X.com:443/2/users/me?x=1")
	if got := oauth1BaseURL(u); got != "https://api.x.com/2/users/me" {
		t.Fatalf("base url: %s", got)
	}
	u, _ = url.Parse("http://127.0.0.1:8080/a")
	if got := oauth1BaseURL(u); got != "http://127.0.0.1:8080/a" {
		t.Fatalf("base url with port: %s", got)
	}
}

// oauth1Check verifies a request's OAuth 1.0a signature the way X does:
// from what arrived (method, host, path, query, a form body), with the
// secrets it knows.
func oauth1Check(r *http.Request, c oauth1Creds) error {
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, "OAuth ") {
		return errors.New("no OAuth header")
	}
	got := map[string]string{}
	for _, part := range strings.Split(strings.TrimPrefix(h, "OAuth "), ", ") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			return errors.New("bad header part " + part)
		}
		uv, err := url.PathUnescape(strings.Trim(v, `"`))
		if err != nil {
			return err
		}
		got[k] = uv
	}
	if got["oauth_consumer_key"] != c.ConsumerKey || got["oauth_token"] != c.Token || got["oauth_signature_method"] != "HMAC-SHA1" || got["oauth_nonce"] == "" {
		return errors.New("wrong oauth parameters")
	}
	params := url.Values{}
	for k, vs := range r.URL.Query() {
		params[k] = vs
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		b, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(strings.NewReader(string(b)))
		form, _ := url.ParseQuery(string(b))
		for k, vs := range form {
			params[k] = append(params[k], vs...)
		}
	}
	for k, v := range got {
		if k != "oauth_signature" {
			params.Set(k, v)
		}
	}
	u := &url.URL{Scheme: "http", Host: r.Host, Path: r.URL.Path, RawPath: r.URL.RawPath}
	if want := oauth1Signature(c, oauth1BaseString(r.Method, u, params)); want != got["oauth_signature"] {
		return errors.New("signature mismatch")
	}
	return nil
}

func TestOAuth1ClientSignsWhatItSends(t *testing.T) {
	creds := oauth1Creds{ConsumerKey: "ck-test-key-123", ConsumerSecret: "cs-secret-456789", Token: "42-tokentokentoken", TokenSecret: "ts-secret-abcdef"}
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			if user, pw, _ := r.BasicAuth(); user != creds.ConsumerKey || pw != creds.ConsumerSecret {
				w.WriteHeader(403)
				return
			}
			_, _ = w.Write([]byte(`{"token_type":"bearer","access_token":"AAAA%2Fapp"}`))
			return
		}
		if r.Header.Get("Authorization") == "Bearer AAAA%2Fapp" {
			seen = append(seen, "app "+r.URL.Path)
			_, _ = w.Write([]byte(`{}`))
			return
		}
		if err := oauth1Check(r, creds); err != nil {
			seen = append(seen, "bad: "+err.Error())
			w.WriteHeader(401)
			return
		}
		b, _ := io.ReadAll(r.Body)
		seen = append(seen, r.Method+" "+r.URL.RawQuery+" "+string(b))
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	c, err := newOAuth1Client(&netguard.Guard{AllowPrivate: true}, srv.URL, creds, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	q := url.Values{"query": {"from:jack lang:fr \"hello world\" (a OR b) -is:retweet"}, "ids": {"1,2"}, "emoji": {"☃+"}}
	for _, r := range []oauth1Request{
		{Method: http.MethodGet, Path: "/2/tweets/search/recent", Query: q},
		{Method: http.MethodPost, Path: "/2/tweets", JSON: map[string]string{"text": "a b"}},
		{Method: http.MethodPost, Path: "/1.1/x.json", Query: url.Values{"a": {"1"}}, Form: url.Values{"status": {"Hello Ladies + Gentlemen!"}}},
		{Method: http.MethodPut, Path: "/12/accounts/abc/campaigns/c1", Query: url.Values{"entity_status": {"PAUSED"}, "name": {"Été 2026"}}},
		{Method: http.MethodGet, Path: "/2/trends/by/woeid/1", App: true},
	} {
		res, err := c.do(ctx, r)
		if err != nil || res.Status != 200 {
			t.Fatalf("%s %s: %v %+v %v", r.Method, r.Path, err, res, seen)
		}
	}
	if len(seen) != 5 || strings.Contains(strings.Join(seen, "\n"), "bad:") {
		t.Fatalf("server saw:\n%s", strings.Join(seen, "\n"))
	}
	if !strings.Contains(seen[0], "query=from%3Ajack%20lang%3Afr%20%22hello%20world%22") || !strings.Contains(seen[1], `{"text":"a b"}`) || !strings.Contains(seen[2], "status=Hello%20Ladies%20%2B%20Gentlemen%21") || seen[4] != "app /2/trends/by/woeid/1" {
		t.Fatalf("requests:\n%s", strings.Join(seen, "\n"))
	}
	// A path that leaves the host, or a URL, never goes out.
	for _, p := range []string{"//evil.example/x", "https://evil.example/x", "x"} {
		if _, err := c.do(ctx, oauth1Request{Method: http.MethodGet, Path: p}); err == nil {
			t.Fatalf("path %q was sent", p)
		}
	}
	if s := c.scrub("key ck-test-key-123 secret ts-secret-abcdef bearer AAAA%2Fapp"); strings.Contains(s, "ck-test") || strings.Contains(s, "ts-secret") || strings.Contains(s, "AAAA%2Fapp") {
		t.Fatalf("scrub: %s", s)
	}
}
