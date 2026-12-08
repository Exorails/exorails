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
)

// X signs people in with their X account.
//
// OAuth 2 with PKCE, which X requires even of a confidential client. An
// account here is anchored on an email address — it receives the sign-in
// links, the invitations and the receipts — and X returns one only when the
// users.email scope was granted and confirmed_email is asked for by name.
// That scope exists on the app only if "Request email from users" is on in
// the X developer portal.
type X struct {
	cfg  *oauth2.Config
	http *http.Client
}

const (
	xAuthorizeURL = "https://x.com/i/oauth2/authorize"
	xTokenURL     = "https://api.x.com/2/oauth2/token"
	xMeURL        = "https://api.x.com/2/users/me?user.fields=confirmed_email"
)

// NewX builds the X provider from the app's OAuth 2 client credentials.
func NewX(clientID, clientSecret, redirectURL string) *X {
	return &X{
		cfg: &oauth2.Config{
			ClientID:     clientID,
			ClientSecret: clientSecret,
			RedirectURL:  redirectURL,
			Endpoint: oauth2.Endpoint{
				AuthURL:   xAuthorizeURL,
				TokenURL:  xTokenURL,
				AuthStyle: oauth2.AuthStyleInHeader, // X wants Basic, not form fields
			},
			Scopes: []string{"users.read", "tweet.read", "users.email"},
		},
		http: &http.Client{Timeout: 15 * time.Second},
	}
}

func (x *X) ID() string { return "x" }

// Start sends the visitor to X. The PKCE verifier is what has to survive
// until the callback, so it rides in the attemptrather than in the URL.
func (x *X) Start(_ context.Context, state string) (*Attempt, error) {
	verifier := oauth2.GenerateVerifier()
	return &Attempt{
		RedirectURL: x.cfg.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier)),
		Key:         state,
		Secret:      verifier,
	}, nil
}

// Finish trades the code for a token and reads the profile.
func (x *X) Finish(ctx context.Context, cb Callback) (*SocialProfile, error) {
	if cb.Code == "" {
		return nil, errors.New("x: no authorization code")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, oauth2.HTTPClient, x.http)
	tok, err := x.cfg.Exchange(ctx, cb.Code, oauth2.VerifierOption(cb.Secret))
	if err != nil {
		return nil, fmt.Errorf("x: exchange: %w", err)
	}
	return x.profile(ctx, x.cfg.Client(ctx, tok))
}

func (x *X) profile(ctx context.Context, c *http.Client) (*SocialProfile, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, xMeURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("x: %w", err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode >= 300 {
		return nil, fmt.Errorf("x: users/me answered %d", res.StatusCode)
	}
	var out struct {
		Data struct {
			ID             string `json:"id"`
			Name           string `json:"name"`
			Username       string `json:"username"`
			ConfirmedEmail string `json:"confirmed_email"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("x: unreadable profile: %w", err)
	}
	u := out.Data
	if u.ID == "" {
		return nil, errors.New("x: no account id")
	}
	if u.ConfirmedEmail == "" {
		// Nothing can be created without an address to send to, and the
		// missing permission is the app's, not the person's — say so plainly
		// so the message is actionable by whoever reads the logs.
		return nil, errors.New("x: no email returned; the app needs the users.email scope and \"Request email from users\" enabled")
	}
	name := strings.TrimSpace(u.Name)
	if name == "" {
		name = u.Username
	}
	// X only ever returns an address it has confirmed itself.
	return &SocialProfile{Provider: "x", UID: u.ID, Email: u.ConfirmedEmail, Verified: true, Name: name}, nil
}
