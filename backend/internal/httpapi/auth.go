package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/pquerna/otp"

	"github.com/Exorails/exorails/backend/internal/auth"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/service"
)

// userView is the public shape of a user.
func userView(u *model.User) fiber.Map {
	return fiber.Map{
		"id": u.ID, "email": u.Email, "name": u.Name, "emailVerified": u.EmailVerifiedAt != nil,
		"isStaff": u.IsStaff, "totpEnabled": u.TOTPEnabledAt != nil, "locale": u.Locale, "createdAt": u.CreatedAt,
	}
}

// signIn starts a session and writes the cookie.
func (a *API) signIn(c fiber.Ctx, u *model.User, totpVerified bool) (fiber.Map, error) {
	token, sess, err := a.svc.StartSession(ctxOf(c), u, nil, ip(c), ua(c), totpVerified)
	if err != nil {
		return nil, err
	}
	a.setSessionCookie(c, token)
	return fiber.Map{"user": userView(u), "session": fiber.Map{"totpVerified": sess.TOTPVerifiedAt != nil, "needsTotp": u.TOTPEnabledAt != nil && !totpVerified}}, nil
}

func (a *API) register(c fiber.Ctx) error {
	var in struct{ Email, Name, Password, Company string }
	if err := parse(c, &in); err != nil {
		return err
	}
	u, err := a.svc.Register(ctxOf(c), in.Email, in.Name, in.Password, in.Company)
	if err != nil {
		return handle(c, err)
	}
	out, err := a.signIn(c, u, false)
	if err != nil {
		return handle(c, err)
	}
	return c.Status(201).JSON(out)
}

func (a *API) login(c fiber.Ctx) error {
	var in struct{ Email, Password string }
	if err := parse(c, &in); err != nil {
		return err
	}
	u, err := a.svc.Login(ctxOf(c), in.Email, in.Password)
	if err != nil {
		return handle(c, err)
	}
	out, err := a.signIn(c, u, false)
	if err != nil {
		return handle(c, err)
	}
	return ok(c, out)
}

func (a *API) logout(c fiber.Ctx) error {
	if s := currentSession(c); s != nil {
		_ = a.st.DeleteSession(ctxOf(c), s.ID)
	}
	a.clearSessionCookie(c)
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) magicRequest(c fiber.Ctx) error {
	var in struct{ Email string }
	if err := parse(c, &in); err != nil {
		return err
	}
	if err := a.svc.RequestMagicLink(ctxOf(c), in.Email); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) magicConsume(c fiber.Ctx) error {
	var in struct{ Token string }
	if err := parse(c, &in); err != nil {
		return err
	}
	u, err := a.svc.ConsumeMagicLink(ctxOf(c), in.Token)
	if err != nil {
		return handle(c, err)
	}
	out, err := a.signIn(c, u, false)
	if err != nil {
		return handle(c, err)
	}
	return ok(c, out)
}

func (a *API) verifyEmail(c fiber.Ctx) error {
	var in struct{ Token string }
	if err := parse(c, &in); err != nil {
		return err
	}
	u, err := a.svc.ConsumeVerification(ctxOf(c), in.Token)
	if err != nil {
		return handle(c, err)
	}
	if currentUser(c) == nil {
		out, err := a.signIn(c, u, false)
		if err != nil {
			return handle(c, err)
		}
		return ok(c, out)
	}
	return ok(c, fiber.Map{"user": userView(u)})
}

func (a *API) verifyResend(c fiber.Ctx) error {
	u := currentUser(c)
	if u.EmailVerifiedAt != nil {
		return ok(c, fiber.Map{"ok": true, "alreadyVerified": true})
	}
	if err := a.svc.SendVerification(ctxOf(c), u); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) resetRequest(c fiber.Ctx) error {
	var in struct{ Email string }
	if err := parse(c, &in); err != nil {
		return err
	}
	if err := a.svc.RequestPasswordReset(ctxOf(c), in.Email); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) resetConsume(c fiber.Ctx) error {
	var in struct{ Token, Password string }
	if err := parse(c, &in); err != nil {
		return err
	}
	u, err := a.svc.ConsumePasswordReset(ctxOf(c), in.Token, in.Password)
	if err != nil {
		return handle(c, err)
	}
	out, err := a.signIn(c, u, false)
	if err != nil {
		return handle(c, err)
	}
	return ok(c, out)
}

// ---- Social login ----

type socialState struct {
	Next   string `json:"next"`
	UserID string `json:"userId,omitempty"` // linking an identity to a signed-in user
	Secret string `json:"secret,omitempty"` // OAuth 1.0a request-token secret
}

func (a *API) provider(name string) auth.Social {
	// A nil interface is what "not configured" means to the handlers, and a
	// typed nil pointer in an interface is not nil — hence the explicit nils.
	switch name {
	case "github":
		if a.github == nil {
			return nil
		}
		return a.github
	case "x":
		if a.x == nil {
			return nil
		}
		return a.x
	case "microsoft":
		if a.microsoft == nil {
			return nil
		}
		return a.microsoft
	case "oidc":
		if a.oidc == nil {
			return nil
		}
		return a.oidc
	default:
		if a.google == nil {
			return nil
		}
		return a.google
	}
}

func (a *API) socialStart(name string) fiber.Handler {
	return func(c fiber.Ctx) error {
		p := a.provider(name)
		if p == nil {
			return fail(c, 503, "provider_unavailable", providerLabel(name)+" sign-in is not configured yet.")
		}
		att, err := p.Start(ctxOf(c), ids.NewOpaque())
		if err != nil {
			slog.Warn("social: start", "provider", name, "err", err)
			return a.loginRedirect(c, "We could not reach "+providerLabel(name)+". Try again in a moment.")
		}
		st := socialState{Next: safeNext(c.Query("next")), Secret: att.Secret}
		if u := currentUser(c); u != nil {
			st.UserID = u.ID
		}
		b, _ := json.Marshal(st)
		if a.rdb != nil {
			a.rdb.Set(ctxOf(c), "oauthstate:"+att.Key, b, 10*time.Minute)
		}
		return c.Redirect().Status(302).To(att.RedirectURL)
	}
}

// providerLabel is how a provider is named to the person signing in.
func providerLabel(name string) string {
	switch name {
	case "github":
		return "GitHub"
	case "google":
		return "Google Workspace"
	case "microsoft":
		return "Microsoft"
	case "oidc":
		return "SSO"
	case "x":
		return "X"
	}
	return name
}

func safeNext(n string) string {
	if n == "" || !strings.HasPrefix(n, "/") || strings.HasPrefix(n, "//") {
		return "/"
	}
	return n
}

func (a *API) socialCallback(name string) fiber.Handler {
	return func(c fiber.Ctx) error {
		p := a.provider(name)
		if p == nil {
			return fail(c, 503, "provider_unavailable", "Provider not configured.")
		}
		// OAuth 2 comes back under the state we sent; OAuth 1.0a has no such
		// parameter and comes back under its request token.
		cb := auth.Callback{Code: c.Query("code"), Token: c.Query("oauth_token"), Verifier: c.Query("oauth_verifier")}
		key := c.Query("state")
		if key == "" {
			key = cb.Token
		}
		var st socialState
		if a.rdb != nil {
			b, err := a.rdb.GetDel(ctxOf(c), "oauthstate:"+key).Bytes()
			if err != nil {
				return a.loginRedirect(c, "The sign-in link expired. Try again.")
			}
			_ = json.Unmarshal(b, &st)
		}
		cb.Secret = st.Secret
		if c.Query("denied") != "" {
			return a.loginRedirect(c, "Sign-in was cancelled.")
		}
		if cb.Code == "" && cb.Verifier == "" {
			return a.loginRedirect(c, "Sign-in was cancelled.")
		}
		prof, err := p.Finish(ctxOf(c), cb)
		if err != nil {
			slog.Warn("social: finish", "provider", name, "err", err)
			return a.loginRedirect(c, "We could not confirm your "+providerLabel(name)+" account.")
		}
		ctx := ctxOf(c)
		if st.UserID != "" {
			if err := a.st.CreateIdentity(ctx, st.UserID, prof.Provider, prof.UID, &prof.Email); err != nil {
				return a.appRedirect(c, "/settings?error="+url.QueryEscape("This "+providerLabel(name)+" account is already linked elsewhere."))
			}
			return a.appRedirect(c, "/settings?linked="+name)
		}
		u, _, err := a.svc.SocialLogin(ctx, prof)
		if err != nil {
			msg := "Sign-in failed."
			if se, ok := service.AsError(err); ok {
				msg = se.Message
			}
			return a.loginRedirect(c, msg)
		}
		token, _, err := a.svc.StartSession(ctx, u, prof, ip(c), ua(c), false)
		if err != nil {
			return handle(c, err)
		}
		a.setSessionCookie(c, token)
		if u.TOTPEnabledAt != nil {
			return a.appRedirect(c, "/login/totp?next="+url.QueryEscape(safeNext(st.Next)))
		}
		return a.appRedirect(c, safeNext(st.Next))
	}
}

func (a *API) appRedirect(c fiber.Ctx, path string) error {
	return c.Redirect().Status(302).To(a.cfg.PublicAppURL + path)
}

func (a *API) loginRedirect(c fiber.Ctx, msg string) error {
	return a.appRedirect(c, "/login?error="+url.QueryEscape(msg))
}

// ---- TOTP and sudo ----

func (a *API) totpEnroll(c fiber.Ctx) error {
	u := currentUser(c)
	secret, otpauth, err := a.svc.TOTPEnroll(ctxOf(c), u)
	if err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"secret": secret, "otpauthUrl": otpauth, "qr": totpQR(otpauth)})
}

// totpQR renders the otpauth URL as a PNG data URL for the enrolment screen
// (scanning beats typing a 32-character key).
func totpQR(otpauth string) string {
	key, err := otp.NewKeyFromURL(otpauth)
	if err != nil {
		return ""
	}
	img, err := key.Image(220, 220)
	if err != nil {
		return ""
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func (a *API) totpConfirm(c fiber.Ctx) error {
	var in struct{ Code string }
	if err := parse(c, &in); err != nil {
		return err
	}
	u, err := a.st.UserByID(ctxOf(c), currentUser(c).ID)
	if err != nil {
		return handle(c, err)
	}
	if err := a.svc.TOTPConfirm(ctxOf(c), u, in.Code); err != nil {
		return handle(c, err)
	}
	if s := currentSession(c); s != nil {
		_ = a.st.MarkSessionTOTP(ctxOf(c), s.ID)
	}
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) totpVerify(c fiber.Ctx) error {
	var in struct{ Code string }
	if err := parse(c, &in); err != nil {
		return err
	}
	u := currentUser(c)
	if u.TOTPEnabledAt == nil || !a.svc.TOTPCheck(u, in.Code) {
		return failField(c, "code", "That code is not valid. Try the next one.")
	}
	if s := currentSession(c); s != nil {
		_ = a.st.MarkSessionTOTP(ctxOf(c), s.ID)
		_ = a.st.SetSessionSudo(ctxOf(c), s.ID, time.Now().Add(service.SudoTTL))
	}
	return ok(c, fiber.Map{"ok": true})
}

func (a *API) totpDisable(c fiber.Ctx) error {
	if err := a.svc.TOTPDisable(ctxOf(c), currentUser(c)); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"ok": true})
}

// sudo re-authenticates with the password or a TOTP code for 15 minutes.
func (a *API) sudo(c fiber.Ctx) error {
	var in struct{ Password, Code string }
	if err := parse(c, &in); err != nil {
		return err
	}
	u := currentUser(c)
	okAuth := false
	if in.Code != "" && u.TOTPEnabledAt != nil {
		okAuth = a.svc.TOTPCheck(u, in.Code)
	} else if in.Password != "" && u.PasswordHash != nil {
		okAuth = auth.VerifyPassword(*u.PasswordHash, in.Password)
	}
	if !okAuth {
		return fail(c, 401, "invalid_credentials", "That did not match.")
	}
	s := currentSession(c)
	if s == nil {
		return fail(c, 403, "session_required", "A browser session is required.")
	}
	until := time.Now().Add(service.SudoTTL)
	if err := a.st.SetSessionSudo(ctxOf(c), s.ID, until); err != nil {
		return handle(c, err)
	}
	return ok(c, fiber.Map{"sudoUntil": until})
}
