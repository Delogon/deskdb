package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// RegistrationPolicy decides who may open an account without an invitation.
// internal/settings implements it from the admin panel's registration
// setting (#77). verifiedEmail says that a single-sign-on provider vouched for
// the address; a password sign-up has not proved its address.
type RegistrationPolicy interface {
	AdmitsRegistration(ctx context.Context, email string, verifiedEmail bool) (bool, error)
	// Registration returns the mode (closed, open or domains) the sign-in
	// page needs to know about.
	Registration(ctx context.Context) (mode string, domains []string, err error)
}

// SetRegistration connects the registration policy. Until it is set, only
// DESKDB_SSO_ALLOWED_DOMAINS admits people, through single sign-on.
func (s *Service) SetRegistration(p RegistrationPolicy) { s.registration = p }

// mayRegister reports whether a person may open a new account without an
// invitation. A password sign-up (verified false) has not proved its address,
// so it is admitted in open mode only.
func (s *Service) mayRegister(ctx context.Context, email string, verified bool) (bool, error) {
	if s.registration != nil {
		return s.registration.AdmitsRegistration(ctx, email, verified)
	}
	_, domain, ok := strings.Cut(email, "@")
	return verified && ok && slices.Contains(s.cfg.SSO.AllowedDomains, strings.ToLower(domain)), nil
}

// errRegistrationClosed is what a closed policy tells a person who asks.
func errRegistrationClosed(mode string) error {
	if mode == "domains" {
		return kernel.Forbidden("Registration is open to certain e-mail domains and needs single sign-on. Sign in with your organisation's provider, or ask for an invitation.")
	}
	return kernel.Forbidden("Registration is closed. Ask for an invitation.")
}

// SignUp opens an account with a password while registration is open, and
// signs it in.
func (s *Service) SignUp(ctx context.Context, rawEmail, rawName, password string, client Client) (Session, string, error) {
	if ok, wait := s.perSignUp.Allow("signup:" + client.IP); !ok {
		return Session{}, "", kernel.TooMany(wait)
	}
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return Session{}, "", err
	}
	needs, err := s.NeedsSetup(ctx)
	if err != nil {
		return Session{}, "", err
	}
	mode := "closed"
	if s.registration != nil {
		if mode, _, err = s.registration.Registration(ctx); err != nil {
			return Session{}, "", err
		}
	}
	admitted, err := s.mayRegister(ctx, email, false)
	if err != nil {
		return Session{}, "", err
	}
	if needs || !admitted {
		// The first account is the admin, made by setup.
		if needs {
			mode = "closed"
		}
		return Session{}, "", errRegistrationClosed(mode)
	}
	var (
		session Session
		cookie  string
	)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		actor, err := s.CreateAccount(ctx, tx, email, rawName, password, "password", client)
		if err != nil {
			var conflict *kernel.ConflictError
			if errors.As(err, &conflict) {
				return kernel.Conflict("An account with this email already exists. Sign in instead.")
			}
			return err
		}
		session, cookie, err = s.OpenSession(ctx, tx, actor, client)
		return err
	})
	return session, cookie, err
}

// RegistrationInfo tells the sign-in page whether to offer sign-up.
type RegistrationInfo struct {
	Mode string `json:"mode" enum:"closed,open,domains" doc:"closed: invitations only. open: anybody may sign up. domains: people with a verified e-mail in the listed domains may sign in with a provider."`
	// PasswordSignUp is true when a person may create an account with a
	// password.
	PasswordSignUp bool `json:"passwordSignUp"`
}

type registrationOutput struct{ Body RegistrationInfo }

func (s *Service) registrationInfo(ctx context.Context, _ *Empty) (*registrationOutput, error) {
	mode := "closed"
	if s.registration != nil {
		var err error
		if mode, _, err = s.registration.Registration(ctx); err != nil {
			return nil, httpx.Err(err)
		}
	}
	needs, err := s.NeedsSetup(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &registrationOutput{Body: RegistrationInfo{Mode: mode, PasswordSignUp: mode == "open" && !needs}}, nil
}

type signUpBody struct {
	Email    string `json:"email" maxLength:"254" doc:"Email address."`
	Name     string `json:"name" minLength:"1" maxLength:"80" doc:"Display name."`
	Password string `json:"password" minLength:"12" maxLength:"256" doc:"Password, at least 12 characters."`
}

type signUpInput struct{ Body signUpBody }

func (s *Service) signUp(ctx context.Context, in *signUpInput) (*sessionOutput, error) {
	session, cookie, err := s.SignUp(ctx, in.Body.Email, in.Body.Name, in.Body.Password, clientFrom(ctx))
	if err != nil {
		return nil, httpx.Err(err)
	}
	info, err := SessionInfoFor(ctx, s.pool, session.Actor)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &sessionOutput{SetCookie: cookie, Body: info}, nil
}

// passwordResetPrefix namespaces password-reset tokens.
const passwordResetPrefix = "reset_"

// PasswordResetTTL is how long a reset link works.
const PasswordResetTTL = 24 * time.Hour

// IssuePasswordReset makes a link token for the user, inside tx, and ends any
// earlier unused one. The caller mails it; only its hash is stored. The
// token is at least as sensitive as the password.
func (s *Service) IssuePasswordReset(ctx context.Context, tx pgx.Tx, userID, createdBy uuid.UUID) (token string, expires time.Time, err error) {
	_, raw, err := kernel.NewToken()
	if err != nil {
		return "", time.Time{}, err
	}
	token = passwordResetPrefix + base64.RawURLEncoding.EncodeToString(raw)
	expires = time.Now().Add(PasswordResetTTL).UTC().Truncate(time.Second)
	if _, err := tx.Exec(ctx, `UPDATE deskdb.password_resets SET used_at = now() WHERE user_id = $1 AND used_at IS NULL`, userID); err != nil {
		return "", time.Time{}, fmt.Errorf("auth: retire reset links: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO deskdb.password_resets (user_id, token_hash, created_by, expires_at) VALUES ($1, $2, $3, $4)`,
		userID, tokenHash(token), createdBy, expires); err != nil {
		return "", time.Time{}, fmt.Errorf("auth: store reset link: %w", err)
	}
	return token, expires, nil
}

var errResetInvalid = kernel.Invalid("This password reset link is not valid any more. Ask an administrator for a new one.")

// ResetPassword sets a new password with a reset link and ends the account's
// sessions, so whoever had the old password is signed out. API tokens keep
// working. It signs nobody in: an account with a second factor still has to
// provide it.
func (s *Service) ResetPassword(ctx context.Context, token, password string, client Client) error {
	if ok, wait := s.perSignUp.Allow("reset:" + client.IP); !ok {
		return kernel.TooMany(wait)
	}
	if err := ValidatePassword(password); err != nil {
		return err
	}
	if !strings.HasPrefix(token, passwordResetPrefix) {
		return errResetInvalid
	}
	s.argonSlots <- struct{}{}
	hash, err := hashPassword(password)
	<-s.argonSlots
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var resetID, userID uuid.UUID
		var disabled bool
		err := tx.QueryRow(ctx, `
			SELECT r.id, r.user_id, u.disabled_at IS NOT NULL
			FROM deskdb.password_resets r JOIN deskdb.users u ON u.id = r.user_id
			WHERE r.token_hash = $1 AND r.used_at IS NULL AND r.expires_at > now()
			FOR UPDATE OF r`, tokenHash(token)).Scan(&resetID, &userID, &disabled)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && disabled) {
			return errResetInvalid
		}
		if err != nil {
			return fmt.Errorf("auth: find reset link: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.password_resets SET used_at = now() WHERE id = $1`, resetID); err != nil {
			return fmt.Errorf("auth: use reset link: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.users SET password_hash = $2, updated_at = now() WHERE id = $1`, userID, hash); err != nil {
			return fmt.Errorf("auth: set password: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.sessions SET revoked_at = now()
			WHERE user_id = $1 AND kind = 'session' AND revoked_at IS NULL`, userID); err != nil {
			return fmt.Errorf("auth: end sessions: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &userID, Action: audit.AuthPasswordReset, ObjectType: "user", ObjectID: userID.String(),
			IP: CleanIP(client.IP), UserAgent: clipText(client.UserAgent, 256),
		})
	})
}

type passwordResetBody struct {
	Token    string `json:"token" minLength:"10" maxLength:"200" doc:"The token from the reset link."`
	Password string `json:"password" minLength:"12" maxLength:"256" doc:"The new password, at least 12 characters."`
}

type passwordResetInput struct{ Body passwordResetBody }

func (s *Service) passwordReset(ctx context.Context, in *passwordResetInput) (*httpx.NoContent, error) {
	if err := s.ResetPassword(ctx, in.Body.Token, in.Body.Password, clientFrom(ctx)); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

// registerRegistration mounts sign-up and password reset (#77).
func (s *Service) registerRegistration(srv *httpx.Server) {
	p := httpx.APIPrefix

	httpx.Register(srv,
		httpx.Operation(http.MethodGet, p+"/auth/registration", "getRegistration",
			"Report whether people may open an account without an invitation"),
		s.registrationInfo)

	signUp := httpx.Operation(http.MethodPost, p+"/auth/sign-up", "signUp",
		"Open an account with a password while registration is open, and sign in")
	signUp.DefaultStatus = http.StatusCreated
	signUp.Errors = append(signUp.Errors, http.StatusForbidden, http.StatusConflict)
	httpx.Register(srv, signUp, s.signUp)

	reset := httpx.Operation(http.MethodPost, p+"/auth/password-reset", "resetPassword",
		"Choose a new password with a reset link an administrator sent")
	reset.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, reset, s.passwordReset)
}
