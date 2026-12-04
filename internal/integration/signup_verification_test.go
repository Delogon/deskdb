package integration

import (
	"context"
	"net/http"
	"net/netip"
	"regexp"
	"testing"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/testutil"
)

// M4 review S1: a password sign-up proves its e-mail address before the
// account exists.

var signUpToken = regexp.MustCompile(`/verify-sign-up#(signup_[A-Za-z0-9_-]+)`)

// mailConfigured makes the server believe an SMTP server is set up. Nothing
// listens there; messages are read from the test mailbox.
func mailConfigured(cfg *kernel.Config) {
	cfg.SMTP = kernel.SMTPConfig{Host: "127.0.0.1", Port: 1, TLS: kernel.SMTPTLSNone, From: "deskdb@example.org"}
}

// ssoServerWithMail is ssoServer with an SMTP server configured.
func ssoServerWithMail(t *testing.T, configure func(*kernel.SSOConfig)) (*server, *testutil.IdentityProvider, *client) {
	t.Helper()
	return ssoServerWith(t, mailConfigured, configure)
}

func signUpAs(c *client, email, pass string) response {
	return c.send(http.MethodPost, apiPrefix+"/auth/sign-up",
		map[string]string{"email": email, "name": "Mallory", "password": pass})
}

func verifySignUp(c *client, token string) response {
	return c.send(http.MethodPost, apiPrefix+"/auth/sign-up/verify", map[string]string{"token": token})
}

func proxyOnLoopback(c *kernel.SSOConfig) {
	c.Proxy.Networks = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
}

// The takeover of the review: an attacker signs up with the victim's address;
// the victim later signs in through the trusted proxy.
func TestAnUnverifiedSignUpCannotTakeOverAProxyUser(t *testing.T) {
	s, _, ada := ssoServerWithMail(t, proxyOnLoopback)
	updateAdminSettings(ada, map[string]any{"registration.mode": "open"}).wantStatus(http.StatusOK)

	const victim = "victim@corp.example"
	attacker := s.browser()
	signUpAs(attacker, victim, "attacker-pass-123").wantStatus(http.StatusAccepted)
	if s.count(`SELECT count(*) FROM deskdb.users WHERE email = $1`, victim) != 0 {
		t.Fatal("the sign-up created an account before the address was verified")
	}
	attacker.send(http.MethodPost, apiPrefix+"/auth/sign-in",
		map[string]string{"email": victim, "password": "attacker-pass-123"}).wantStatus(http.StatusUnauthorized)

	// The victim signs in through the proxy and gets a fresh account that
	// has nothing to do with the attacker's password.
	s.browser().sendWith(http.MethodPost, apiPrefix+"/auth/proxy/sign-in", nil, proxyHeaders("victim", victim)).
		wantStatus(http.StatusOK)
	attacker.send(http.MethodPost, apiPrefix+"/auth/sign-in",
		map[string]string{"email": victim, "password": "attacker-pass-123"}).wantStatus(http.StatusUnauthorized)

	// The pending sign-up, verified after the account exists, creates nothing.
	token, n := s.mailedLink("signup_verification", victim, signUpToken)
	if n != 1 || token == "" {
		t.Fatalf("verification mail: %q, %d", token, n)
	}
	verifySignUp(s.browser(), token).wantStatus(http.StatusConflict)
	attacker.send(http.MethodPost, apiPrefix+"/auth/sign-in",
		map[string]string{"email": victim, "password": "attacker-pass-123"}).wantStatus(http.StatusUnauthorized)
	if s.count(`SELECT count(*) FROM deskdb.users WHERE email = $1`, victim) != 1 {
		t.Fatal("there is not exactly one account for the victim")
	}
}

// Even an account whose address was never proved is not linked to by e-mail.
func TestLinkByEmailNeedsAVerifiedAccount(t *testing.T) {
	s, _, _ := ssoServerWithMail(t, proxyOnLoopback)
	s.addAccount("legacy@corp.example", "Legacy")
	if _, err := s.pool.Exec(context.Background(),
		`UPDATE deskdb.users SET email_verified = false WHERE email = 'legacy@corp.example'`); err != nil {
		t.Fatal(err)
	}
	r := s.browser().sendWith(http.MethodPost, apiPrefix+"/auth/proxy/sign-in", nil, proxyHeaders("legacy", "legacy@corp.example"))
	if r.status == http.StatusOK {
		t.Fatalf("the proxy signed in as an unverified account: %s", r.body)
	}
	if s.count(`SELECT count(*) FROM deskdb.user_identities`) != 0 {
		t.Fatal("an identity was linked to an unverified account")
	}
}

func TestSignUpIsVerifiedByEMail(t *testing.T) {
	s, _, ada := ssoServerWithMail(t, nil)
	updateAdminSettings(ada, map[string]any{"registration.mode": "open"}).wantStatus(http.StatusOK)

	const email = "new@example.org"
	signUpAs(s.browser(), email, password).wantStatus(http.StatusAccepted)
	signUpAs(s.browser(), "bad", password).wantStatus(http.StatusUnprocessableEntity)
	token, n := s.mailedLink("signup_verification", email, signUpToken)
	if n != 1 || token == "" {
		t.Fatalf("verification mail: %q, %d", token, n)
	}
	if s.count(`SELECT count(*) FROM deskdb.pending_signups WHERE token_hash = convert_to($1, 'UTF8')`, token) != 0 {
		t.Fatal("the token is stored")
	}
	verifySignUp(s.browser(), "signup_nonsense-token").refused(http.StatusUnprocessableEntity, "not valid")

	verifySignUp(s.browser(), token).wantStatus(http.StatusNoContent)
	verifySignUp(s.browser(), token).refused(http.StatusUnprocessableEntity, "not valid")
	if s.count(`SELECT count(*) FROM deskdb.users WHERE email = $1 AND email_verified`, email) != 1 {
		t.Fatal("the verified account is missing or not marked verified")
	}
	s.browser().ok(http.MethodPost, apiPrefix+"/auth/sign-in", map[string]string{"email": email, "password": password}, nil)
	if audited(s, "auth.sign_up", map[string]string{"method": "password"}) != 1 {
		t.Fatal("the sign-up is not in the audit log")
	}
	// An address with an account gets no mail, and the answer does not tell.
	signUpAs(s.browser(), email, password).wantStatus(http.StatusAccepted)
	if _, n := s.mailedLink("signup_verification", email, signUpToken); n != 1 {
		t.Fatalf("%d verification mails, want 1", n)
	}
}

func TestAPendingSignUpIsReplacedAndExpires(t *testing.T) {
	s, _, ada := ssoServerWithMail(t, nil)
	updateAdminSettings(ada, map[string]any{"registration.mode": "open"}).wantStatus(http.StatusOK)
	ctx := context.Background()
	const email = "squat@example.org"
	signUpAs(s.browser(), email, "attacker-pass-123").wantStatus(http.StatusAccepted)
	old, _ := s.mailedLink("signup_verification", email, signUpToken)
	if _, err := s.pool.Exec(ctx, `UPDATE deskdb.pending_signups SET created_at = now() - interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	signUpAs(s.browser(), email, "other-pass-12345").wantStatus(http.StatusAccepted)
	if s.count(`SELECT count(*) FROM deskdb.pending_signups`) != 1 {
		t.Fatal("two pending sign-ups for one address")
	}
	verifySignUp(s.browser(), old).refused(http.StatusUnprocessableEntity, "not valid")
	fresh, _ := s.mailedLink("signup_verification", email, signUpToken)
	if _, err := s.pool.Exec(ctx, `UPDATE deskdb.pending_signups SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	verifySignUp(s.browser(), fresh).refused(http.StatusUnprocessableEntity, "not valid")
}

func TestPasswordSignUpNeedsMail(t *testing.T) {
	s, _, ada := ssoServer(t, nil) // no SMTP
	updateAdminSettings(ada, map[string]any{"registration.mode": "open"}).wantStatus(http.StatusOK)
	signUpAs(s.browser(), "x@example.org", password).refused(http.StatusConflict, "e-mail")
	var info auth_RegistrationInfo
	s.browser().ok(http.MethodGet, apiPrefix+"/auth/registration", nil, &info)
	if info.Mode != "open" || info.PasswordSignUp {
		t.Fatalf("registration: %+v", info)
	}
}
