package service

import (
	"context"
	"errors"
	"log/slog"
	"net/mail"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/auth"
	"github.com/Exorails/exorails/backend/internal/ids"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/store"
)

const (
	SessionTTL  = 30 * 24 * time.Hour
	MagicTTL    = 15 * time.Minute
	VerifyTTL   = 24 * time.Hour
	ResetTTL    = 15 * time.Minute
	InviteTTL   = 7 * 24 * time.Hour
	SudoTTL     = 15 * time.Minute
	SessionName = "exo_session"
)

// ValidEmail normalizes and validates an address.
func ValidEmail(s string) (string, bool) {
	s = strings.TrimSpace(strings.ToLower(s))
	if len(s) > 254 {
		return "", false
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s {
		return "", false
	}
	return s, true
}

// Attribution holds marketing attribution data captured from the first visit.
type Attribution struct {
	Source               string
	Medium               string
	Campaign             string
	Content              string
	Term                 string
	Twclid               string
	LandingPage          string
	Referrer             string
	AdvertisingConsent   bool
	AdvertisingConsentAt time.Time
	CapturedAt           time.Time
}

// Register creates a user with a password and their personal org, then
// sends the verification email.
func (s *Service) Register(ctx context.Context, email, name, password, company string) (*model.User, error) {
	return s.RegisterWithAttribution(ctx, email, name, password, company, nil, "", "")
}

// RegisterWithAttribution creates a user with attribution data.
func (s *Service) RegisterWithAttribution(ctx context.Context, email, name, password, company string, attr *Attribution, ip, ua string) (*model.User, error) {
	email, ok := ValidEmail(email)
	if !ok {
		return nil, FieldError("email", "Enter a valid email address.")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, FieldError("name", "Enter your name.")
	}
	if len(password) < 8 {
		return nil, FieldError("password", "Use 8 characters or more.")
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return nil, err
	}
	if _, err := s.Store.UserByEmail(ctx, email); err == nil {
		return nil, Fail(409, "email_taken", "An account with this email already exists. Log in instead.")
	}
	verified := false
	staff := s.IsStaffEmail(email)
	if s.Cfg.SelfHosted {
		if n, err := s.Store.CountUsers(ctx); err == nil && n == 0 {
			// First user on a fresh self-hosted instance becomes verified staff/admin.
			verified = true
			staff = true
		} else if s.Cfg.MailTransport == "log" {
			// Without an outbound mail provider configured, auto-verify new accounts.
			verified = true
		}
	}
	user, err := s.Store.CreateUser(ctx, email, name, &hash, verified, staff)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, Fail(409, "email_taken", "An account with this email already exists. Log in instead.")
		}
		return nil, err
	}
	// The account is the company's when a company is named: its environment
	// belongs to the team, not to the person who signed up.
	orgName, kind := name, "personal"
	if company = strings.TrimSpace(company); company != "" {
		orgName, kind = company, "team"
	}
	if _, err := s.Store.CreateOrg(ctx, orgName, kind, user.ID); err != nil {
		return nil, err
	}
	if attr != nil {
		_ = s.Store.SetUserAttribution(ctx, user.ID, attr.Source, attr.Medium, attr.Campaign, attr.Content, attr.Term, attr.Twclid, attr.LandingPage, attr.Referrer, attr.AdvertisingConsent, attr.AdvertisingConsentAt, attr.CapturedAt)
	}
	if !verified {
		_ = s.SendVerification(ctx, user)
	}
	s.notifySignup(user, "Email and password")

	return user, nil
}

// notifySignup tells staff that an account was created. It runs on its own
// so a new account never waits on it, and never fails because of it.
func (s *Service) notifySignup(user *model.User, how string) {
	if len(s.Cfg.StaffEmails) == 0 {
		return
	}
	name, email := user.Name, user.Email
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		for _, staff := range s.Cfg.StaffEmails {
			if err := s.Mailer.Send(ctx, mailer.SignupReceived(staff, name, email, how)); err != nil {
				slog.Warn("service: signup alert", "err", err)
			}
		}
	}()
}

// SendVerification emails a confirmation link.
func (s *Service) SendVerification(ctx context.Context, user *model.User) error {
	token := ids.NewOpaque()
	if err := s.Store.CreateEmailToken(ctx, &user.ID, user.Email, "verify", ids.Hash(token), VerifyTTL, nil); err != nil {
		return err
	}
	return s.Mailer.Send(ctx, mailer.VerifyEmail(user.Email, s.Cfg.PublicAppURL+"/verify?token="+token))
}

// Login checks a password.
func (s *Service) Login(ctx context.Context, email, password string) (*model.User, error) {
	email, ok := ValidEmail(email)
	if !ok {
		return nil, Fail(401, "invalid_credentials", "Email or password is incorrect.")
	}
	user, err := s.Store.UserByEmail(ctx, email)
	if err != nil || user.PasswordHash == nil || !auth.VerifyPassword(*user.PasswordHash, password) {
		return nil, Fail(401, "invalid_credentials", "Email or password is incorrect.")
	}
	if user.SuspendedAt != nil {
		return nil, Fail(403, "suspended", "This account is suspended. Contact support@exorails.net.")
	}
	if err := s.EnforceSSO(ctx, user, nil); err != nil {
		return nil, err
	}
	return s.promoteStaff(ctx, user), nil
}

// promoteStaff grants staff to bootstrap addresses on first sight.
func (s *Service) promoteStaff(ctx context.Context, user *model.User) *model.User {
	if !user.IsStaff && s.IsStaffEmail(user.Email) {
		if err := s.Store.SetUserStaff(ctx, user.ID, true); err == nil {
			user.IsStaff = true
		}
	}
	return user
}

// StartSession creates a session and returns the cookie value.
// StartSession opens a session. Every way in goes through here — password,
// magic link, social, a password reset, an email verification, a fresh
// registration — so the organizations' sign-in policy is applied here
// rather than at each door: two of them had been missed. prof carries the
// identity provider when the sign-in came from one, nil otherwise.
func (s *Service) StartSession(ctx context.Context, user *model.User, prof *auth.SocialProfile, ip, ua string, totpVerified bool) (string, *model.Session, error) {
	if err := s.EnforceSSO(ctx, user, prof); err != nil {
		return "", nil, err
	}
	token := ids.NewOpaque()
	sess, err := s.Store.CreateSession(ctx, ids.Hash(token), user.ID, SessionTTL, ip, ua, totpVerified)
	if err != nil {
		return "", nil, err
	}
	return token, sess, nil
}

// RequestMagicLink emails a sign-in link if the account exists. It never
// reveals whether it does.
func (s *Service) RequestMagicLink(ctx context.Context, email string) error {
	email, ok := ValidEmail(email)
	if !ok {
		return FieldError("email", "Enter a valid email address.")
	}
	user, err := s.Store.UserByEmail(ctx, email)
	if err != nil || user.SuspendedAt != nil {
		return nil
	}
	token := ids.NewOpaque()
	if err := s.Store.CreateEmailToken(ctx, &user.ID, user.Email, "magic", ids.Hash(token), MagicTTL, nil); err != nil {
		return err
	}
	return s.Mailer.Send(ctx, mailer.MagicLink(user.Email, s.Cfg.PublicAppURL+"/magic?token="+token))
}

// ConsumeMagicLink signs a user in from a link.
func (s *Service) ConsumeMagicLink(ctx context.Context, token string) (*model.User, error) {
	et, err := s.Store.ConsumeEmailToken(ctx, ids.Hash(token), "magic")
	if err != nil || et.UserID == nil {
		return nil, Fail(400, "invalid_link", "This link is invalid or has expired. Ask for a new one.")
	}
	user, err := s.Store.UserByID(ctx, *et.UserID)
	if err != nil {
		return nil, Fail(400, "invalid_link", "This link is invalid or has expired.")
	}
	if err := s.EnforceSSO(ctx, user, nil); err != nil {
		return nil, err
	}
	_ = s.Store.MarkEmailVerified(ctx, user.ID)
	return s.promoteStaff(ctx, user), nil
}

// ConsumeVerification confirms an email address.
func (s *Service) ConsumeVerification(ctx context.Context, token string) (*model.User, error) {
	et, err := s.Store.ConsumeEmailToken(ctx, ids.Hash(token), "verify")
	if err != nil || et.UserID == nil {
		return nil, Fail(400, "invalid_link", "This confirmation link is invalid or has expired.")
	}
	if err := s.Store.MarkEmailVerified(ctx, *et.UserID); err != nil {
		return nil, err
	}
	return s.Store.UserByID(ctx, *et.UserID)
}

// RequestPasswordReset emails a reset link (silently for unknown emails).
func (s *Service) RequestPasswordReset(ctx context.Context, email string) error {
	email, ok := ValidEmail(email)
	if !ok {
		return FieldError("email", "Enter a valid email address.")
	}
	user, err := s.Store.UserByEmail(ctx, email)
	if err != nil {
		return nil
	}
	token := ids.NewOpaque()
	if err := s.Store.CreateEmailToken(ctx, &user.ID, user.Email, "reset", ids.Hash(token), ResetTTL, nil); err != nil {
		return err
	}
	return s.Mailer.Send(ctx, mailer.ResetPassword(user.Email, s.Cfg.PublicAppURL+"/reset?token="+token))
}

// ConsumePasswordReset sets a new password from a reset link and revokes
// every other session.
func (s *Service) ConsumePasswordReset(ctx context.Context, token, password string) (*model.User, error) {
	if len(password) < 8 {
		return nil, FieldError("password", "Use 8 characters or more.")
	}
	et, err := s.Store.ConsumeEmailToken(ctx, ids.Hash(token), "reset")
	if err != nil || et.UserID == nil {
		return nil, Fail(400, "invalid_link", "This reset link is invalid or has expired.")
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return nil, err
	}
	if err := s.Store.SetUserPassword(ctx, *et.UserID, hash); err != nil {
		return nil, err
	}
	_ = s.Store.MarkEmailVerified(ctx, *et.UserID)
	_, _ = s.Store.DeleteUserSessions(ctx, *et.UserID, "")
	return s.Store.UserByID(ctx, *et.UserID)
}

// SocialLogin finds or creates the user behind a social profile. An
// identity left by a deleted account is forgotten, and the person signs in
// as anyone new would.
func (s *Service) SocialLogin(ctx context.Context, p *auth.SocialProfile) (*model.User, bool, error) {
	return s.SocialLoginWithAttribution(ctx, p, nil, "", "")
}

// SocialLoginWithAttribution handles social login with attribution data.
func (s *Service) SocialLoginWithAttribution(ctx context.Context, p *auth.SocialProfile, attr *Attribution, ip, ua string) (*model.User, bool, error) {
	ident, err := s.Store.IdentityByProvider(ctx, p.Provider, p.UID)
	if err == nil {
		if _, uerr := s.Store.UserByID(ctx, ident.UserID); errors.Is(uerr, store.ErrNotFound) {
			if err := s.Store.DeleteIdentity(ctx, ident.ID); err != nil {
				return nil, false, err
			}
			err = store.ErrNotFound
		}
	}
	if err == nil {
		user, err := s.Store.UserByID(ctx, ident.UserID)
		if err != nil {
			return nil, false, err
		}
		if user.SuspendedAt != nil {
			return nil, false, Fail(403, "suspended", "This account is suspended.")
		}
		if err := s.EnforceSSO(ctx, user, p); err != nil {
			return nil, false, err
		}
		return s.promoteStaff(ctx, user), false, nil
	}
	email, ok := ValidEmail(p.Email)
	if !ok {
		return nil, false, Fail(400, "no_email", "Your "+p.Provider+" account has no usable email address.")
	}
	if user, err := s.Store.UserByEmail(ctx, email); err == nil {
		if !p.Verified {
			return nil, false, Fail(403, "unverified", "Verify the email on your "+p.Provider+" account first.")
		}
		if err := s.EnforceSSO(ctx, user, p); err != nil {
			return nil, false, err
		}
		if err := s.Store.CreateIdentity(ctx, user.ID, p.Provider, p.UID, &email); err != nil {
			return nil, false, err
		}
		_ = s.Store.MarkEmailVerified(ctx, user.ID)
		return s.promoteStaff(ctx, user), false, nil
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = strings.Split(email, "@")[0]
	}
	verified := p.Verified
	staff := s.IsStaffEmail(email)
	if s.Cfg.SelfHosted {
		if n, err := s.Store.CountUsers(ctx); err == nil && n == 0 {
			verified = true
			staff = true
		} else if s.Cfg.MailTransport == "log" {
			verified = true
		}
	}
	user, err := s.Store.CreateUser(ctx, email, name, nil, verified, staff)
	if err != nil {
		return nil, false, err
	}
	if err := s.Store.CreateIdentity(ctx, user.ID, p.Provider, p.UID, &email); err != nil {
		return nil, false, err
	}
	if _, err := s.Store.CreateOrg(ctx, name, "personal", user.ID); err != nil {
		return nil, false, err
	}
	if attr != nil {
		_ = s.Store.SetUserAttribution(ctx, user.ID, attr.Source, attr.Medium, attr.Campaign, attr.Content, attr.Term, attr.Twclid, attr.LandingPage, attr.Referrer, attr.AdvertisingConsent, attr.AdvertisingConsentAt, attr.CapturedAt)
	}
	if !verified {
		_ = s.SendVerification(ctx, user)
	}
	s.notifySignup(user, p.Provider)

	return user, true, nil
}

// ---- TOTP ----

// TOTPEnroll generates a secret (stored encrypted, not yet enabled).
func (s *Service) TOTPEnroll(ctx context.Context, user *model.User) (secret, otpauth string, err error) {
	key, err := auth.NewTOTP(user.Email)
	if err != nil {
		return "", "", err
	}
	enc, err := s.Vault.SealSystem("totp:"+user.ID, []byte(key.Secret()))
	if err != nil {
		return "", "", err
	}
	if err := s.Store.SetUserTOTP(ctx, user.ID, enc, false); err != nil {
		return "", "", err
	}
	return key.Secret(), key.URL(), nil
}

// TOTPConfirm enables TOTP after a correct code.
func (s *Service) TOTPConfirm(ctx context.Context, user *model.User, code string) error {
	if !s.TOTPCheck(user, code) {
		return FieldError("code", "That code is not valid. Try the next one.")
	}
	return s.Store.SetUserTOTP(ctx, user.ID, user.TOTPSecretEnc, true)
}

// TOTPCheck validates a code against the user's secret.
func (s *Service) TOTPCheck(user *model.User, code string) bool {
	if len(user.TOTPSecretEnc) == 0 {
		return false
	}
	secret, err := s.Vault.OpenSystem("totp:"+user.ID, user.TOTPSecretEnc)
	if err != nil {
		return false
	}
	return auth.ValidateTOTP(strings.TrimSpace(code), string(secret))
}

// TOTPDisable removes the second factor.
func (s *Service) TOTPDisable(ctx context.Context, user *model.User) error {
	if user.IsStaff {
		return Fail(403, "staff_2fa", "Staff accounts must keep two-factor authentication on.")
	}
	return s.Store.SetUserTOTP(ctx, user.ID, nil, false)
}

// ---- Account changes ----

// UpdateProfile changes name and email (a new email must be re-verified).
func (s *Service) UpdateProfile(ctx context.Context, user *model.User, name, email string) (*model.User, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = user.Name
	}
	email, ok := ValidEmail(email)
	if !ok {
		return nil, FieldError("email", "Enter a valid email address.")
	}
	if email != strings.ToLower(user.Email) {
		if _, err := s.Store.UserByEmail(ctx, email); err == nil {
			return nil, Fail(409, "email_taken", "That email is already used by another account.")
		}
	}
	if err := s.Store.UpdateUserProfile(ctx, user.ID, name, email); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, Fail(409, "email_taken", "That email is already used by another account.")
		}
		return nil, err
	}
	u, err := s.Store.UserByID(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	if email != strings.ToLower(user.Email) {
		_, _ = s.Store.Pool().Exec(ctx, `update users set email_verified_at = null where id = $1`, user.ID)
		u.EmailVerifiedAt = nil
		_ = s.SendVerification(ctx, u)
	}
	return u, nil
}

// DeleteAccount removes the user: personal environments are deleted (keys
// destroyed), memberships dropped, sessions and tokens revoked; the
// accounts they connected for themselves, their sign-in identities and
// their conversations are deleted, and the shared accounts they authorized
// for a company's environments stop (authorizerLeft). The user row is
// anonymized. A company they leave bills one member fewer; a company whose
// only member they are is deleted with them, its subscription canceled
// first (deleteCompany).
//
// Every company is looked at before anything is deleted: the only owner of
// a company others still belong to is refused, and then nothing changed.
func (s *Service) DeleteAccount(ctx context.Context, user *model.User) error {
	orgs, err := s.Store.OrgsForUser(ctx, user.ID)
	if err != nil {
		return err
	}
	type leaving struct {
		org     store.OrgWithRole
		deletes bool // nobody else is in it: the company goes too
	}
	plan := make([]leaving, 0, len(orgs))
	for _, o := range orgs {
		members, err := s.Store.Members(ctx, o.ID)
		if err != nil {
			return err
		}
		owners := 0
		for _, m := range members {
			if m.Role == model.RoleOwner {
				owners++
			}
		}
		switch {
		case o.Role == model.RoleOwner && (o.Kind == "personal" || len(members) <= 1):
			// A company with nobody else in it goes with its only member,
			// like a personal organization: there is no one to hand it to.
			plan = append(plan, leaving{org: o, deletes: true})
		case o.Role == model.RoleOwner && owners <= 1:
			return Fail(409, "last_owner", "You are the only owner of "+o.Name+". Transfer ownership or delete that organization first.")
		default:
			plan = append(plan, leaving{org: o})
		}
	}
	for _, l := range plan {
		o := l.org
		if l.deletes {
			if err := s.deleteCompany(ctx, &o.Org, user.ID); err != nil {
				return err
			}
			continue
		}
		hashes, _ := s.Store.RevokeEnvKeysForUser(ctx, o.ID, user.ID)
		for _, h := range hashes {
			s.InvalidateToken(ctx, h)
		}
		_ = s.Store.RemoveMember(ctx, o.ID, user.ID)
		s.authorizerLeft(ctx, o.ID, user.ID, user)
		s.InvalidateOrg(ctx, o.ID)
		// Billed per member: the company pays for one fewer from now on,
		// as when a member is removed.
		s.syncSeats(ctx, &o.Org)
	}
	_, _ = s.Store.RevokeAllAPITokens(ctx, user.ID)
	_, _ = s.Store.DeleteUserSessions(ctx, user.ID, "")
	envs, err := s.Store.DeleteUserPersonalData(ctx, user.ID)
	if err != nil {
		return err
	}
	for _, id := range envs {
		s.InvalidateEnv(ctx, id)
	}
	return s.Store.SoftDeleteUser(ctx, user.ID)
}

// deleteCompany deletes a company that goes with the account of its only
// member: its environments, then its subscription, then the company. The
// subscription is canceled at Stripe before the company is deleted, and
// after its environments are (the downgrade Stripe's webhook then triggers
// finds none to pause): if it cannot be canceled, the company stays, with
// its billing page, rather than go on being charged with nobody left to
// stop it, and the account deletion answers so.
func (s *Service) deleteCompany(ctx context.Context, org *model.Org, actor string) error {
	envs, err := s.Store.EnvironmentsByOrg(ctx, org.ID)
	if err != nil {
		return err
	}
	for i := range envs {
		_ = s.DeleteEnvironment(ctx, org, &envs[i], actor, "")
	}
	if s.Billing != nil {
		if _, err := s.Billing.CancelSubscription(ctx, org); err != nil {
			slog.Error("account deletion: subscription not canceled", "org", org.ID, "err", err)
			return Fail(502, "billing_cancel", "The subscription of "+org.Name+" could not be canceled right now, so "+org.Name+" and your account were kept (its gateways were deleted). Try again in a few minutes, or cancel the subscription from Billing first.")
		}
	}
	if err := s.Store.SoftDeleteOrg(ctx, org.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return nil
}
