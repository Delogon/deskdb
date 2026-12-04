package integration

import (
	"context"
	"crypto/hmac"
	"crypto/sha1" // #nosec G505 -- TOTP is HMAC-SHA1.
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/testutil"
)

// Two-factor authentication: authenticator apps, recovery codes, passkeys,
// recent sign-in for sensitive actions, and workspaces that require it.

// totpAt computes an authenticator app's code for a time step, the way a
// phone does, independently of the server's code.
func totpAt(t testing.TB, secret string, step int64) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha1.New, key)
	_ = binary.Write(mac, binary.BigEndian, uint64(step))
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", v%1_000_000)
}

// freshCode is a code the server has not seen yet: the current one, or the
// next one when the current one was used.
func freshCode(s *server, email, secret string) string {
	s.t.Helper()
	var last int64
	if err := s.pool.QueryRow(context.Background(), `
		SELECT t.last_step FROM deskdb.user_totp t JOIN deskdb.users u ON u.id = t.user_id
		WHERE u.email = $1`, email).Scan(&last); err != nil {
		s.t.Fatal(err)
	}
	step := max(time.Now().Unix()/30, last+1)
	return totpAt(s.t, secret, step)
}

// enrolTOTP sets up an authenticator app for the signed-in browser and
// returns its secret and the recovery codes that came with it.
func enrolTOTP(s *server, c *client) (string, []string) {
	s.t.Helper()
	var enrolment api.TOTPEnrolment
	c.ok(http.MethodPost, apiPrefix+"/auth/two-factor/totp", nil, &enrolment)
	var codes api.RecoveryCodes
	c.ok(http.MethodPost, apiPrefix+"/auth/two-factor/totp/confirm",
		api.TOTPConfirm{Code: totpAt(s.t, enrolment.Secret, time.Now().Unix()/30)}, &codes)
	return enrolment.Secret, codes.Codes
}

// passwordSignIn signs a fresh browser in with the password and returns it
// with the answer.
func passwordSignIn(s *server, email string) (*client, api.SignInResult) {
	s.t.Helper()
	c := s.browser()
	var result api.SignInResult
	c.ok(http.MethodPost, apiPrefix+"/auth/sign-in", map[string]string{"email": email, "password": password}, &result)
	return c, result
}

// problemType is the type of a problem details answer.
func problemType(r response) string {
	var p struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(r.body, &p)
	return p.Type
}

// age makes every session of the account look signed in an hour ago.
func age(s *server, email string) {
	s.t.Helper()
	if _, err := s.pool.Exec(context.Background(), `
		UPDATE deskdb.sessions SET authenticated_at = now() - interval '1 hour'
		WHERE user_id = (SELECT id FROM deskdb.users WHERE email = $1)`, email); err != nil {
		s.t.Fatal(err)
	}
}

func TestAuthenticatorAppSetUpAndSignIn(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()

	var status api.TwoFactorStatus
	ada.ok(http.MethodGet, apiPrefix+"/auth/two-factor", nil, &status)
	if status.Enabled || !status.TOTPAvailable || status.Session.TwoFactor ||
		!slices.Equal(status.Session.Methods, []string{"password"}) {
		t.Fatalf("a new account's status: %+v", status)
	}

	var enrolment api.TOTPEnrolment
	ada.ok(http.MethodPost, apiPrefix+"/auth/two-factor/totp", nil, &enrolment)
	if len(enrolment.Secret) != 32 || !strings.HasPrefix(enrolment.QRCode, "data:image/svg+xml;base64,") ||
		!strings.HasPrefix(enrolment.URI, "otpauth://totp/") {
		t.Fatalf("enrolment %+v", enrolment)
	}
	// The secret is stored sealed, never as it is.
	var sealed []byte
	if err := s.pool.QueryRow(context.Background(), `SELECT secret FROM deskdb.user_totp`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	raw, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(enrolment.Secret)
	if strings.Contains(string(sealed), string(raw)) {
		t.Fatal("the TOTP secret is stored in the clear")
	}

	// Until it is confirmed, the app does not count.
	_, result := passwordSignIn(s, adminEmail)
	if result.Status != "signed_in" {
		t.Fatalf("an unconfirmed app asks for a code: %+v", result)
	}
	now := time.Now().Unix() / 30
	ada.send(http.MethodPost, apiPrefix+"/auth/two-factor/totp/confirm",
		api.TOTPConfirm{Code: totpAt(t, enrolment.Secret, now+5)}).refused(http.StatusUnprocessableEntity, "does not match")
	var codes api.RecoveryCodes
	ada.ok(http.MethodPost, apiPrefix+"/auth/two-factor/totp/confirm",
		api.TOTPConfirm{Code: totpAt(t, enrolment.Secret, now)}, &codes)
	if len(codes.Codes) != 10 {
		t.Fatalf("%d recovery codes, want 10", len(codes.Codes))
	}
	if audited(s, "auth.factor_add", map[string]string{"kind": "totp"}) != 1 {
		t.Fatal("setting up the app is not in the audit log")
	}
	// The session that set it up now counts as two-factor.
	if sec := ada.session().Security; !sec.TwoFactor || !sec.HasSecondFactor {
		t.Fatalf("after setting up an app the session is %+v", sec)
	}
	// A second app cannot replace the first one silently.
	ada.send(http.MethodPost, apiPrefix+"/auth/two-factor/totp", nil).refused(http.StatusConflict, "already set up")

	// Signing in now asks for a code, and the password alone is no session.
	c, result := passwordSignIn(s, adminEmail)
	if result.Status != "second_factor_required" || result.Session != nil ||
		!slices.Equal(result.SecondFactor.Methods, []string{"totp", "recovery_code"}) {
		t.Fatalf("sign-in answered %+v", result)
	}
	c.send(http.MethodGet, apiPrefix+"/auth/session", nil).wantStatus(http.StatusUnauthorized)
	var pending api.SecondFactorChallenge
	c.ok(http.MethodGet, apiPrefix+"/auth/sign-in/second-factor", nil, &pending)
	if !slices.Contains(pending.Methods, "totp") {
		t.Fatalf("the pending sign-in offers %v", pending.Methods)
	}

	// Another browser cannot finish it.
	s.browser().send(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor",
		api.SecondFactorInput{Code: freshCode(s, adminEmail, enrolment.Secret)}).refused(http.StatusUnauthorized, "expired")

	// A wrong code is refused and audited.
	c.send(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor",
		api.SecondFactorInput{Code: totpAt(t, enrolment.Secret, now+7)}).refused(http.StatusUnauthorized, "did not work")
	if audited(s, "auth.sign_in_failed", map[string]string{"method": "totp", "reason": "mfa_invalid", "detail": "invalid_code"}) != 1 {
		t.Fatal("a wrong code is not in the audit log")
	}

	code := freshCode(s, adminEmail, enrolment.Secret)
	var info api.SessionInfo
	c.ok(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor", api.SecondFactorInput{Code: code}, &info)
	if info.User.Email != adminEmail || !info.Security.TwoFactor ||
		!slices.Equal(info.Security.Methods, []string{"password", "totp"}) {
		t.Fatalf("signed in as %+v", info)
	}
	c.session()
	if audited(s, "auth.sign_in", map[string]string{"method": "password+totp", "result": "success"}) != 1 {
		t.Fatal("the sign-in is not in the audit log")
	}

	// The same code does not work twice.
	again, _ := passwordSignIn(s, adminEmail)
	again.send(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor",
		api.SecondFactorInput{Code: code}).refused(http.StatusUnauthorized, "did not work")

	// A recovery code works once, however it is typed.
	recovery := strings.ToUpper(strings.ReplaceAll(codes.Codes[3], "-", " "))
	again.ok(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor", api.SecondFactorInput{RecoveryCode: recovery}, &info)
	if !slices.Equal(info.Security.Methods, []string{"password", "recovery_code"}) {
		t.Fatalf("signed in with a recovery code as %+v", info.Security)
	}
	third, _ := passwordSignIn(s, adminEmail)
	third.send(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor",
		api.SecondFactorInput{RecoveryCode: codes.Codes[3]}).refused(http.StatusUnauthorized, "did not work")
	third.ok(http.MethodGet, apiPrefix+"/auth/sign-in/second-factor", nil, &pending)
	ada.ok(http.MethodGet, apiPrefix+"/auth/two-factor", nil, &status)
	if !status.Enabled || !status.TOTP || status.RecoveryCodesLeft != 9 {
		t.Fatalf("after using a recovery code: %+v", status)
	}

	// New recovery codes replace the old ones.
	var fresh api.RecoveryCodes
	ada.ok(http.MethodPost, apiPrefix+"/auth/two-factor/recovery-codes", nil, &fresh)
	if audited(s, "auth.recovery_codes_replace", nil) != 1 {
		t.Fatal("replacing the recovery codes was not audited")
	}
	third.send(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor",
		api.SecondFactorInput{RecoveryCode: codes.Codes[4]}).refused(http.StatusUnauthorized, "did not work")
	third.ok(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor", api.SecondFactorInput{RecoveryCode: fresh.Codes[0]}, nil)

	// Removing the app turns two-factor off, with its recovery codes, and
	// no session counts as two-factor any longer.
	ada.send(http.MethodDelete, apiPrefix+"/auth/two-factor/totp", nil).wantStatus(http.StatusNoContent)
	ada.ok(http.MethodGet, apiPrefix+"/auth/two-factor", nil, &status)
	if status.Enabled || status.RecoveryCodesLeft != 0 || status.Session.TwoFactor {
		t.Fatalf("after removing the app: %+v", status)
	}
	if audited(s, "auth.factor_remove", map[string]string{"kind": "totp"}) != 1 {
		t.Fatal("removing the app is not in the audit log")
	}
	if _, result := passwordSignIn(s, adminEmail); result.Status != "signed_in" {
		t.Fatalf("without an app, sign-in answered %+v", result)
	}
}

func TestFiveWrongCodesEndAPendingSignIn(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.Limits.SignInPerMinute = 1000 })
	ada, _ := s.admin()
	secret, _ := enrolTOTP(s, ada)

	c, _ := passwordSignIn(s, adminEmail)
	wrong := totpAt(t, secret, time.Now().Unix()/30+9)
	for range 5 {
		c.send(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor",
			api.SecondFactorInput{Code: wrong}).refused(http.StatusUnauthorized, "did not work")
	}
	c.send(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor",
		api.SecondFactorInput{Code: freshCode(s, adminEmail, secret)}).refused(http.StatusUnauthorized, "expired")
}

func TestSecondFactorAnswersAreRateLimitedPerAccount(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.Limits.SignInPerMinute = 4 }) // a burst of two
	ada, _ := s.admin()
	secret, _ := enrolTOTP(s, ada)
	wrong := totpAt(t, secret, time.Now().Unix()/30+9)

	// Confirming the app took one answer of the burst of two, this takes
	// the other. Each browser starts its own pending sign-in; the limit is
	// the account's, so a new sign-in does not reset it.
	first, _ := passwordSignIn(s, adminEmail)
	first.send(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor",
		api.SecondFactorInput{Code: wrong}).wantStatus(http.StatusUnauthorized)
	c, _ := passwordSignIn(s, adminEmail)
	r := c.send(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor", api.SecondFactorInput{Code: wrong})
	r.wantStatus(http.StatusTooManyRequests)
	if r.header.Get("Retry-After") == "" {
		t.Error("the refusal does not say when to retry")
	}
	if audited(s, "auth.sign_in_failed", map[string]string{"method": "second_factor", "reason": "rate_limited"}) != 1 {
		t.Fatal("the rate-limited answer is not in the audit log")
	}
}

func TestPasskeysRegisterSignInAndRemove(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.Limits.SignInPerMinute = 1000 })
	ada, _ := s.admin()
	key := newAuthenticator(t, testutil.PublicOrigin)

	var options api.PasskeyOptions
	ada.ok(http.MethodPost, apiPrefix+"/auth/passkeys/options", nil, &options)
	if rp, _ := options.PublicKey["rp"].(map[string]any); rp["id"] != "localhost" {
		t.Fatalf("the relying party is %v", options.PublicKey["rp"])
	}
	var created api.PasskeyCreated
	r := ada.send(http.MethodPost, apiPrefix+"/auth/passkeys",
		api.PasskeyCreate{Name: "Laptop", Credential: key.create(options.PublicKey)})
	r.wantStatus(http.StatusCreated)
	r.into(&created)
	if created.Passkey.Name != "Laptop" || len(created.RecoveryCodes) != 10 {
		t.Fatalf("created %+v", created)
	}
	if audited(s, "auth.factor_add", map[string]string{"kind": "passkey", "name": "Laptop"}) != 1 {
		t.Fatal("adding the passkey is not in the audit log")
	}

	// A ceremony is used once.
	ada.send(http.MethodPost, apiPrefix+"/auth/passkeys",
		api.PasskeyCreate{Name: "Replay", Credential: key.create(options.PublicKey)}).refused(http.StatusConflict, "Start again")

	// The same authenticator cannot be added twice, and the options say so.
	ada.ok(http.MethodPost, apiPrefix+"/auth/passkeys/options", nil, &options)
	if excluded, _ := options.PublicKey["excludeCredentials"].([]any); len(excluded) != 1 {
		t.Fatalf("the options exclude %v", options.PublicKey["excludeCredentials"])
	}
	ada.send(http.MethodPost, apiPrefix+"/auth/passkeys",
		api.PasskeyCreate{Name: "Again", Credential: key.create(options.PublicKey)}).refused(http.StatusConflict, "already registered")

	// A second passkey, then a new name for it.
	phone := newAuthenticator(t, testutil.PublicOrigin)
	ada.ok(http.MethodPost, apiPrefix+"/auth/passkeys/options", nil, &options)
	var second api.PasskeyCreated
	ada.ok(http.MethodPost, apiPrefix+"/auth/passkeys",
		api.PasskeyCreate{Name: "Phone", Credential: phone.create(options.PublicKey)}, &second)
	if len(second.RecoveryCodes) != 0 {
		t.Fatal("a second factor replaced the recovery codes")
	}
	var renamed api.Passkey
	ada.ok(http.MethodPatch, apiPrefix+"/auth/passkeys/"+second.Passkey.ID.String(), api.PasskeyUpdate{Name: "Work phone"}, &renamed)
	if renamed.Name != "Work phone" {
		t.Fatalf("renamed to %q", renamed.Name)
	}

	// A passkey alone signs in, and counts as two factors.
	c := s.browser()
	c.ok(http.MethodPost, apiPrefix+"/auth/passkey/options", nil, &options)
	if options.PublicKey["userVerification"] != "required" {
		t.Fatalf("a passkey sign-in does not ask to verify the person: %v", options.PublicKey)
	}
	var info api.SessionInfo
	c.ok(http.MethodPost, apiPrefix+"/auth/passkey/sign-in", api.PasskeySignIn{Credential: key.get(options.PublicKey)}, &info)
	if info.User.Email != adminEmail || !info.Security.TwoFactor || !slices.Equal(info.Security.Methods, []string{"passkey"}) {
		t.Fatalf("a passkey signed in %+v", info)
	}
	if audited(s, "auth.sign_in", map[string]string{"method": "passkey", "result": "success"}) != 1 {
		t.Fatal("the passkey sign-in is not in the audit log")
	}

	// Without verifying the person, a passkey alone is not enough.
	key.verifies = false
	c = s.browser()
	c.ok(http.MethodPost, apiPrefix+"/auth/passkey/options", nil, &options)
	c.send(http.MethodPost, apiPrefix+"/auth/passkey/sign-in",
		api.PasskeySignIn{Credential: key.get(options.PublicKey)}).refused(http.StatusUnauthorized, "did not sign you in")
	key.verifies = true

	// An unknown authenticator does not sign anyone in.
	stranger := newAuthenticator(t, testutil.PublicOrigin)
	unknown := uuid.New()
	stranger.user = unknown[:]
	c = s.browser()
	c.ok(http.MethodPost, apiPrefix+"/auth/passkey/options", nil, &options)
	c.send(http.MethodPost, apiPrefix+"/auth/passkey/sign-in",
		api.PasskeySignIn{Credential: stranger.get(options.PublicKey)}).refused(http.StatusUnauthorized, "did not sign you in")

	// After a password, a passkey is the second factor.
	c, result := passwordSignIn(s, adminEmail)
	if result.Status != "second_factor_required" ||
		!slices.Equal(result.SecondFactor.Methods, []string{"passkey", "recovery_code"}) {
		t.Fatalf("sign-in answered %+v", result)
	}
	c.ok(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor/passkey", nil, &options)
	if allowed, _ := options.PublicKey["allowCredentials"].([]any); len(allowed) != 2 {
		t.Fatalf("the second factor allows %v", options.PublicKey["allowCredentials"])
	}
	c.send(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor",
		api.SecondFactorInput{Passkey: stranger.get(options.PublicKey)}).refused(http.StatusUnauthorized, "did not work")
	c.ok(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor/passkey", nil, &options)
	c.ok(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor", api.SecondFactorInput{Passkey: phone.get(options.PublicKey)}, &info)
	if !slices.Equal(info.Security.Methods, []string{"password", "passkey"}) || !info.Security.TwoFactor {
		t.Fatalf("signed in as %+v", info.Security)
	}

	// The passkeys are listed; removing them needs a recent sign-in.
	var status api.TwoFactorStatus
	ada.ok(http.MethodGet, apiPrefix+"/auth/two-factor", nil, &status)
	if len(status.Passkeys) != 2 || status.Passkeys[0].LastUsedAt == nil {
		t.Fatalf("passkeys %+v", status.Passkeys)
	}
	age(s, adminEmail)
	r = ada.send(http.MethodDelete, apiPrefix+"/auth/passkeys/"+created.Passkey.ID.String(), nil)
	r.refused(http.StatusForbidden, "Confirm it is you")
	if problemType(r) != "urn:deskdb:problem:reauthentication-required" {
		t.Fatalf("the refusal's type is %q", problemType(r))
	}
	// Confirming with a passkey makes it recent again.
	ada.ok(http.MethodPost, apiPrefix+"/auth/reauthenticate/options", nil, &options)
	var sec api.SessionSecurity
	ada.ok(http.MethodPost, apiPrefix+"/auth/reauthenticate", api.ReauthenticateInput{Passkey: key.get(options.PublicKey)}, &sec)
	if time.Until(sec.RecentUntil) < 14*time.Minute {
		t.Fatalf("recent until %v", sec.RecentUntil)
	}
	ada.send(http.MethodDelete, apiPrefix+"/auth/passkeys/"+created.Passkey.ID.String(), nil).wantStatus(http.StatusNoContent)
	ada.send(http.MethodDelete, apiPrefix+"/auth/passkeys/"+second.Passkey.ID.String(), nil).wantStatus(http.StatusNoContent)
	if audited(s, "auth.factor_remove", map[string]string{"kind": "passkey", "lastFactor": "true"}) != 1 {
		t.Fatal("removing the last passkey is not in the audit log")
	}
	c = s.browser()
	c.ok(http.MethodPost, apiPrefix+"/auth/passkey/options", nil, &options)
	c.send(http.MethodPost, apiPrefix+"/auth/passkey/sign-in",
		api.PasskeySignIn{Credential: key.get(options.PublicKey)}).refused(http.StatusUnauthorized, "did not sign you in")
}

func TestSensitiveActionsNeedARecentSignIn(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.Limits.SignInPerMinute = 1000 })
	ada, ws := s.admin()
	age(s, adminEmail)

	token := api.APITokenCreate{Name: "CI", ExpiresInDays: 7,
		Scopes: []api.TokenScope{{WorkspaceID: ws.ID, Access: "read"}}}
	for _, r := range []response{
		ada.send(http.MethodPost, apiPrefix+"/tokens", token),
		ada.send(http.MethodPost, apiPrefix+"/auth/two-factor/totp", nil),
		ada.send(http.MethodPost, apiPrefix+"/auth/passkeys/options", nil),
	} {
		r.refused(http.StatusForbidden, "Confirm it is you")
		if problemType(r) != "urn:deskdb:problem:reauthentication-required" {
			t.Fatalf("the refusal's type is %q", problemType(r))
		}
	}

	// A wrong password does not confirm anything, and is audited.
	ada.send(http.MethodPost, apiPrefix+"/auth/reauthenticate",
		api.ReauthenticateInput{Password: "not the password"}).refused(http.StatusUnauthorized, "not right")
	if audited(s, "auth.reauthenticate", map[string]string{"result": "refused"}) != 1 {
		t.Fatal("the refused confirmation is not in the audit log")
	}
	var sec api.SessionSecurity
	ada.ok(http.MethodPost, apiPrefix+"/auth/reauthenticate", api.ReauthenticateInput{Password: password}, &sec)
	ada.send(http.MethodPost, apiPrefix+"/tokens", token).wantStatus(http.StatusCreated)

	// With an authenticator app, its code confirms too; a recovery code
	// does not.
	secret, codes := enrolTOTP(s, ada)
	age(s, adminEmail)
	ada.send(http.MethodPost, apiPrefix+"/auth/reauthenticate",
		api.ReauthenticateInput{RecoveryCode: codes[0]}).refused(http.StatusUnprocessableEntity, "Recovery codes")
	ada.ok(http.MethodPost, apiPrefix+"/auth/reauthenticate",
		api.ReauthenticateInput{Code: freshCode(s, adminEmail, secret)}, &sec)
	ada.send(http.MethodDelete, apiPrefix+"/auth/two-factor/totp", nil).wantStatus(http.StatusNoContent)

	// Tokens never manage factors.
	bot := s.withToken(createToken(ada, "bot", authz.AccessWrite, ws.ID).Secret)
	bot.send(http.MethodGet, apiPrefix+"/auth/two-factor", nil).wantStatus(http.StatusForbidden)
	bot.send(http.MethodPost, apiPrefix+"/auth/reauthenticate", api.ReauthenticateInput{Password: password}).
		wantStatus(http.StatusForbidden)
}

func TestOwnersCanRequireTwoFactor(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.Limits.SignInPerMinute = 1000 })
	ada, ws := s.admin()
	bob := s.member(ws.ID, "bob@example.org", "Bob", authz.RoleAdmin)
	bobSecret0 := createToken(bob, "bob's", authz.AccessWrite, ws.ID).Secret
	bobToken := s.withToken(bobSecret0)
	carol := s.member(ws.ID, "carol@example.org", "Carol", authz.RoleEditor)
	base := createBase(ada, ws.ID, "Projects")
	table := firstTable(ada, base.ID)

	security := url("workspaces", ws.ID.String(), "security")
	// An admin may not; an owner must have a second factor first.
	bob.send(http.MethodPut, security, api.WorkspaceSecurity{RequireTwoFactor: true}).wantStatus(http.StatusForbidden)
	ada.send(http.MethodPut, security, api.WorkspaceSecurity{RequireTwoFactor: true}).refused(http.StatusConflict, "second factor yourself")
	enrolTOTP(s, ada)
	var info api.WorkspaceInfo
	ada.ok(http.MethodPut, security, api.WorkspaceSecurity{RequireTwoFactor: true}, &info)
	if !info.RequireTwoFactor {
		t.Fatalf("workspace %+v", info)
	}
	if audited(s, "workspace.security_update", map[string]string{"requireTwoFactor": "true"}) != 1 {
		t.Fatal("the change is not in the audit log")
	}

	// Bob, signed in with a password only, is turned away from everything
	// in the workspace, and told why; the session still lists it.
	for _, r := range []response{
		bob.send(http.MethodGet, url("workspaces", ws.ID.String()), nil),
		bob.send(http.MethodGet, url("bases", base.ID.String()), nil),
		bob.send(http.MethodGet, url("workspaces", ws.ID.String(), "members"), nil),
		bobToken.send(http.MethodGet, url("workspaces", ws.ID.String()), nil),
		// Inside a base the member's base role is read; the requirement
		// holds there too.
		carol.send(http.MethodGet, url("tables", table.ID.String()), nil),
	} {
		r.refused(http.StatusForbidden, "requires two-factor authentication")
		if problemType(r) != "urn:deskdb:problem:two-factor-required" {
			t.Fatalf("the refusal's type is %q", problemType(r))
		}
	}
	session := bob.session()
	if len(session.Workspaces) != 1 || !session.Workspaces[0].RequireTwoFactor || session.Security.TwoFactor {
		t.Fatalf("bob's session %+v", session)
	}
	// A stranger still learns nothing.
	s.stranger("eve@example.org", "Eve").send(http.MethodGet, url("workspaces", ws.ID.String()), nil).
		wantStatus(http.StatusNotFound)

	// Setting up an app lets bob in, in this session and in a new one.
	bobSecret, _ := enrolTOTP(s, bob)
	bob.ok(http.MethodGet, url("workspaces", ws.ID.String()), nil, &info)
	c, _ := passwordSignIn(s, "bob@example.org")
	c.ok(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor",
		api.SecondFactorInput{Code: freshCode(s, "bob@example.org", bobSecret)}, nil)
	c.ok(http.MethodGet, url("bases", base.ID.String()), nil, nil)
	// A token made before still is not; a token made now is.
	bobToken.send(http.MethodGet, url("workspaces", ws.ID.String()), nil).wantStatus(http.StatusForbidden)
	newToken := createToken(bob, "bob's new", authz.AccessWrite, ws.ID).Secret
	s.withToken(newToken).ok(http.MethodGet, url("workspaces", ws.ID.String()), nil, nil)

	// The same holds for a token's realtime feed.
	for _, tc := range []struct {
		secret string
		want   string
	}{{bobSecret0, api.MsgError}, {newToken, api.MsgSubscribed}} {
		conn := openLive(t, s, tokenTicket(t, s, tc.secret))
		conn.expect(api.MsgReady)
		conn.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceTable, ID: table.ID.String()})
		m := conn.expectAnswer()
		if m.Type != tc.want || (m.Type == api.MsgError && m.Code != api.CodeForbidden) {
			t.Fatalf("subscribing with a token: %+v", m)
		}
	}

	// The last factor cannot go while the workspace requires one.
	bob.send(http.MethodDelete, apiPrefix+"/auth/two-factor/totp", nil).refused(http.StatusConflict, "requires two-factor")

	// Turning the requirement off needs no second factor of anyone.
	ada.ok(http.MethodPut, security, api.WorkspaceSecurity{RequireTwoFactor: false}, &info)
	bobToken.ok(http.MethodGet, url("workspaces", ws.ID.String()), nil, nil)
	bob.send(http.MethodDelete, apiPrefix+"/auth/two-factor/totp", nil).wantStatus(http.StatusNoContent)
}

func TestSingleSignOnAsksForTheSecondFactor(t *testing.T) {
	s, idp, ada := ssoServer(t, func(c *kernel.SSOConfig) {
		c.LinkByEmail = true
		c.Proxy.Networks = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}
	})
	secret, _ := enrolTOTP(s, ada)

	idp.SignIn(testutil.Person{Subject: "ada-at-idp", Email: adminEmail, EmailVerified: true})
	c := s.browser()
	_, landed := c.ssoSignIn("oidc")
	if landed.Path != "/sign-in" || landed.Query().Get("step") != "second-factor" {
		t.Fatalf("landed on %s, want the second-factor step", landed)
	}
	c.send(http.MethodGet, apiPrefix+"/auth/session", nil).wantStatus(http.StatusUnauthorized)
	var info api.SessionInfo
	c.ok(http.MethodPost, apiPrefix+"/auth/sign-in/second-factor",
		api.SecondFactorInput{Code: freshCode(s, adminEmail, secret)}, &info)
	if !slices.Equal(info.Security.Methods, []string{"sso:oidc", "totp"}) || !info.Security.TwoFactor {
		t.Fatalf("signed in as %+v", info.Security)
	}

	// The trusted proxy asks for it as well.
	p := s.browser()
	var result api.SignInResult
	r := p.sendWith(http.MethodPost, apiPrefix+"/auth/proxy/sign-in", nil, proxyHeaders("ada", adminEmail))
	r.wantStatus(http.StatusOK)
	r.into(&result)
	if result.Status != "second_factor_required" {
		t.Fatalf("the proxy sign-in answered %+v", result)
	}
}

func TestWithoutASecretKeyThereAreNoAuthenticatorApps(t *testing.T) {
	s := startWithKeys(t, nil, nil)
	ada, _ := s.admin()
	var status api.TwoFactorStatus
	ada.ok(http.MethodGet, apiPrefix+"/auth/two-factor", nil, &status)
	if status.TOTPAvailable {
		t.Fatal("authenticator apps are offered without a secret key")
	}
	ada.send(http.MethodPost, apiPrefix+"/auth/two-factor/totp", nil).refused(http.StatusConflict, "DESKDB_SECRET_KEY")
	// Passkeys need no secret key.
	var options api.PasskeyOptions
	ada.ok(http.MethodPost, apiPrefix+"/auth/passkeys/options", nil, &options)
}
