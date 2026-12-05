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
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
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

// Mailer sends the e-mail a sign-up needs. internal/mail implements it.
type Mailer interface {
	Send(ctx context.Context, db jobs.DB, m mail.Message) (uuid.UUID, error)
	Configured() bool
}

// SetMailer connects the mail service. Without it, or without an SMTP server,
// nobody can sign up with a password, because the address cannot be verified.
func (s *Service) SetMailer(m Mailer) { s.mailer = m }

// canVerifyByMail reports whether a sign-up link can be sent.
func (s *Service) canVerifyByMail() bool { return s.mailer != nil && s.mailer.Configured() }

// signUpPrefix namespaces sign-up verification tokens.
const signUpPrefix = "signup_"

// SignUpTTL is how long a sign-up verification link works.
const SignUpTTL = 24 * time.Hour

// signUpPath is where the web app lets a person confirm a sign-up. The token
// goes in the fragment, so it does not end up in server logs.
const signUpPath = "/verify-sign-up#"

var errSignUpInvalid = kernel.Invalid("This confirmation link is not valid any more. Sign up again to get a new one.")

// SignUp records a password sign-up and mails a link that confirms the
// address. The account is created only when the link is used, so nobody gets
// an account (and nobody can squat an address) without owning the mailbox.
// The answer is the same whether or not the address already has an account.
func (s *Service) SignUp(ctx context.Context, rawEmail, rawName, password, lang string, client Client) error {
	if ok, wait := s.perSignUp.Allow("signup:" + client.IP); !ok {
		return kernel.TooMany(wait)
	}
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return err
	}
	name, err := CleanName(rawName)
	if err != nil {
		return err
	}
	if err := s.checkPassword(ctx, password); err != nil {
		return err
	}
	needs, err := s.NeedsSetup(ctx)
	if err != nil {
		return err
	}
	mode := "closed"
	if s.registration != nil {
		if mode, _, err = s.registration.Registration(ctx); err != nil {
			return err
		}
	}
	admitted, err := s.mayRegister(ctx, email, false)
	if err != nil {
		return err
	}
	if needs || !admitted {
		// The first account is the admin, made by setup.
		if needs {
			mode = "closed"
		}
		return errRegistrationClosed(mode)
	}
	if !s.canVerifyByMail() {
		return kernel.Conflict("Signing up with a password needs e-mail to confirm your address, and this server cannot send e-mail. Ask an administrator for an invitation.")
	}
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.users WHERE lower(email) = $1)`, email).Scan(&exists); err != nil {
		return fmt.Errorf("auth: look up account: %w", err)
	}
	if exists {
		// Say nothing: the answer must not tell whether an address has an account.
		return nil
	}
	if ok, _ := s.perSignUpMail.Allow("signup-mail:" + email); !ok {
		return nil
	}
	s.argonSlots <- struct{}{}
	hash, err := hashPassword(password)
	<-s.argonSlots
	if err != nil {
		return err
	}
	_, raw, err := kernel.NewToken()
	if err != nil {
		return err
	}
	token := signUpPrefix + base64.RawURLEncoding.EncodeToString(raw)
	expires := time.Now().Add(SignUpTTL).UTC().Truncate(time.Second)
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.pending_signups WHERE expires_at < now()`); err != nil {
			return fmt.Errorf("auth: clear old sign-ups: %w", err)
		}
		// A new request replaces the earlier one for the address, and its
		// link stops working.
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.pending_signups (email, name, password_hash, token_hash, expires_at)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (lower(email)) DO UPDATE SET
				name = EXCLUDED.name, password_hash = EXCLUDED.password_hash,
				token_hash = EXCLUDED.token_hash, created_at = now(), expires_at = EXCLUDED.expires_at`,
			email, name, hash, tokenHash(token), expires); err != nil {
			return fmt.Errorf("auth: record sign-up: %w", err)
		}
		_, err := s.mailer.Send(ctx, tx, mail.Message{
			To: email, Template: "signup_verification", Lang: mail.Lang(lang),
			Data: map[string]any{"Name": name, "Path": signUpPath + token, "Expires": expires.Format("2006-01-02 15:04 UTC")},
		})
		return err
	})
}

// VerifySignUp creates the account of a pending sign-up whose link the person
// used. It signs nobody in: the person signs in with the password they chose.
func (s *Service) VerifySignUp(ctx context.Context, token string, client Client) error {
	if ok, wait := s.perSignUp.Allow("verify:" + client.IP); !ok {
		return kernel.TooMany(wait)
	}
	if !strings.HasPrefix(token, signUpPrefix) {
		return errSignUpInvalid
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var email, name, hash string
		err := tx.QueryRow(ctx, `
			DELETE FROM deskdb.pending_signups
			WHERE token_hash = $1 AND expires_at > now()
			RETURNING email, name, password_hash`, tokenHash(token)).Scan(&email, &name, &hash)
		if errors.Is(err, pgx.ErrNoRows) {
			return errSignUpInvalid
		}
		if err != nil {
			return fmt.Errorf("auth: find sign-up: %w", err)
		}
		// Registration may have closed since the sign-up.
		admitted, err := s.mayRegister(ctx, email, false)
		if err != nil {
			return err
		}
		if !admitted {
			mode := "closed"
			if s.registration != nil {
				if mode, _, err = s.registration.Registration(ctx); err != nil {
					return err
				}
			}
			return errRegistrationClosed(mode)
		}
		_, err = insertAccount(ctx, tx, email, name, hash, "password", client,
			"An account with this email already exists. Sign in instead.")
		return err
	})
}

// RegistrationInfo tells the sign-in page whether to offer sign-up.
type RegistrationInfo struct {
	Mode string `json:"mode" enum:"closed,open,domains" doc:"closed: invitations only. open: anybody may sign up. domains: people with a verified e-mail in the listed domains may sign in with a provider."`
	// PasswordSignUp is true when a person may sign up with a password: open
	// registration and an SMTP server to confirm the address with.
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
	return &registrationOutput{Body: RegistrationInfo{Mode: mode, PasswordSignUp: mode == "open" && !needs && s.canVerifyByMail()}}, nil
}

type signUpBody struct {
	Email    string `json:"email" maxLength:"254" doc:"Email address."`
	Name     string `json:"name" minLength:"1" maxLength:"80" doc:"Display name."`
	Password string `json:"password" minLength:"12" maxLength:"256" doc:"Password, at least 12 characters."`
	Lang     string `json:"lang,omitempty" maxLength:"16" doc:"The language of the confirmation e-mail, such as de. Optional."`
}

type signUpInput struct{ Body signUpBody }

// SignUpResult is the answer to a sign-up.
type SignUpResult struct {
	Status string `json:"status" enum:"verification_sent" doc:"The sign-up is recorded. If the address can have an account, a link to confirm it was mailed there; the account exists only after the link is used."`
}

type signUpOutput struct{ Body SignUpResult }

func (s *Service) signUp(ctx context.Context, in *signUpInput) (*signUpOutput, error) {
	if err := s.SignUp(ctx, in.Body.Email, in.Body.Name, in.Body.Password, in.Body.Lang, clientFrom(ctx)); err != nil {
		return nil, httpx.Err(err)
	}
	return &signUpOutput{Body: SignUpResult{Status: "verification_sent"}}, nil
}

type verifySignUpBody struct {
	Token string `json:"token" minLength:"10" maxLength:"200" doc:"The token from the confirmation link."`
}

type verifySignUpInput struct{ Body verifySignUpBody }

func (s *Service) verifySignUp(ctx context.Context, in *verifySignUpInput) (*httpx.NoContent, error) {
	if err := s.VerifySignUp(ctx, in.Body.Token, clientFrom(ctx)); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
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
	if err := s.checkPassword(ctx, password); err != nil {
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
		"Ask for an account with a password while registration is open; the address is confirmed by e-mail")
	signUp.DefaultStatus = http.StatusAccepted
	signUp.Errors = append(signUp.Errors, http.StatusForbidden, http.StatusConflict)
	httpx.Register(srv, signUp, s.signUp)

	verify := httpx.Operation(http.MethodPost, p+"/auth/sign-up/verify", "verifySignUp",
		"Open the account of a sign-up with the link mailed to its address")
	verify.DefaultStatus = http.StatusNoContent
	verify.Errors = append(verify.Errors, http.StatusForbidden, http.StatusConflict)
	httpx.Register(srv, verify, s.verifySignUp)

	reset := httpx.Operation(http.MethodPost, p+"/auth/password-reset", "resetPassword",
		"Choose a new password with a reset link an administrator sent")
	reset.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, reset, s.passwordReset)
}
