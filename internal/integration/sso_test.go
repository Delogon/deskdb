package integration

import (
	"context"
	"net/http"
	"net/netip"
	neturl "net/url"
	"strconv"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/testutil"
)

// Single sign-on, against a local OpenID Connect provider that signs in
// whoever it is told to.

// ssoServer starts a server with the provider configured as the generic
// OpenID Connect provider and as GitHub, and the first admin signed in.
func ssoServer(t *testing.T, configure func(*kernel.SSOConfig)) (*server, *testutil.IdentityProvider, *client) {
	t.Helper()
	return ssoServerWith(t, nil, configure)
}

// ssoServerWith is ssoServer that also lets the test change the whole
// configuration.
func ssoServerWith(t *testing.T, more func(*kernel.Config), configure func(*kernel.SSOConfig)) (*server, *testutil.IdentityProvider, *client) {
	t.Helper()
	idp := testutil.NewIdentityProvider(t)
	s := startConfigured(t, func(cfg *kernel.Config) {
		if more != nil {
			more(cfg)
		}
		cfg.SSO.Providers = []kernel.SSOProvider{
			{
				ID: "oidc", Kind: kernel.SSOKindOIDC, Name: "Company login", Issuer: idp.URL,
				ClientID: idp.ClientID, ClientSecret: idp.ClientSecret, Scopes: []string{"openid", "email", "profile"},
			},
			{
				ID: "github", Kind: kernel.SSOKindGitHub, Name: "GitHub", Issuer: idp.URL, APIURL: idp.URL + "/api/v3",
				ClientID: idp.ClientID, ClientSecret: idp.ClientSecret, Scopes: []string{"read:user", "user:email"},
			},
		}
		for _, p := range cfg.SSO.Providers {
			idp.RegisterRedirect(cfg.PublicOrigin + apiPrefix + "/auth/sso/" + p.ID + "/callback")
		}
		cfg.SSO.Proxy = kernel.ProxyAuthConfig{UserHeader: "Remote-User", EmailHeader: "Remote-Email", NameHeader: "Remote-Name"}
		if configure != nil {
			configure(&cfg.SSO)
		}
	})
	ada, _ := s.admin()
	return s, idp, ada
}

// noFollow is the browser's HTTP client that stops at every redirect.
func (c *client) noFollow() *http.Client {
	h := *c.http
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &h
}

// redirectFrom requests a URL and returns where it redirects to.
func (c *client) redirectFrom(target string) *neturl.URL {
	c.t.Helper()
	resp, err := c.noFollow().Get(target)
	if err != nil {
		c.t.Fatalf("GET %s: %v", target, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		c.t.Fatalf("GET %s: status %d, want a redirect", target, resp.StatusCode)
	}
	loc, err := neturl.Parse(resp.Header.Get("Location"))
	if err != nil {
		c.t.Fatal(err)
	}
	return loc
}

// toServer points a URL on the web app's origin at the test server, where
// the app's proxy would send it.
func (c *client) toServer(u *neturl.URL) string {
	return c.base + u.RequestURI()
}

// ssoFlow walks the browser through the provider: from where sign-in starts,
// to the provider, back to the callback. It returns the callback URL and
// where the callback sent the browser in the end.
func (c *client) ssoFlow(start string) (callback string, landed *neturl.URL) {
	c.t.Helper()
	atProvider := c.redirectFrom(start)
	back := c.redirectFrom(atProvider.String())
	callback = c.toServer(back)
	return callback, c.redirectFrom(callback)
}

// linkFlow walks a signed-in browser through linking, from the provider's
// address the link endpoint answered with.
func (c *client) linkFlow(atProvider string) (landed *neturl.URL) {
	c.t.Helper()
	back := c.redirectFrom(atProvider)
	return c.redirectFrom(c.toServer(back))
}

// ssoSignIn signs the browser in through a provider.
func (c *client) ssoSignIn(provider string) (callback string, landed *neturl.URL) {
	c.t.Helper()
	return c.ssoFlow(c.base + apiPrefix + "/auth/sso/" + provider + "/start")
}

// wantLanding asserts where the browser ended up, and the error it was given.
func wantLanding(t *testing.T, landed *neturl.URL, path, wantError string) {
	t.Helper()
	if landed.Path != path || landed.Query().Get("error") != wantError {
		t.Fatalf("landed on %s, want %s with error %q", landed, path, wantError)
	}
}

// audited counts the audit events with the action whose details contain all
// of the given key and value pairs.
func audited(s *server, action string, details map[string]string) int {
	s.t.Helper()
	q := `SELECT count(*) FROM deskdb.audit_events WHERE action = $1`
	args := []any{action}
	for k, v := range details {
		args = append(args, k, v)
		q += " AND details->>$" + strconv.Itoa(len(args)-1) + " = $" + strconv.Itoa(len(args))
	}
	var n int
	if err := s.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		s.t.Fatalf("count audit events: %v", err)
	}
	return n
}

func countUsers(s *server) int {
	s.t.Helper()
	var n int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM deskdb.users`).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

func TestSignInOptionsListTheConfiguredProviders(t *testing.T) {
	s, _, _ := ssoServer(t, nil)
	var opts api.SignInOptions
	s.browser().ok(http.MethodGet, apiPrefix+"/auth/providers", nil, &opts)
	if len(opts.Providers) != 2 || opts.Providers[0].ID != "oidc" || opts.Providers[0].Name != "Company login" ||
		opts.Providers[1].ID != "github" || opts.Proxy {
		t.Fatalf("sign-in options %+v", opts)
	}
}

func TestWithoutConfigurationThereIsOnlyThePassword(t *testing.T) {
	plain := start(t)
	var opts api.SignInOptions
	plain.browser().ok(http.MethodGet, apiPrefix+"/auth/providers", nil, &opts)
	if len(opts.Providers) != 0 || opts.Proxy {
		t.Fatalf("unconfigured sign-in options %+v", opts)
	}
	b := plain.browser()
	wantLanding(t, b.redirectFrom(b.base+apiPrefix+"/auth/sso/oidc/start"), "/sign-in", "unknown_provider")
}

func TestAnAllowedDomainOpensAnAccountThroughOpenIDConnect(t *testing.T) {
	s, idp, _ := ssoServer(t, func(c *kernel.SSOConfig) { c.AllowedDomains = []string{"example.com"} })
	idp.SignIn(testutil.Person{Subject: "u-1", Email: "Grace@Example.com", EmailVerified: true, Name: "Grace"})

	grace := s.browser()
	_, landed := grace.ssoSignIn("oidc")
	wantLanding(t, landed, "/", "")
	session := grace.session()
	if session.User.Email != "grace@example.com" || session.User.Name != "Grace" || session.User.IsAdmin {
		t.Fatalf("signed in as %+v", session.User)
	}
	if audited(s, "auth.sign_up", map[string]string{"method": "sso:oidc"}) != 1 ||
		audited(s, "auth.identity_link", map[string]string{"proof": "registration"}) != 1 ||
		audited(s, "auth.sign_in", map[string]string{"method": "sso:oidc", "result": "success"}) != 1 {
		t.Fatal("the sign-up, link and sign-in are not all in the audit log")
	}

	// The next sign-in finds the same account.
	again := s.browser()
	again.ssoSignIn("oidc")
	if again.session().User.ID != session.User.ID || countUsers(s) != 2 {
		t.Fatal("a second sign-in did not reach the same account")
	}

	// An account made this way has no password to sign in with.
	s.browser().send(http.MethodPost, apiPrefix+"/auth/sign-in",
		map[string]string{"email": "grace@example.com", "password": ""}).wantStatus(http.StatusUnprocessableEntity)
	s.browser().send(http.MethodPost, apiPrefix+"/auth/sign-in",
		map[string]string{"email": "grace@example.com", "password": "anything at all"}).refused(http.StatusUnauthorized, "incorrect")
}

func TestRegistrationIsClosedToOtherDomainsAndByDefault(t *testing.T) {
	for name, domains := range map[string][]string{"default": nil, "other domain": {"example.net"}} {
		t.Run(name, func(t *testing.T) {
			s, idp, _ := ssoServer(t, func(c *kernel.SSOConfig) { c.AllowedDomains = domains })
			idp.SignIn(testutil.Person{Subject: "u-1", Email: "grace@example.com", EmailVerified: true})
			c := s.browser()
			_, landed := c.ssoSignIn("oidc")
			wantLanding(t, landed, "/sign-in", "registration_closed")
			c.send(http.MethodGet, apiPrefix+"/auth/session", nil).wantStatus(http.StatusUnauthorized)
			if countUsers(s) != 1 {
				t.Fatal("an account was created")
			}
			if audited(s, "auth.sign_in_failed", map[string]string{"result": "refused", "reason": "registration_closed"}) != 1 {
				t.Fatal("the refusal is not in the audit log")
			}
		})
	}
}

func TestAnUnverifiedEmailIsRefused(t *testing.T) {
	s, idp, _ := ssoServer(t, func(c *kernel.SSOConfig) {
		c.AllowedDomains = []string{"example.com", "example.org"}
		c.LinkByEmail = true
	})
	for _, email := range []string{"grace@example.com", adminEmail, ""} {
		idp.SignIn(testutil.Person{Subject: "u-" + email, Email: email, EmailVerified: false})
		_, landed := s.browser().ssoSignIn("oidc")
		wantLanding(t, landed, "/sign-in", "unverified_email")
	}
	if countUsers(s) != 1 || audited(s, "auth.identity_link", nil) != 0 {
		t.Fatal("an unverified email created or linked an account")
	}
}

func TestAProviderCannotTakeOverAnAccountByEmailWithoutProof(t *testing.T) {
	s, idp, ada := ssoServer(t, nil)
	idp.SignIn(testutil.Person{Subject: "ada-at-idp", Email: adminEmail, EmailVerified: true, Name: "Ada"})

	// Someone at the provider with the admin's email is not the admin yet.
	_, landed := s.browser().ssoSignIn("oidc")
	wantLanding(t, landed, "/sign-in", "link_required")

	// The admin, signed in, links the identity.
	var link api.LinkStart
	ada.ok(http.MethodPost, apiPrefix+"/auth/identities/oidc", nil, &link)
	landed = ada.linkFlow(link.RedirectURL)
	if landed.Path != "/" || landed.Query().Get("linked") != "Company login" || landed.Query().Get("account") != "identities" {
		t.Fatalf("landed on %s after linking", landed)
	}
	if audited(s, "auth.identity_link", map[string]string{"proof": "signed_in", "provider": "oidc"}) != 1 {
		t.Fatal("the link is not in the audit log")
	}

	// From now on the provider signs the admin in.
	c := s.browser()
	_, landed = c.ssoSignIn("oidc")
	wantLanding(t, landed, "/", "")
	if c.session().User.Email != adminEmail {
		t.Fatal("the linked identity did not sign in the admin")
	}

	// The same identity cannot be linked to a second account.
	other := s.stranger("bob@example.org", "Bob")
	other.ok(http.MethodPost, apiPrefix+"/auth/identities/oidc", nil, &link)
	landed = other.linkFlow(link.RedirectURL)
	if landed.Query().Get("error") != "identity_in_use" {
		t.Fatalf("landed on %s, want identity_in_use", landed)
	}
}

func TestLinkByEmailAttachesAVerifiedEmail(t *testing.T) {
	s, idp, _ := ssoServer(t, func(c *kernel.SSOConfig) { c.LinkByEmail = true })
	idp.SignIn(testutil.Person{Subject: "ada-at-idp", Email: "ADMIN@example.org", EmailVerified: true})
	c := s.browser()
	_, landed := c.ssoSignIn("oidc")
	wantLanding(t, landed, "/", "")
	if c.session().User.Email != adminEmail || countUsers(s) != 1 {
		t.Fatal("the verified email did not reach the admin's account")
	}
	if audited(s, "auth.identity_link", map[string]string{"proof": "verified_email"}) != 1 {
		t.Fatal("the link is not in the audit log")
	}
}

func TestACallbackWorksOnceAndOnlyInItsOwnBrowser(t *testing.T) {
	s, idp, _ := ssoServer(t, func(c *kernel.SSOConfig) { c.AllowedDomains = []string{"example.com"} })
	idp.SignIn(testutil.Person{Subject: "u-1", Email: "grace@example.com", EmailVerified: true})

	c := s.browser()
	callback, landed := c.ssoSignIn("oidc")
	wantLanding(t, landed, "/", "")

	// The same callback again, as an attacker who saw the URL would send it.
	wantLanding(t, s.browser().redirectFrom(callback), "/sign-in", "invalid_state")
	// Or the browser itself, now signed in: it is shown the error in its
	// account settings.
	wantLanding(t, c.redirectFrom(callback), "/", "invalid_state")

	// A callback started in one browser and finished in another: someone
	// trying to sign a victim into the attacker's account.
	attacker := s.browser()
	atProvider := attacker.redirectFrom(attacker.base + apiPrefix + "/auth/sso/oidc/start")
	back := attacker.redirectFrom(atProvider.String())
	victim := s.browser()
	wantLanding(t, victim.redirectFrom(victim.toServer(back)), "/sign-in", "invalid_state")
	victim.send(http.MethodGet, apiPrefix+"/auth/session", nil).wantStatus(http.StatusUnauthorized)

	// A state of the other provider is not accepted either.
	q := back.Query()
	wrong := attacker.base + apiPrefix + "/auth/sso/github/callback?" + q.Encode()
	wantLanding(t, attacker.redirectFrom(wrong), "/sign-in", "invalid_state")

	if audited(s, "auth.sign_in_failed", map[string]string{"reason": "invalid_state"}) != 4 {
		t.Fatal("the refused callbacks are not all in the audit log")
	}
}

func TestAnIDTokenMustBeForThisClientAndThisSignIn(t *testing.T) {
	s, idp, _ := ssoServer(t, func(c *kernel.SSOConfig) { c.AllowedDomains = []string{"example.com"} })
	idp.SignIn(testutil.Person{Subject: "u-1", Email: "grace@example.com", EmailVerified: true})

	idp.AddressTokensTo("another-application")
	_, landed := s.browser().ssoSignIn("oidc")
	wantLanding(t, landed, "/sign-in", "provider_error")

	idp.AddressTokensTo("")
	idp.UseNonce("a-nonce-from-another-sign-in")
	_, landed = s.browser().ssoSignIn("oidc")
	wantLanding(t, landed, "/sign-in", "provider_error")

	if countUsers(s) != 1 {
		t.Fatal("a refused token created an account")
	}
}

func TestTheProviderSayingNoEndsTheSignIn(t *testing.T) {
	s, _, _ := ssoServer(t, nil)
	c := s.browser()
	atProvider := c.redirectFrom(c.base + apiPrefix + "/auth/sso/oidc/start")
	back, _ := neturl.Parse(atProvider.Query().Get("redirect_uri"))
	q := neturl.Values{"state": {atProvider.Query().Get("state")}, "error": {"access_denied"}}
	back.RawQuery = q.Encode()
	wantLanding(t, c.redirectFrom(c.toServer(back)), "/sign-in", "provider_error")
}

func TestGitHubSignsInWithItsVerifiedPrimaryEmail(t *testing.T) {
	s, idp, _ := ssoServer(t, func(c *kernel.SSOConfig) { c.AllowedDomains = []string{"example.com"} })

	idp.SignIn(testutil.Person{Subject: "octo", GitHubID: 42, Email: "octo@example.com", EmailVerified: false})
	_, landed := s.browser().ssoSignIn("github")
	wantLanding(t, landed, "/sign-in", "unverified_email")

	idp.SignIn(testutil.Person{Subject: "octo", GitHubID: 42, Email: "octo@example.com", EmailVerified: true})
	c := s.browser()
	_, landed = c.ssoSignIn("github")
	wantLanding(t, landed, "/", "")
	if u := c.session().User; u.Email != "octo@example.com" || u.Name != "octo" {
		t.Fatalf("signed in as %+v", u)
	}

	// The GitHub user id is the identity, so a changed email still signs in.
	idp.SignIn(testutil.Person{Subject: "octo", GitHubID: 42, Email: "octo@example.org", EmailVerified: true})
	again := s.browser()
	again.ssoSignIn("github")
	if again.session().User.Email != "octo@example.com" || countUsers(s) != 2 {
		t.Fatal("the same GitHub user reached another account")
	}
}

func TestUnlinkingKeepsOneWayToSignIn(t *testing.T) {
	s, idp, ada := ssoServer(t, func(c *kernel.SSOConfig) { c.AllowedDomains = []string{"example.com"} })
	idp.SignIn(testutil.Person{Subject: "u-1", GitHubID: 7, Email: "grace@example.com", EmailVerified: true})
	grace := s.browser()
	grace.ssoSignIn("oidc")

	var ids api.AccountIdentities
	grace.ok(http.MethodGet, apiPrefix+"/auth/identities", nil, &ids)
	if ids.HasPassword || len(ids.Identities) != 1 || ids.Identities[0].Unlinkable || len(ids.Available) != 2 {
		t.Fatalf("identities %+v", ids)
	}
	first := ids.Identities[0]
	grace.send(http.MethodDelete, apiPrefix+"/auth/identities/"+first.ID.String(), nil).
		refused(http.StatusConflict, "only way left")

	// With GitHub linked too, the first one may go.
	var link api.LinkStart
	grace.ok(http.MethodPost, apiPrefix+"/auth/identities/github", nil, &link)
	grace.linkFlow(link.RedirectURL)
	grace.ok(http.MethodGet, apiPrefix+"/auth/identities", nil, &ids)
	if len(ids.Identities) != 2 || !ids.Identities[0].Unlinkable || !ids.Identities[1].Unlinkable {
		t.Fatalf("identities %+v", ids)
	}
	grace.send(http.MethodDelete, apiPrefix+"/auth/identities/"+first.ID.String(), nil).wantStatus(http.StatusNoContent)
	if audited(s, "auth.identity_unlink", map[string]string{"provider": "oidc"}) != 1 {
		t.Fatal("the unlink is not in the audit log")
	}
	grace.ok(http.MethodGet, apiPrefix+"/auth/identities", nil, &ids)
	if len(ids.Identities) != 1 || ids.Identities[0].Provider != "github" || ids.Identities[0].Unlinkable {
		t.Fatalf("identities after unlinking %+v", ids)
	}

	// Nobody else's identity can be unlinked: it is not found.
	ada.send(http.MethodDelete, apiPrefix+"/auth/identities/"+ids.Identities[0].ID.String(), nil).
		wantStatus(http.StatusNotFound)

	// Someone with a password may unlink their only identity.
	idp.SignIn(testutil.Person{Subject: "ada", Email: adminEmail, EmailVerified: true})
	ada.ok(http.MethodPost, apiPrefix+"/auth/identities/oidc", nil, &link)
	ada.linkFlow(link.RedirectURL)
	ada.ok(http.MethodGet, apiPrefix+"/auth/identities", nil, &ids)
	if !ids.HasPassword || len(ids.Identities) != 1 || !ids.Identities[0].Unlinkable {
		t.Fatalf("the admin's identities %+v", ids)
	}
	ada.send(http.MethodDelete, apiPrefix+"/auth/identities/"+ids.Identities[0].ID.String(), nil).wantStatus(http.StatusNoContent)
}

func TestLinkingNeedsASession(t *testing.T) {
	s, _, _ := ssoServer(t, nil)
	s.browser().send(http.MethodPost, apiPrefix+"/auth/identities/oidc", nil).wantStatus(http.StatusUnauthorized)
	s.browser().send(http.MethodGet, apiPrefix+"/auth/identities", nil).wantStatus(http.StatusUnauthorized)
}

// proxyHeaders are what a proxy that signed in the person sends.
func proxyHeaders(user, email string) http.Header {
	return http.Header{
		"Origin": {testutil.PublicOrigin}, "Sec-Fetch-Site": {"same-origin"},
		"Remote-User": {user}, "Remote-Email": {email}, "Remote-Name": {"Proxied " + user},
	}
}

func TestATrustedProxySignsInThePersonItNames(t *testing.T) {
	s, _, _ := ssoServer(t, func(c *kernel.SSOConfig) {
		c.Proxy.Networks = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
		c.AllowedDomains = []string{"example.com"}
	})

	c := s.browser()
	var opts api.SignInOptions
	r := c.sendWith(http.MethodGet, apiPrefix+"/auth/providers", nil, proxyHeaders("ada", adminEmail))
	r.wantStatus(http.StatusOK)
	r.into(&opts)
	if !opts.Proxy {
		t.Fatal("the sign-in options do not offer the proxy")
	}
	var result api.SignInResult
	r = c.sendWith(http.MethodPost, apiPrefix+"/auth/proxy/sign-in", nil, proxyHeaders("ada", adminEmail))
	r.wantStatus(http.StatusOK)
	r.into(&result)
	if result.Session == nil || result.Session.User.Email != adminEmail {
		t.Fatalf("the proxy signed in %+v", result)
	}
	if audited(s, "auth.sign_in", map[string]string{"method": "sso:proxy", "result": "success"}) != 1 ||
		audited(s, "auth.identity_link", map[string]string{"provider": "proxy", "proof": "verified_email"}) != 1 {
		t.Fatal("the proxy sign-in is not in the audit log")
	}
	c.sendWith(http.MethodGet, apiPrefix+"/auth/session", nil, proxyHeaders("ada", adminEmail)).wantStatus(http.StatusOK)

	// When the proxy names someone else, the session in the browser no
	// longer counts.
	c.sendWith(http.MethodGet, apiPrefix+"/auth/session", nil, proxyHeaders("mallory", "mallory@example.org")).
		wantStatus(http.StatusUnauthorized)

	// A new person in an allowed domain gets an account.
	n := s.browser()
	r = n.sendWith(http.MethodPost, apiPrefix+"/auth/proxy/sign-in", nil, proxyHeaders("grace", "grace@example.com"))
	r.wantStatus(http.StatusOK)
	result = api.SignInResult{}
	r.into(&result)
	if result.Session == nil || result.Session.User.Name != "Proxied grace" {
		t.Fatalf("the proxy signed in %+v", result)
	}
}

func TestProxyHeadersFromElsewhereAreIgnored(t *testing.T) {
	s, _, _ := ssoServer(t, func(c *kernel.SSOConfig) {
		// The proxy is somewhere else; this test connects from 127.0.0.1.
		c.Proxy.Networks = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
		c.LinkByEmail = true
	})

	c := s.browser()
	var opts api.SignInOptions
	r := c.sendWith(http.MethodGet, apiPrefix+"/auth/providers", nil, proxyHeaders("ada", adminEmail))
	r.into(&opts)
	if opts.Proxy {
		t.Fatal("headers from an untrusted address made the proxy available")
	}
	// Claiming to have come through the proxy does not help either.
	h := proxyHeaders("ada", adminEmail)
	h.Set("X-Forwarded-For", "10.0.0.5")
	c.sendWith(http.MethodPost, apiPrefix+"/auth/proxy/sign-in", nil, h).refused(http.StatusUnauthorized, "trusted sign-in proxy")
	c.send(http.MethodGet, apiPrefix+"/auth/session", nil).wantStatus(http.StatusUnauthorized)

	// Nor do the headers change who a signed-in person is.
	bob := s.stranger("bob@example.org", "Bob")
	r = bob.sendWith(http.MethodGet, apiPrefix+"/auth/session", nil, proxyHeaders("ada", adminEmail))
	var session api.SessionInfo
	r.wantStatus(http.StatusOK)
	r.into(&session)
	if session.User.Email != "bob@example.org" {
		t.Fatalf("proxy headers from an untrusted address made the session %s", session.User.Email)
	}
	if audited(s, "auth.sign_in_failed", map[string]string{"method": "proxy", "reason": "untrusted_proxy"}) != 1 {
		t.Fatal("the refused proxy sign-in is not in the audit log")
	}
}
