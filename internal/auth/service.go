// Package auth owns identities: the first-run setup, sign-in, sessions, and
// the actor that every protected endpoint is checked against.
package auth

import (
	"context"
	"net/mail"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/ratelimit"
	"github.com/Delogon/deskdb/internal/secrets"
)

// Service signs users in and resolves sessions.
type Service struct {
	cfg  *kernel.Config
	pool *pgxpool.Pool
	// argonSlots bounds how many passwords are hashed at once, so a burst of
	// sign-in attempts cannot exhaust memory on a small machine.
	argonSlots chan struct{}
	// Sign-in is limited per address, and per address and email together.
	perAddress *ratelimit.Limiter
	perLogin   *ratelimit.Limiter
	perSetup   *ratelimit.Limiter
	// perSignUp limits sign-ups and password resets per address (#77).
	perSignUp *ratelimit.Limiter
	// perSignUpMail limits confirmation e-mails per address.
	perSignUpMail *ratelimit.Limiter
	// Signed-in API requests are limited per user and per API token.
	perUser  *ratelimit.Limiter
	perToken *ratelimit.Limiter
	// tokenUsage reports the MCP activity of a token (M6-A08).
	tokenUsage func(id uuid.UUID) (int, string)
	// dummyHash is verified for unknown emails, so a wrong email and a wrong
	// password take the same time.
	dummyHash string
	// sso holds the configured identity providers.
	sso *ssoRuntime
	// keys seals TOTP secrets. It is nil when no secret key is configured.
	keys *secrets.Keyring
	// perSecondFactor limits second-factor answers per account.
	perSecondFactor *ratelimit.Limiter
	// passkeys runs WebAuthn ceremonies. It is nil when the public origin
	// cannot be a WebAuthn relying party.
	passkeys *webauthn.WebAuthn
	// now is the clock one-time codes are checked against.
	now func() time.Time
	// invitations admits invited people. The invitations service needs this
	// service, so it connects itself through SetInvitations: the one cycle.
	invitations InvitationGate
	// registration decides who may open an account.
	registration RegistrationPolicy
	// mailer sends sign-up confirmations.
	mailer Mailer
	// signIn reads the admin sign-in settings (M5-S11).
	signInCfg SignInSettings
	// breach asks the breached-password service.
	breach    HTTPDoer
	breachURL string
	// oauthGate admits OAuth access tokens (M6-A13).
	oauthGate OAuthGate
}

// Options are the services auth works with. The server passes all of them;
// the setup command, which only creates the first-run token, passes none.
type Options struct {
	// Secrets seals TOTP secrets. Nil when no secret key is configured:
	// then authenticator apps cannot be set up, and those set up before
	// cannot be used.
	Secrets *secrets.Keyring
	// Registration decides who may open an account without an invitation.
	Registration RegistrationPolicy
	// SignIn reads the admin sign-in settings: the idle time of an
	// admin's session, the second-factor rule, the breached-password check.
	SignIn SignInSettings
	// Breach is the client that asks the breached-password service.
	Breach HTTPDoer
	// Mailer sends sign-up confirmations. Without an SMTP server nobody can
	// sign up with a password, because the address cannot be verified.
	Mailer Mailer
	// OAuthGate admits OAuth access tokens.
	OAuthGate OAuthGate
	// TokenUsage reports how many calls a token made through /mcp in the
	// last 24 hours and which tool it called last (M6-A08).
	TokenUsage func(id uuid.UUID) (calls int, lastTool string)
}

// New creates the service.
func New(cfg *kernel.Config, pool *pgxpool.Pool, opts Options) (*Service, error) {
	dummy, err := hashPassword("deskdb-timing-equaliser")
	if err != nil {
		return nil, err
	}
	perMinute := cfg.Limits.SignInPerMinute
	return &Service{
		cfg:        cfg,
		pool:       pool,
		argonSlots: make(chan struct{}, cfg.Limits.ArgonConcurrency),
		perAddress: ratelimit.New(perMinute*4, perMinute),
		perLogin:   ratelimit.New(perMinute, max(1, perMinute/2)),
		perSetup:   ratelimit.New(20, 5),
		perSignUp:  ratelimit.New(20, 10),
		// An address gets at most three confirmations at once and then one
		// every half hour, so sign-up cannot be used to flood a mailbox.
		perSignUpMail: ratelimit.New(2, 3),
		perUser:       ratelimit.New(cfg.Limits.UserRequestsPerMinute, cfg.Limits.UserRequestsPerMinute/10+1),
		perToken:      ratelimit.New(cfg.Limits.TokenRequestsPerMinute, cfg.Limits.TokenRequestsPerMinute/10+1),
		dummyHash:     dummy,
		sso:           newSSORuntime(cfg),
		// Second-factor answers are limited per account as sign-in is per
		// address and email: with ten a minute, guessing a six-digit code
		// takes weeks on average, and every five wrong answers also cost a
		// new password sign-in.
		perSecondFactor: ratelimit.New(perMinute, max(1, perMinute/2)),
		passkeys:        newWebAuthn(cfg),
		now:             time.Now,
		keys:            opts.Secrets,
		registration:    opts.Registration,
		signInCfg:       opts.SignIn,
		breach:          opts.Breach,
		mailer:          opts.Mailer,
		oauthGate:       opts.OAuthGate,
		tokenUsage:      opts.TokenUsage,
	}, nil
}

// Client describes where a request came from.
type Client struct {
	IP        string
	UserAgent string
}

// dbtx is satisfied by both the pool and a transaction.
type dbtx interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// NormalizeEmail trims and lower-cases an email address.
func NormalizeEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if len(email) < 3 || len(email) > 254 {
		return "", kernel.Invalid("Enter a valid email address.")
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || addr.Name != "" {
		return "", kernel.Invalid("Enter a valid email address.")
	}
	return email, nil
}

// CleanName trims a display name and checks its length.
func CleanName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if n := utf8.RuneCountInString(name); n < 1 || n > 80 {
		return "", kernel.Invalid("The name must have between 1 and 80 characters.")
	}
	return name, nil
}

// CleanIP keeps an address short enough for the audit trail.
func CleanIP(raw string) string {
	if addr, err := netip.ParseAddr(raw); err == nil {
		return addr.Unmap().String()
	}
	return kernel.ClipBytes(raw, 64)
}

// verify runs one password check, waiting for a free hashing slot.
func (s *Service) verify(hash, password string) bool {
	s.argonSlots <- struct{}{}
	defer func() { <-s.argonSlots }()
	return verifyPassword(hash, password)
}
