package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/github"
	"golang.org/x/oauth2/google"
)

// SocialProfile is what a social provider tells us about the user.
type SocialProfile struct {
	Provider string
	UID      string
	Email    string
	Verified bool
	Name     string
	// Domain is the Google Workspace domain (hd claim), when any.
	Domain string
	// Orgs lists the GitHub organizations the user belongs to.
	Orgs []string
}

// Attempt is a sign-in in flight: where to send the visitor, the key the
// callback will come back under, and anything the provider needs kept until
// then. OAuth 2 carries our own state through; OAuth 1.0a mints a request
// token first and identifies the attempt by it.
type Attempt struct {
	RedirectURL string
	Key         string
	Secret      string // OAuth 1.0a request-token secret; empty for OAuth 2
}

// Callback is what came back, from the query and from our own store.
type Callback struct {
	Code     string // OAuth 2 authorization code
	Verifier string // OAuth 1.0a verifier
	Token    string // OAuth 1.0a request token
	Secret   string // OAuth 1.0a request-token secret we kept
}

// Social is one sign-in provider. The handlers own the session, the identity
// and the redirects; a provider owns only the trip to the provider and back.
type Social interface {
	ID() string
	Start(ctx context.Context, state string) (*Attempt, error)
	Finish(ctx context.Context, cb Callback) (*SocialProfile, error)
}

// Provider wraps an OAuth2 config for GitHub, Google or Microsoft.
type Provider struct {
	Name    string
	cfg     *oauth2.Config
	profile func(ctx context.Context, c *http.Client) (*SocialProfile, error)
}

func (p *Provider) ID() string { return p.Name }

// Start sends the visitor straight to the provider: OAuth 2 needs no
// round trip of ours first, and state is the key.
func (p *Provider) Start(_ context.Context, state string) (*Attempt, error) {
	return &Attempt{RedirectURL: p.AuthURL(state), Key: state}, nil
}

// Finish trades the authorization code for the profile.
func (p *Provider) Finish(ctx context.Context, cb Callback) (*SocialProfile, error) {
	return p.Exchange(ctx, cb.Code)
}

// NewGitHub builds the GitHub provider. read:org lets enforced SSO check
// organization membership.
func NewGitHub(clientID, secret, redirectURL string) *Provider {
	return &Provider{Name: "github", cfg: &oauth2.Config{ClientID: clientID, ClientSecret: secret, RedirectURL: redirectURL, Endpoint: github.Endpoint, Scopes: []string{"read:user", "user:email", "read:org"}}}
}

// NewGoogle builds the Google provider.
func NewGoogle(clientID, secret, redirectURL string) *Provider {
	return &Provider{Name: "google", cfg: &oauth2.Config{ClientID: clientID, ClientSecret: secret, RedirectURL: redirectURL, Endpoint: google.Endpoint, Scopes: []string{"openid", "email", "profile"}}}
}

// NewMicrosoft builds the Microsoft provider: any work or school account
// (Entra ID) through the common endpoint, identity from the OIDC userinfo.
func NewMicrosoft(clientID, secret, redirectURL string) *Provider {
	ep := oauth2.Endpoint{AuthURL: "https://login.microsoftonline.com/common/oauth2/v2.0/authorize", TokenURL: "https://login.microsoftonline.com/common/oauth2/v2.0/token"}
	return &Provider{Name: "microsoft", cfg: &oauth2.Config{ClientID: clientID, ClientSecret: secret, RedirectURL: redirectURL, Endpoint: ep, Scopes: []string{"openid", "email", "profile"}}, profile: microsoftProfile}
}

// AuthURL returns the redirect URL for a login attempt.
func (p *Provider) AuthURL(state string) string {
	return p.cfg.AuthCodeURL(state, oauth2.AccessTypeOnline)
}

// Exchange trades a code for the user's profile.
func (p *Provider) Exchange(ctx context.Context, code string) (*SocialProfile, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tok, err := p.cfg.Exchange(ctx, code)
	if err != nil {
		return nil, fmt.Errorf("%s: exchange: %w", p.Name, err)
	}
	client := p.cfg.Client(ctx, tok)
	if p.profile != nil {
		return p.profile(ctx, client)
	}
	switch p.Name {
	case "github":
		return githubProfile(ctx, client)
	case "google":
		return googleProfile(ctx, client)
	}
	return nil, errors.New("unknown provider")
}

func getJSON(ctx context.Context, c *http.Client, url string, out any) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	req.Header.Set("Accept", "application/json")
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode >= 300 {
		return fmt.Errorf("%s: %d", url, res.StatusCode)
	}
	return json.Unmarshal(body, out)
}

func githubProfile(ctx context.Context, c *http.Client) (*SocialProfile, error) {
	var u struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	if err := getJSON(ctx, c, "https://api.github.com/user", &u); err != nil {
		return nil, err
	}
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	_ = getJSON(ctx, c, "https://api.github.com/user/emails", &emails)
	prof := &SocialProfile{Provider: "github", UID: fmt.Sprint(u.ID), Name: u.Name, Email: u.Email}
	if prof.Name == "" {
		prof.Name = u.Login
	}
	for _, e := range emails {
		if e.Primary && e.Verified {
			prof.Email, prof.Verified = e.Email, true
			break
		}
	}
	if prof.Email == "" {
		for _, e := range emails {
			if e.Verified {
				prof.Email, prof.Verified = e.Email, true
				break
			}
		}
	}
	if prof.Email == "" {
		return nil, errors.New("github: no verified email on the account")
	}
	var orgs []struct {
		Login string `json:"login"`
	}
	if err := getJSON(ctx, c, "https://api.github.com/user/orgs?per_page=100", &orgs); err == nil {
		for _, o := range orgs {
			prof.Orgs = append(prof.Orgs, o.Login)
		}
	}
	return prof, nil
}

// microsoftProfile reads the OIDC userinfo of a Microsoft account. Entra
// verifies the addresses it issues; the domain is what the SSO policy and
// the self-join rule look at.
func microsoftProfile(ctx context.Context, c *http.Client) (*SocialProfile, error) {
	var u struct {
		Sub   string `json:"sub"`
		Email string `json:"email"`
		Name  string `json:"name"`
	}
	if err := getJSON(ctx, c, "https://graph.microsoft.com/oidc/userinfo", &u); err != nil {
		return nil, err
	}
	if u.Email == "" {
		return nil, errors.New("microsoft: no email in profile")
	}
	domain := ""
	if i := strings.LastIndex(u.Email, "@"); i > 0 {
		domain = strings.ToLower(u.Email[i+1:])
	}
	return &SocialProfile{Provider: "microsoft", UID: u.Sub, Email: u.Email, Verified: true, Name: u.Name, Domain: domain}, nil
}

func googleProfile(ctx context.Context, c *http.Client) (*SocialProfile, error) {
	var u struct {
		Sub           string `json:"sub"`
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		Name          string `json:"name"`
		HD            string `json:"hd"`
	}
	if err := getJSON(ctx, c, "https://openidconnect.googleapis.com/v1/userinfo", &u); err != nil {
		return nil, err
	}
	if u.Email == "" {
		return nil, errors.New("google: no email in profile")
	}
	return &SocialProfile{Provider: "google", UID: u.Sub, Email: u.Email, Verified: u.EmailVerified, Name: u.Name, Domain: u.HD}, nil
}
