package auth

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Sign-in through a trusted reverse proxy. A proxy such as Authelia, Authentik
// or oauth2-proxy signs the person in and passes who they are in headers. The
// headers are believed only on a request whose direct peer, the connection
// itself and not any forwarding header, is in DESKDB_PROXY_AUTH_NETWORKS.
// From anywhere else they are dropped before any handler sees them.

// proxyAssertion is who a trusted proxy says the person is.
type proxyAssertion struct {
	User  string
	Email string
	Name  string
}

type proxyKey struct{}

// proxyFrom returns what a trusted proxy said about this request.
func proxyFrom(ctx context.Context) (proxyAssertion, bool) {
	a, ok := ctx.Value(proxyKey{}).(proxyAssertion)
	return a, ok
}

// readProxy takes the proxy headers of a request from a trusted peer.
func (s *Service) readProxy(r *http.Request) (proxyAssertion, bool) {
	p := s.cfg.SSO.Proxy
	if !p.Enabled() {
		return proxyAssertion{}, false
	}
	info := httpx.Info(r)
	if info == nil || !p.Trusts(info.PeerIP) {
		return proxyAssertion{}, false
	}
	user := strings.TrimSpace(r.Header.Get(p.UserHeader))
	if user == "" || len(user) > 256 {
		return proxyAssertion{}, false
	}
	// Some proxies list several addresses; the first is the primary one.
	email, _, _ := strings.Cut(r.Header.Get(p.EmailHeader), ",")
	return proxyAssertion{
		User:  user,
		Email: strings.TrimSpace(email),
		Name:  kernel.ClipBytes(strings.TrimSpace(r.Header.Get(p.NameHeader)), 200),
	}, true
}

// proxyOwns reports whether the proxy user is linked to the account. A session
// that belongs to someone else than the person the proxy now names is not
// used: the proxy decides who is signed in.
func (s *Service) proxyOwns(ctx context.Context, user string, userID uuid.UUID) bool {
	var ok bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.user_identities
		               WHERE issuer = $1 AND subject = $2 AND user_id = $3)`,
		ssoProxyProvider, user, userID).Scan(&ok)
	if err != nil {
		slog.Default().Warn("could not check the proxy user", "err", err)
		return false
	}
	return ok
}

// ProxySignIn opens a session for the person the trusted proxy names. The
// proxy is trusted to say who the person is, so its identity attaches itself
// to the account with the same email at its first use.
func (s *Service) ProxySignIn(ctx context.Context, client Client) (SignInOutcome, error) {
	a, ok := proxyFrom(ctx)
	if !ok {
		s.auditRefusal(ctx, nil, "", client, "proxy", "untrusted_proxy")
		return SignInOutcome{}, kernel.Rejected("This request did not come through the trusted sign-in proxy.")
	}
	if ok, wait := s.perAddress.Allow("ip:" + client.IP); !ok {
		s.auditRefusal(ctx, nil, "", client, "proxy", "rate_limited")
		return SignInOutcome{}, kernel.TooMany(wait)
	}
	session, _, err := s.signInIdentity(ctx, ssoIdentity{
		Provider: ssoProxyProvider, Issuer: ssoProxyProvider, Subject: a.User,
		Email: a.Email, EmailVerified: a.Email != "", Name: a.Name,
	}, true, client, nil)
	return session, err
}
