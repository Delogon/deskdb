package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/oauth2"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tlsseen"
)

// Single sign-on. A provider sends the person back with a code; the code
// becomes a verified identity (issuer, subject and a verified email); the
// identity becomes an account by these rules, in order:
//
//  1. An identity already linked signs in its account.
//  2. A signed-in person who started a link attaches it to their account.
//  3. With DESKDB_SSO_LINK_BY_EMAIL, an identity whose verified email matches
//     an account attaches itself to that account. The proxy always does so,
//     because it is trusted to say who the person is.
//  4. Where the registration policy admits it (open, or a verified email in a
//     listed domain; DESKDB_SSO_ALLOWED_DOMAINS or the admin panel), the identity
//     creates an account without a password.
//
// Anything else is refused, and no account is created or changed.

// ssoStateTTL is how long a person may take at the provider.
const ssoStateTTL = 10 * time.Minute

// ssoProxyProvider names identities asserted by the trusted proxy.
const ssoProxyProvider = "proxy"

// SSOError is a refused single sign-on. Code is stable and tells the web app
// which message to show; it is never an internal detail.
type SSOError struct {
	Code string
}

func (e *SSOError) Error() string { return "sso: " + e.Code }

func ssoRefused(code string) error { return &SSOError{Code: code} }

// The refusal codes.
const (
	ssoInvalidState       = "invalid_state"
	ssoProviderError      = "provider_error"
	ssoUnverifiedEmail    = "unverified_email"
	ssoLinkRequired       = "link_required"
	ssoRegistrationClosed = "registration_closed"
	ssoIdentityInUse      = "identity_in_use"
	ssoDisabled           = "account_disabled"
	ssoUnavailable        = "provider_unavailable"
	// An invitation was given, and it does not admit this identity.
	ssoInvitationInvalid = "invitation_invalid"
)

// ssoIdentity is what a provider vouched for.
type ssoIdentity struct {
	Provider      string
	Issuer        string
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
}

// ssoProvider turns a provider's answer into an identity.
type ssoProvider interface {
	// authURL is where the browser goes to sign in.
	authURL(ctx context.Context, state, nonce, verifier string) (string, error)
	// exchange redeems the code and returns the verified identity.
	exchange(ctx context.Context, code, nonce, verifier string) (ssoIdentity, error)
}

// ssoRuntime holds the configured providers.
type ssoRuntime struct {
	providers map[string]ssoProvider
	http      *http.Client
}

func newSSORuntime(cfg *kernel.Config) *ssoRuntime {
	rt := &ssoRuntime{
		providers: map[string]ssoProvider{},
		// Providers are other people's servers. None may hold a request for
		// long.
		http: &http.Client{Timeout: 10 * time.Second, Transport: ssoTransport()},
	}
	for _, p := range cfg.SSO.Providers {
		redirect := cfg.PublicOrigin + "/api/v1/auth/sso/" + p.ID + "/callback"
		oauth := &oauth2.Config{
			ClientID: p.ClientID, ClientSecret: p.ClientSecret, RedirectURL: redirect, Scopes: p.Scopes,
		}
		switch p.Kind {
		case kernel.SSOKindOIDC:
			rt.providers[p.ID] = &oidcProvider{cfg: p, oauth: oauth, http: rt.http}
		case kernel.SSOKindGitHub:
			oauth.Endpoint = oauth2.Endpoint{
				AuthURL: p.Issuer + "/login/oauth/authorize", TokenURL: p.Issuer + "/login/oauth/access_token",
				AuthStyle: oauth2.AuthStyleInParams,
			}
			rt.providers[p.ID] = &githubProvider{cfg: p, oauth: oauth, http: rt.http}
		}
	}
	return rt
}

// withHTTP hands the runtime's client to the oauth2 and oidc packages.
func (rt *ssoRuntime) withHTTP(ctx context.Context) context.Context {
	return context.WithValue(ctx, oauth2.HTTPClient, rt.http)
}

// randomToken returns n random bytes, encoded for a URL.
func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("auth: cannot read entropy: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// StartSSO prepares a sign-in at the provider and returns where to send the
// browser, and the state the browser must keep in a cookie. linkUser is set
// when a signed-in person links the provider to their account, invitation
// when the sign-in accepts an invitation.
func (s *Service) StartSSO(ctx context.Context, providerID string, linkUser, invitation *uuid.UUID) (redirect, state string, err error) {
	provider, ok := s.sso.providers[providerID]
	if !ok {
		return "", "", kernel.NotFound("sign-in provider")
	}
	if state, err = randomToken(32); err != nil {
		return "", "", err
	}
	nonce, err := randomToken(24)
	if err != nil {
		return "", "", err
	}
	verifier := oauth2.GenerateVerifier()

	redirect, err = provider.authURL(s.sso.withHTTP(ctx), state, nonce, verifier)
	if err != nil {
		slog.Default().Warn("sign-in provider unavailable", "provider", providerID, "err", err)
		return "", "", ssoRefused(ssoUnavailable)
	}

	if _, err := s.pool.Exec(ctx, `DELETE FROM deskdb.sso_states WHERE expires_at < now() - interval '1 hour'`); err != nil {
		return "", "", fmt.Errorf("auth: clear old sign-in states: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO deskdb.sso_states (state_hash, provider, nonce, code_verifier, link_user_id, invitation_id, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, now() + make_interval(secs => $7))`,
		tokenHash(state), providerID, nonce, verifier, linkUser, invitation, ssoStateTTL.Seconds())
	if err != nil {
		return "", "", fmt.Errorf("auth: store sign-in state: %w", err)
	}
	return redirect, state, nil
}

// SSOCallback is what the provider sent back, and what the browser holds.
type SSOCallback struct {
	Provider string
	State    string
	// CookieState is the state the browser kept. It must equal State, so a
	// callback started in another browser is refused.
	CookieState string
	Code        string
	// Error is set when the provider refused or the person cancelled.
	Error string
}

// SSOResult is a finished sign-in or link.
type SSOResult struct {
	// Session is set when the person was signed in.
	Session *Session
	// Pending is set when the account asks for a second factor first.
	Pending *PendingSignIn
	// Linked is true when a signed-in person linked a provider.
	Linked bool
	// Invitation is what became of the invitation the sign-in carried.
	Invitation InvitationOutcome
}

// FinishSSO completes a sign-in or link started by StartSSO. current is the
// person signed in on this browser, if anyone.
func (s *Service) FinishSSO(ctx context.Context, cb SSOCallback, current *Actor, client Client) (SSOResult, error) {
	method := "sso:" + cb.Provider
	provider, ok := s.sso.providers[cb.Provider]
	if !ok {
		return SSOResult{}, kernel.NotFound("sign-in provider")
	}
	if ok, wait := s.perAddress.Allow("ip:" + client.IP); !ok {
		s.auditRefusal(ctx, nil, "", client, method, "rate_limited")
		return SSOResult{}, kernel.TooMany(wait)
	}
	if cb.State == "" || len(cb.State) > 200 ||
		subtle.ConstantTimeCompare([]byte(cb.State), []byte(cb.CookieState)) != 1 {
		s.auditRefusal(ctx, nil, "", client, method, ssoInvalidState)
		return SSOResult{}, ssoRefused(ssoInvalidState)
	}

	// The state is used up here, whatever follows: a callback works once.
	var (
		nonce, verifier string
		linkUser        *uuid.UUID
		invitation      *uuid.UUID
	)
	err := s.pool.QueryRow(ctx, `
		UPDATE deskdb.sso_states SET used_at = now()
		WHERE state_hash = $1 AND provider = $2 AND used_at IS NULL AND expires_at > now()
		RETURNING nonce, code_verifier, link_user_id, invitation_id`,
		tokenHash(cb.State), cb.Provider).Scan(&nonce, &verifier, &linkUser, &invitation)
	if errors.Is(err, pgx.ErrNoRows) {
		s.auditRefusal(ctx, nil, "", client, method, ssoInvalidState)
		return SSOResult{}, ssoRefused(ssoInvalidState)
	}
	if err != nil {
		return SSOResult{}, fmt.Errorf("auth: use sign-in state: %w", err)
	}
	if cb.Error != "" || cb.Code == "" || len(cb.Code) > 2048 {
		s.auditRefusal(ctx, linkUser, "", client, method, ssoProviderError)
		return SSOResult{}, ssoRefused(ssoProviderError)
	}

	id, err := provider.exchange(s.sso.withHTTP(ctx), cb.Code, nonce, verifier)
	if err != nil {
		var refused *SSOError
		if errors.As(err, &refused) {
			s.auditRefusal(ctx, linkUser, id.Email, client, method, refused.Code)
			return SSOResult{}, err
		}
		slog.Default().Warn("sign-in provider refused the code", "provider", cb.Provider, "err", err)
		s.auditRefusal(ctx, linkUser, "", client, method, ssoProviderError)
		return SSOResult{}, ssoRefused(ssoProviderError)
	}
	id.Provider = cb.Provider

	if linkUser != nil {
		// The person who started the link must still be the one signed in
		// on this browser: the session is the proof of the account.
		if current == nil || current.UserID != *linkUser {
			s.auditRefusal(ctx, linkUser, id.Email, client, method, ssoInvalidState)
			return SSOResult{}, ssoRefused(ssoInvalidState)
		}
		if err := requireRecent(*current); err != nil {
			s.auditRefusal(ctx, linkUser, id.Email, client, method, ssoInvalidState)
			return SSOResult{}, ssoRefused(ssoInvalidState)
		}
		if err := s.linkIdentity(ctx, *current, id, client); err != nil {
			return SSOResult{}, err
		}
		return SSOResult{Linked: true}, nil
	}

	outcome, joined, err := s.signInIdentity(ctx, id, s.cfg.SSO.LinkByEmail, client, invitation)
	if err != nil {
		return SSOResult{}, err
	}
	return SSOResult{Session: outcome.Session, Pending: outcome.Pending, Invitation: joined}, nil
}

// signInIdentity signs in the account an identity belongs to, by the rules at
// the top of this file. An account with a second factor asks for it, whatever
// the provider: the provider proves who the person is there, and the account
// keeps its own second factor. With an invitation, the identity may also open
// an account while registration is closed, and the account accepts the
// invitation; an account that still has to give its second factor accepts
// nothing yet, and opens the invitation again once signed in.
func (s *Service) signInIdentity(ctx context.Context, id ssoIdentity, linkByEmail bool, client Client, invitation *uuid.UUID) (SignInOutcome, InvitationOutcome, error) {
	method := "sso:" + id.Provider
	if id.Email == "" || !id.EmailVerified {
		s.auditRefusal(ctx, nil, id.Email, client, method, ssoUnverifiedEmail)
		return SignInOutcome{}, InvitationOutcome{}, ssoRefused(ssoUnverifiedEmail)
	}
	email, err := NormalizeEmail(id.Email)
	if err != nil {
		s.auditRefusal(ctx, nil, id.Email, client, method, ssoUnverifiedEmail)
		return SignInOutcome{}, InvitationOutcome{}, ssoRefused(ssoUnverifiedEmail)
	}
	id.Email = email
	if s.invitations == nil {
		invitation = nil
	}

	var (
		signedIn SignInOutcome
		outcome  InvitationOutcome
		refusal  *SSOError
		refused  *uuid.UUID
	)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		refusal, refused, outcome = nil, nil, InvitationOutcome{}
		admitted := false
		actor, disabled, found, err := identityOwner(ctx, tx, id.Issuer, id.Subject)
		if err != nil {
			return err
		}
		if !found {
			var reason string
			// Rule 3 and 4: an account by email.
			var verified bool
			actor, disabled, verified, found, err = userByEmail(ctx, tx, email)
			if err != nil {
				return err
			}
			switch {
			case found && (!linkByEmail || !verified):
				// An account whose address was never proved may belong to
				// someone else; the person links the provider from inside it.
				refusal, refused = &SSOError{Code: ssoLinkRequired}, &actor.UserID
				return nil
			case found:
				reason = "verified_email"
			default:
				if invitation != nil {
					if admitted, err = s.invitations.Admits(ctx, tx, *invitation, email); err != nil {
						return err
					}
				}
				open := false
				if !admitted {
					if open, err = s.mayRegister(ctx, email, true); err != nil {
						return err
					}
				}
				if !admitted && !open {
					refusal = &SSOError{Code: ssoRegistrationClosed}
					if invitation != nil {
						refusal = &SSOError{Code: ssoInvitationInvalid}
					}
					return nil
				}
				needs, err := s.NeedsSetup(ctx)
				if err != nil {
					return err
				}
				if needs {
					// The first account is the admin, made by setup.
					refusal = &SSOError{Code: ssoRegistrationClosed}
					return nil
				}
				if actor, err = s.createSSOUser(ctx, tx, id, client); err != nil {
					return err
				}
				reason = "registration"
				if admitted {
					reason = "invitation"
				}
			}
			if !disabled {
				if err := s.insertIdentity(ctx, tx, actor.UserID, id, reason, client); err != nil {
					return err
				}
			}
		}
		if disabled {
			refusal, refused = &SSOError{Code: ssoDisabled}, &actor.UserID
			return nil
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.user_identities SET last_used_at = now(), email = $3
			WHERE issuer = $1 AND subject = $2`, id.Issuer, id.Subject, email); err != nil {
			return fmt.Errorf("auth: note identity use: %w", err)
		}
		if signedIn, err = s.finishFirstFactor(ctx, tx, actor, method, client); err != nil {
			return err
		}
		if invitation != nil && signedIn.Session != nil {
			if outcome, err = s.acceptInvitation(ctx, tx, *invitation, actor, client); err != nil {
				return err
			}
			if admitted && outcome.Error != "" {
				// The account exists only because of the invitation, so it
				// is not made without it.
				return errInvitationRefused
			}
		}
		return nil
	})
	switch {
	case errors.Is(err, errIdentityInUse):
		refusal = &SSOError{Code: ssoIdentityInUse}
	case errors.Is(err, errInvitationRefused):
		refusal = &SSOError{Code: ssoInvitationInvalid}
	case err != nil:
		return SignInOutcome{}, InvitationOutcome{}, err
	}
	if refusal != nil {
		s.auditRefusal(ctx, refused, email, client, method, refusal.Code)
		return SignInOutcome{}, InvitationOutcome{}, refusal
	}
	return signedIn, outcome, nil
}

// linkIdentity attaches an identity to the signed-in person's account.
func (s *Service) linkIdentity(ctx context.Context, actor Actor, id ssoIdentity, client Client) error {
	method := "sso:" + id.Provider
	if id.Email == "" || !id.EmailVerified {
		s.auditRefusal(ctx, &actor.UserID, id.Email, client, method, ssoUnverifiedEmail)
		return ssoRefused(ssoUnverifiedEmail)
	}
	if email, err := NormalizeEmail(id.Email); err == nil {
		id.Email = email
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		owner, _, found, err := identityOwner(ctx, tx, id.Issuer, id.Subject)
		if err != nil {
			return err
		}
		if found && owner.UserID != actor.UserID {
			return errIdentityInUse
		}
		if found {
			return nil
		}
		return s.insertIdentity(ctx, tx, actor.UserID, id, "signed_in", client)
	})
	if errors.Is(err, errIdentityInUse) {
		s.auditRefusal(ctx, &actor.UserID, id.Email, client, method, ssoIdentityInUse)
		return ssoRefused(ssoIdentityInUse)
	}
	return err
}

var errIdentityInUse = errors.New("auth: identity linked to another account")

// insertIdentity links an identity and records why it was allowed to.
func (s *Service) insertIdentity(ctx context.Context, tx pgx.Tx, userID uuid.UUID, id ssoIdentity, reason string, client Client) error {
	identityID := kernel.NewID()
	_, err := tx.Exec(ctx, `
		INSERT INTO deskdb.user_identities (id, user_id, provider, issuer, subject, email)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		identityID, userID, id.Provider, id.Issuer, id.Subject, clipText(id.Email, 254))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return errIdentityInUse
	}
	if err != nil {
		return fmt.Errorf("auth: link identity: %w", err)
	}
	return audit.Add(ctx, tx, audit.Entry{
		ActorID: &userID, Action: audit.AuthIdentityLink, ObjectType: "identity", ObjectID: identityID.String(),
		IP: CleanIP(client.IP), UserAgent: clipText(client.UserAgent, 256),
		Details: map[string]any{"provider": id.Provider, "email": clipText(id.Email, 254), "proof": reason},
	})
}

// createSSOUser opens an account without a password for a verified email.
func (s *Service) createSSOUser(ctx context.Context, tx pgx.Tx, id ssoIdentity, client Client) (Actor, error) {
	name, err := CleanName(id.Name)
	if err != nil {
		name, _, _ = strings.Cut(id.Email, "@")
		if name, err = CleanName(name); err != nil {
			name = "New user"
		}
	}
	actor := Actor{UserID: kernel.NewID(), Email: id.Email, Name: name}
	_, err = tx.Exec(ctx, `
		INSERT INTO deskdb.users (id, email, name, password_hash) VALUES ($1, $2, $3, '')`,
		actor.UserID, id.Email, name)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		// Someone registered the email a moment ago.
		return Actor{}, errIdentityInUse
	}
	if err != nil {
		return Actor{}, fmt.Errorf("auth: create user: %w", err)
	}
	return actor, audit.Add(ctx, tx, audit.Entry{
		ActorID: &actor.UserID, Action: audit.AuthSignUp, ObjectType: "user", ObjectID: actor.UserID.String(),
		IP: CleanIP(client.IP), UserAgent: clipText(client.UserAgent, 256),
		Details: map[string]any{"method": "sso:" + id.Provider, "email": clipText(id.Email, 254)},
	})
}

// identityOwner finds the account an identity is linked to.
func identityOwner(ctx context.Context, tx pgx.Tx, issuer, subject string) (actor Actor, disabled, found bool, err error) {
	err = tx.QueryRow(ctx, `
		SELECT u.id, u.email, u.name, u.is_admin, u.disabled_at IS NOT NULL
		FROM deskdb.user_identities i
		JOIN deskdb.users u ON u.id = i.user_id
		WHERE i.issuer = $1 AND i.subject = $2
		FOR UPDATE OF i`, issuer, subject).
		Scan(&actor.UserID, &actor.Email, &actor.Name, &actor.IsAdmin, &disabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return Actor{}, false, false, nil
	}
	if err != nil {
		return Actor{}, false, false, fmt.Errorf("auth: find identity: %w", err)
	}
	return actor, disabled, true, nil
}

// userByEmail finds the account with the email, and says whether its address
// was proved.
func userByEmail(ctx context.Context, tx pgx.Tx, email string) (actor Actor, disabled, verified, found bool, err error) {
	err = tx.QueryRow(ctx, `
		SELECT id, email, name, is_admin, disabled_at IS NOT NULL, email_verified
		FROM deskdb.users WHERE lower(email) = $1
		FOR UPDATE`, email).
		Scan(&actor.UserID, &actor.Email, &actor.Name, &actor.IsAdmin, &disabled, &verified)
	if errors.Is(err, pgx.ErrNoRows) {
		return Actor{}, false, false, false, nil
	}
	if err != nil {
		return Actor{}, false, false, false, fmt.Errorf("auth: find user: %w", err)
	}
	return actor, disabled, verified, true, nil
}

// providerName is how the sign-in page names a provider.
func (s *Service) providerName(id string) string {
	if id == ssoProxyProvider {
		return "Sign-in proxy"
	}
	if p, ok := s.cfg.SSO.Provider(id); ok {
		return p.Name
	}
	return id
}

// providerConfigured reports whether a provider can still sign anyone in.
func (s *Service) providerConfigured(id string) bool {
	if id == ssoProxyProvider {
		return s.cfg.SSO.Proxy.Enabled()
	}
	_, ok := s.sso.providers[id]
	return ok
}

// ssoTransport is the default transport with its handshakes recorded
// (M5-S15), under the class of single sign-on providers.
func ssoTransport() http.RoundTripper {
	t := http.DefaultTransport.(*http.Transport).Clone()
	tlsseen.Transport(tlsseen.ClassSSO, t)
	return t
}
