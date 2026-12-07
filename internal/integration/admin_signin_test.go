package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/settings"
)

// M5-S11: admin sign-in defaults. A second factor for instance admins, the
// block list of common passwords, the idle timeout of admin sessions, recent
// sign-in for more admin actions, and security.txt.

const enrolmentRequiredType = "urn:deskdb:problem:second-factor-enrolment-required"

// requireAdminSecondFactor turns the requirement back on: the harness starts
// servers with it off, because most tests are not about it. The setting's
// default is on.
func requireAdminSecondFactor(s *server) {
	s.t.Helper()
	if _, err := s.pool.Exec(context.Background(), `DELETE FROM deskdb.instance_settings WHERE key = $1`, settings.KeyAdminRequireSecondFactor); err != nil {
		s.t.Fatal(err)
	}
	s.app.Settings.Reload()
}

func TestAnAdminWithoutASecondFactorCanOnlyEnrol(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	requireAdminSecondFactor(s)

	var info api.SessionInfo
	ada.ok(http.MethodGet, apiPrefix+"/auth/session", nil, &info)
	if !info.Security.EnrolmentRequired || info.Security.HasSecondFactor {
		t.Fatalf("security of an admin without a factor: %+v", info.Security)
	}

	// Everything else is refused with a problem the web app recognises, the
	// admin API included.
	for _, path := range []string{
		apiPrefix + "/workspaces", adminURL("users"), adminURL("recovery-kit"), adminURL("recovery-kit", "show"), apiPrefix + "/tokens",
	} {
		r := ada.send(http.MethodGet, path, nil)
		if r.status != http.StatusForbidden || problemType(r) != enrolmentRequiredType {
			t.Errorf("GET %s: status %d type %q: %s", path, r.status, problemType(r), r.body)
		}
	}
	if r := ada.send(http.MethodPost, adminURL("recovery-kit", "show"), nil); r.status != http.StatusForbidden {
		t.Errorf("showing the kit before a factor: status %d", r.status)
	}

	// Enrolling works, and ends the restriction at once.
	_, codes := enrolTOTP(s, ada)
	if len(codes) != 10 {
		t.Fatalf("%d recovery codes", len(codes))
	}
	ada.ok(http.MethodGet, adminURL("users"), nil, nil)
	ada.ok(http.MethodGet, apiPrefix+"/auth/session", nil, &info)
	if info.Security.EnrolmentRequired || !info.Security.HasSecondFactor {
		t.Fatalf("security after enrolling: %+v", info.Security)
	}
}

func TestAnAdminCanSignOutWhileEnrolmentIsPending(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	requireAdminSecondFactor(s)
	ada.send(http.MethodGet, apiPrefix+"/workspaces", nil).refused(http.StatusForbidden, "second factor")
	if r := ada.send(http.MethodPost, apiPrefix+"/auth/sign-out", nil); r.status != http.StatusNoContent {
		t.Fatalf("sign-out: status %d: %s", r.status, r.body)
	}
	if r := ada.send(http.MethodGet, apiPrefix+"/auth/session", nil); r.status != http.StatusUnauthorized {
		t.Fatalf("the session after sign-out: status %d", r.status)
	}
}

func TestALaterAdminMustEnrolAtNextSignIn(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	enrolTOTP(s, ada)
	requireAdminSecondFactor(s)

	s.addAccount("bob@example.org", "Bob")
	bob, result := passwordSignIn(s, "bob@example.org")
	if result.Status != "signed_in" || result.Session.Security.EnrolmentRequired {
		t.Fatalf("a member's sign-in: %+v", result)
	}
	bob.ok(http.MethodGet, apiPrefix+"/workspaces", nil, nil)

	// Making Bob an admin takes effect on the session he has.
	id := userID(s, "bob@example.org")
	ada.ok(http.MethodPatch, adminURL("users", id.String()), map[string]any{"isAdmin": true}, nil)
	r := bob.send(http.MethodGet, apiPrefix+"/workspaces", nil)
	if r.status != http.StatusForbidden || problemType(r) != enrolmentRequiredType {
		t.Fatalf("a new admin without a factor: status %d type %q", r.status, problemType(r))
	}
	// And at the next sign-in.
	bob2, result := passwordSignIn(s, "bob@example.org")
	if result.Status != "signed_in" || !result.Session.Security.EnrolmentRequired {
		t.Fatalf("a new admin's sign-in: %+v", result)
	}
	enrolTOTP(s, bob2)
	bob2.ok(http.MethodGet, apiPrefix+"/workspaces", nil, nil)
}

func TestTheRequirementCanBeTurnedOff(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	ada.ok(http.MethodGet, apiPrefix+"/workspaces", nil, nil) // the harness default: off
	var info api.SessionInfo
	ada.ok(http.MethodGet, apiPrefix+"/auth/session", nil, &info)
	if info.Security.EnrolmentRequired {
		t.Fatal("enrolment required while the requirement is off")
	}
	// A fresh instance has it on: the setting's default.
	d := s.app.Settings
	v, err := d.Get(context.Background(), settings.KeyAdminRequireSecondFactor)
	if err != nil || v.Default != true {
		t.Fatalf("the default of the requirement: %+v %v", v, err)
	}
}

func TestSetupCannotFinishWithoutAFactor(t *testing.T) {
	s := start(t)
	requireAdminSecondFactor(s)
	c := s.browser()
	var session api.SessionInfo
	c.ok(http.MethodPost, apiPrefix+"/setup", setupBody(s.setupToken(), adminEmail, adminName, "Home"), &session)
	if !session.Security.EnrolmentRequired {
		t.Fatalf("the setup session does not ask for a factor: %+v", session.Security)
	}
	// The recovery kit step comes after the factor.
	c.send(http.MethodPost, adminURL("recovery-kit", "show"), nil).refused(http.StatusForbidden, "second factor")
	enrolTOTP(s, c)
	var kit struct{ Text string }
	c.ok(http.MethodPost, adminURL("recovery-kit", "show"), nil, &kit)
	if kit.Text == "" {
		t.Fatal("the kit is not shown after enrolling")
	}
}

func TestCommonPasswordsAreRefusedWithTheirOwnProblemType(t *testing.T) {
	s := start(t)
	token := s.setupToken()
	for _, pw := range []string{"password1234", "QWERTYUIOP123456", "iloveyou123456"} {
		body := setupBody(token, adminEmail, adminName, "Home")
		body["password"] = pw
		r := s.browser().send(http.MethodPost, apiPrefix+"/setup", body)
		r.refused(http.StatusUnprocessableEntity, "most common")
		if problemType(r) != "urn:deskdb:problem:"+kernel.CodeCommonPassword {
			t.Errorf("%q: problem type %q", pw, problemType(r))
		}
	}
	// A password that is not on the list is accepted.
	s.browser().ok(http.MethodPost, apiPrefix+"/setup", setupBody(token, adminEmail, adminName, "Home"), nil)
}

func TestAnAdminSessionEndsAfterTheIdleTimeout(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	s.addAccount("bob@example.org", "Bob")
	bob, _ := passwordSignIn(s, "bob@example.org")
	ada.ok(http.MethodGet, apiPrefix+"/auth/session", nil, nil)

	age := func(email string, by time.Duration) {
		t.Helper()
		if _, err := s.pool.Exec(context.Background(),
			`UPDATE deskdb.sessions SET last_seen_at = now() - make_interval(secs => $2) WHERE user_id = (SELECT id FROM deskdb.users WHERE email = $1)`,
			email, by.Seconds()); err != nil {
			t.Fatal(err)
		}
	}
	// 11 hours idle: still signed in, and the session is touched again.
	age(adminEmail, 11*time.Hour)
	ada.ok(http.MethodGet, apiPrefix+"/auth/session", nil, nil)
	// 13 hours idle: an admin's session is over, a member's is not.
	age(adminEmail, 13*time.Hour)
	age("bob@example.org", 13*time.Hour)
	if r := ada.send(http.MethodGet, apiPrefix+"/auth/session", nil); r.status != http.StatusUnauthorized {
		t.Fatalf("an admin session idle for 13 hours: status %d", r.status)
	}
	bob.ok(http.MethodGet, apiPrefix+"/auth/session", nil, nil)

	// The timeout is a setting.
	ada2, _ := passwordSignIn(s, adminEmail)
	if err := s.app.Settings.Update(context.Background(), userID(s, adminEmail), map[string]any{settings.KeyAdminSessionIdleHours: 1}); err != nil {
		t.Fatal(err)
	}
	age(adminEmail, 90*time.Minute)
	if r := ada2.send(http.MethodGet, apiPrefix+"/auth/session", nil); r.status != http.StatusUnauthorized {
		t.Fatalf("an admin session idle for 90 minutes with a one-hour timeout: status %d", r.status)
	}
}

func TestMoreAdminActionsNeedARecentSignIn(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	s.addAccount("bob@example.org", "Bob")
	bobID := userID(s, "bob@example.org")

	// Fresh: allowed.
	ada.ok(http.MethodPut, adminURL("backups", "settings"), backupForm(map[string]any{"localDir": t.TempDir()}), nil)

	age(s, adminEmail)
	reauth := func(r response, what string) {
		t.Helper()
		if r.status != http.StatusForbidden || problemType(r) != "urn:deskdb:problem:reauthentication-required" {
			t.Errorf("%s with an old sign-in: status %d type %q: %s", what, r.status, problemType(r), r.body)
		}
	}
	reauth(ada.send(http.MethodPut, adminURL("backups", "settings"), backupForm(map[string]any{"localDir": t.TempDir()})), "a new backup directory")
	reauth(ada.send(http.MethodPut, adminURL("backups", "settings"), backupForm(map[string]any{"encryption": "recovery_key"})), "changing the encryption")
	reauth(ada.send(http.MethodPost, adminURL("recovery-kit", "show"), nil), "showing the kit")
	reauth(ada.send(http.MethodPatch, adminURL("users", bobID.String()), map[string]any{"isAdmin": true}), "granting admin")
	reauth(ada.send(http.MethodPost, adminURL("users", bobID.String(), "reset-factors"), nil), "resetting factors")
	reauth(updateAdminSettings(ada, map[string]any{settings.KeyBreachedPasswordCheck: true}), "changing a security setting")

	// What is not about the target or the roles needs no confirmation.
	ada.ok(http.MethodPatch, adminURL("users", bobID.String()), map[string]any{"disabled": false}, nil)
	updateAdminSettings(ada, map[string]any{settings.KeyQuotaDefaultBases: 5}).wantStatus(http.StatusOK)
	cur := getBackups(ada)
	ada.ok(http.MethodPut, adminURL("backups", "settings"), backupForm(map[string]any{
		"localDir": cur.Settings.LocalDir, "encryption": cur.Settings.Encryption, "keepLast": cur.Settings.KeepLast + 1,
		"target": cur.Settings.Target,
	}), nil)

	// Confirming with the password makes them work again.
	ada.ok(http.MethodPost, apiPrefix+"/auth/reauthenticate", api.ReauthenticateInput{Password: password}, nil)
	ada.ok(http.MethodPatch, adminURL("users", bobID.String()), map[string]any{"isAdmin": true}, nil)
}

func TestSecurityTxtIsServedOnlyWhileAContactIsSet(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	anon := s.browser()
	anon.send(http.MethodGet, "/.well-known/security.txt", nil).wantStatus(http.StatusNotFound)

	updateAdminSettings(ada, map[string]any{settings.KeySecurityContact: "security@example.org"}).wantStatus(http.StatusOK)
	r := anon.send(http.MethodGet, "/.well-known/security.txt", nil)
	r.wantStatus(http.StatusOK)
	if ct := r.header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("content type %q", ct)
	}
	body := string(r.body)
	if !strings.Contains(body, "Contact: mailto:security@example.org\n") || !strings.Contains(body, "Expires: ") ||
		strings.Contains(body, "Preferred-Languages") {
		t.Fatalf("security.txt:\n%s", body)
	}

	updateAdminSettings(ada, map[string]any{
		settings.KeySecurityContact: "https://example.org/security", settings.KeySecurityLanguages: []string{"en", "de"},
	}).wantStatus(http.StatusOK)
	body = string(anon.send(http.MethodGet, "/.well-known/security.txt", nil).body)
	if !strings.Contains(body, "Contact: https://example.org/security\n") || !strings.Contains(body, "Preferred-Languages: en, de\n") {
		t.Fatalf("security.txt:\n%s", body)
	}

	updateAdminSettings(ada, map[string]any{settings.KeySecurityContact: "javascript:alert(1)"}).wantStatus(http.StatusUnprocessableEntity)
	updateAdminSettings(ada, map[string]any{settings.KeySecurityContact: ""}).wantStatus(http.StatusOK)
	anon.send(http.MethodGet, "/.well-known/security.txt", nil).wantStatus(http.StatusNotFound)
}

func TestResetFactorsFromTheCommandLine(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	enrolTOTP(s, ada)
	requireAdminSecondFactor(s)
	ctx := context.Background()

	if err := admin.ResetFactorsByEmail(ctx, s.pool, "nobody@example.org"); !kernel.AsNotFound(err) {
		t.Fatalf("an unknown account: %v", err)
	}
	if err := admin.ResetFactorsByEmail(ctx, s.pool, " Admin@Example.org "); err != nil {
		t.Fatal(err)
	}
	var factors int
	if err := s.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM deskdb.user_totp) + (SELECT count(*) FROM deskdb.user_recovery_codes)`).Scan(&factors); err != nil || factors != 0 {
		t.Fatalf("factors left: %d %v", factors, err)
	}
	// The old session is gone; a password sign-in works and asks to enrol.
	ada.send(http.MethodGet, apiPrefix+"/auth/session", nil).wantStatus(http.StatusUnauthorized)
	c, result := passwordSignIn(s, adminEmail)
	if result.Status != "signed_in" || !result.Session.Security.EnrolmentRequired {
		t.Fatalf("sign-in after the reset: %+v", result)
	}
	c.send(http.MethodGet, apiPrefix+"/workspaces", nil).refused(http.StatusForbidden, "second factor")
	if n := auditCount(s, audit.AdminUserResetFactors); n != 1 {
		t.Fatalf("%d reset events", n)
	}
	var via string
	if err := s.pool.QueryRow(ctx, `SELECT details->>'via' FROM deskdb.audit_events WHERE action = $1`, string(audit.AdminUserResetFactors)).Scan(&via); err != nil || via != "cli" {
		t.Fatalf("audit via: %q %v", via, err)
	}
}

// Resetting someone's second factors ends their sessions and API tokens,
// whether an admin does it in the panel or the operator on the command line.
func TestResettingFactorsEndsSessionsAndTokensOnBothPaths(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	ctx := context.Background()
	for _, path := range []string{"panel", "command line"} {
		email := path[:3] + "@example.org"
		person := s.member(ws.ID, email, "Person "+path, authz.RoleEditor)
		tok := s.withToken(createToken(person, "script", accessRead, ws.ID).Secret)
		person.send(http.MethodGet, apiPrefix+"/auth/session", nil).wantStatus(http.StatusOK)
		tok.send(http.MethodGet, apiPrefix+"/workspaces", nil).wantStatus(http.StatusOK)

		if path == "panel" {
			ada.ok(http.MethodPost, adminURL("users", userID(s, email).String(), "reset-factors"), nil, nil)
		} else if err := admin.ResetFactorsByEmail(ctx, s.pool, email); err != nil {
			t.Fatal(err)
		}
		person.send(http.MethodGet, apiPrefix+"/auth/session", nil).wantStatus(http.StatusUnauthorized)
		tok.send(http.MethodGet, apiPrefix+"/workspaces", nil).wantStatus(http.StatusUnauthorized)
		// The password still signs in.
		s.signIn(email).send(http.MethodGet, apiPrefix+"/auth/session", nil).wantStatus(http.StatusOK)
	}
}

// A token an admin made before the requirement was on does not get around it.
func TestATokenOfAnAdminWithoutASecondFactorIsRefused(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	created := createToken(ada, "Old script", accessRead, ws.ID)
	tok := s.withToken(created.Secret)
	tok.ok(http.MethodGet, apiPrefix+"/workspaces", nil, nil) // the harness default: requirement off

	requireAdminSecondFactor(s)
	r := tok.send(http.MethodGet, apiPrefix+"/workspaces", nil)
	if r.status != http.StatusForbidden || problemType(r) != enrolmentRequiredType {
		t.Fatalf("the token of an admin without a factor: status %d type %q", r.status, problemType(r))
	}
	enrolTOTP(s, ada)
	tok.ok(http.MethodGet, apiPrefix+"/workspaces", nil, nil)
}

// A user agent longer than the stored limit, in characters that take three
// bytes each, is cut between characters: a cut inside one is text PostgreSQL
// refuses, and the sign-in would fail with it.
func TestSignInWithALongNonASCIIUserAgent(t *testing.T) {
	s := start(t)
	s.admin() // sets the instance up
	agent := strings.Repeat("表", 90)
	r := s.browser().sendWith(http.MethodPost, apiPrefix+"/auth/sign-in",
		map[string]string{"email": adminEmail, "password": password},
		http.Header{"User-Agent": {agent}})
	r.wantStatus(http.StatusOK)
	var stored string
	if err := s.pool.QueryRow(context.Background(),
		`SELECT user_agent FROM deskdb.sessions WHERE user_agent LIKE '表%' ORDER BY created_at DESC LIMIT 1`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == "" || len(stored) > 256 || !utf8.ValidString(stored) || !strings.HasPrefix(agent, stored) {
		t.Fatalf("stored user agent: %d bytes, %q", len(stored), stored)
	}
}
