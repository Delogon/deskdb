package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/testutil"
)

// The admin panel's API (#77, docs/ADMIN.md).

func adminURL(segments ...string) string {
	return url(append([]string{"admin"}, segments...)...)
}

func listAdminUsers(c *client, query string) admin.UserList {
	c.t.Helper()
	var page admin.UserList
	c.ok(http.MethodGet, adminURL("users")+query, nil, &page)
	return page
}

func adminUserNamed(c *client, email string) admin.UserEntry {
	c.t.Helper()
	page := listAdminUsers(c, "?search="+email)
	for _, u := range page.Items {
		if u.Email == email {
			return u
		}
	}
	c.t.Fatalf("no user %s in %+v", email, page)
	return admin.UserEntry{}
}

func updateAdminSettings(c *client, values map[string]any) response {
	c.t.Helper()
	return c.send(http.MethodPatch, adminURL("settings"), map[string]any{"values": values})
}

func adminSetting(c *client, key string) admin.InstanceSetting {
	c.t.Helper()
	var out struct{ Items []admin.InstanceSetting }
	c.ok(http.MethodGet, adminURL("settings"), nil, &out)
	for _, s := range out.Items {
		if s.Key == key {
			return s
		}
	}
	c.t.Fatalf("no setting %s", key)
	return admin.InstanceSetting{}
}

func TestOnlyInstanceAdminsReachTheAdminAPI(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.Limits.RequestsPerMinute = 100000
		cfg.Limits.UserRequestsPerMinute = 100000
		cfg.Limits.TokenRequestsPerMinute = 100000 // M5-S05: more admin routes than the default allows
	})
	ada, ws := s.admin()
	// A workspace owner who is not an instance admin, and a stranger.
	s.addAccount("owner@example.org", "Olive")
	olive := s.signIn("owner@example.org")
	s.addMember(ws.ID, userID(s, "owner@example.org"), "owner")
	stranger := s.stranger("stranger@example.org", "Sam")
	someone := uuid.NewString()

	routes := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, adminURL("settings"), nil},
		{http.MethodPatch, adminURL("settings"), map[string]any{"values": map[string]any{"registration.mode": "open"}}},
		{http.MethodGet, adminURL("users"), nil},
		{http.MethodPatch, adminURL("users", someone), map[string]any{"isAdmin": true}},
		{http.MethodPost, adminURL("users", someone, "reset-factors"), nil},
		{http.MethodPost, adminURL("users", someone, "password-reset"), map[string]any{}},
		{http.MethodGet, adminURL("workspaces"), nil},
		{http.MethodPut, adminURL("workspaces", ws.ID.String(), "quota"), map[string]any{"maxBases": 1}},
		// #86 operations
		{http.MethodGet, adminURL("log-levels"), nil},
		{http.MethodPut, adminURL("log-levels"), map[string]any{"global": "debug"}},
		{http.MethodGet, adminURL("jobs"), nil},
		{http.MethodPost, adminURL("jobs", someone, "retry"), nil},
		{http.MethodDelete, adminURL("jobs", someone), nil},
		{http.MethodGet, adminURL("email"), nil},
		{http.MethodPut, adminURL("email"), map[string]any{"host": "mail.example.org", "port": 587, "tls": "starttls", "user": "", "from": "db@example.org"}},
		{http.MethodPost, adminURL("email", "test"), map[string]any{"to": "someone@example.org"}},
		// M6-A05 AI provider
		{http.MethodGet, adminURL("ai"), nil},
		{http.MethodPut, adminURL("ai"), map[string]any{"endpoint": "", "model": "", "embeddingModel": "", "monthlyTokenBudget": 0, "redact": true}},
		{http.MethodPost, adminURL("ai", "test"), nil},
		{http.MethodGet, adminURL("storage"), nil},
		{http.MethodGet, adminURL("system"), nil},
		// #88 scorecard
		{http.MethodGet, adminURL("scorecard"), nil},
		{http.MethodPut, adminURL("scorecard", "settings"), map[string]any{"updateCheck": true}},
		// M6-A09 agent tokens
		{http.MethodGet, adminURL("agent-tokens"), nil},
		{http.MethodDelete, adminURL("agent-tokens", someone), nil},
		// M6 wave 3 contract: OAuth clients (M6-A13)
		{http.MethodGet, adminURL("oauth", "clients"), nil},
		{http.MethodDelete, adminURL("oauth", "clients", someone), nil},
		// M5-S03 recovery kit
		{http.MethodGet, adminURL("recovery-kit"), nil},
		{http.MethodPost, adminURL("recovery-kit", "show"), nil},
		{http.MethodPost, adminURL("recovery-kit", "confirm"), map[string]any{"checkCode": "AAAA-AAAA"}},
		// #83 backups
		{http.MethodGet, adminURL("backups"), nil},
		{http.MethodPut, adminURL("backups", "settings"), map[string]any{"schedule": "@daily", "target": "local", "keepLast": 3, "encryption": "none"}},
		{http.MethodPost, adminURL("backups", "runs"), nil},
		{http.MethodGet, adminURL("backups", "runs", someone, "restore-command"), nil},
		{http.MethodPost, adminURL("backups", "runs", someone, "download-link"), nil},
		{http.MethodGet, adminURL("backups", "runs", someone, "download"), nil},
		// M5-S07 off-site backup targets
		{http.MethodPost, adminURL("backups", "targets"), map[string]any{"name": "n", "kind": "local", "enabled": true, "values": map[string]string{"dir": "/tmp/n"}}},
		{http.MethodPost, adminURL("backups", "targets", "test"), map[string]any{"target": map[string]any{"name": "n", "kind": "local", "enabled": true, "values": map[string]string{}}}},
		{http.MethodPut, adminURL("backups", "targets", someone), map[string]any{"name": "n", "kind": "local", "enabled": true, "values": map[string]string{"dir": "/tmp/n"}}},
		{http.MethodDelete, adminURL("backups", "targets", someone), nil},
		// M5-S05 alerts
		{http.MethodGet, adminURL("alerts"), nil},
		{http.MethodPost, adminURL("alerts", someone, "acknowledge"), nil},
		{http.MethodGet, adminURL("alerts", "channels"), nil},
		{http.MethodPut, adminURL("alerts", "channels"), map[string]any{"emailEnabled": true, "webhookUrl": "", "language": "en"}},
		{http.MethodPost, adminURL("alerts", "channels", "test"), nil},
		// M5-S08 disk-full guard
		{http.MethodGet, adminURL("disk"), nil},
		{http.MethodPost, adminURL("ballast", "release"), nil},
		// M5-S10 collation reindex
		{http.MethodPost, adminURL("database", "reindex-collations"), nil},
		// M5-S13 audit chain
		{http.MethodPost, adminURL("audit", "verify"), nil},
		// M5-S15 post-quantum status and policy
		{http.MethodGet, adminURL("encryption"), nil},
		{http.MethodPut, adminURL("encryption", "policy"), map[string]any{"class": "smtp", "requireHybrid": true}},
		// M5-S12 point-in-time recovery
		{http.MethodGet, adminURL("backups", "pitr"), nil},
		// M7-D06 PostgreSQL extensions
		{http.MethodGet, adminURL("extensions"), nil},
		// PC04 app databases
		{http.MethodGet, adminURL("app-databases"), nil},
		{http.MethodPost, adminURL("app-databases"), map[string]any{"name": "shop"}},
		{http.MethodPatch, adminURL("app-databases", someone), map[string]any{}},
		{http.MethodPost, adminURL("app-databases", someone, "rotate"), nil},
		{http.MethodPost, adminURL("app-databases", someone, "disable"), nil},
		{http.MethodPost, adminURL("app-databases", someone, "restore"), nil},
		{http.MethodPost, adminURL("app-databases", someone, "drop"), map[string]any{"confirmDatabase": "app_shop"}},
		// PC05 backups of app databases
		{http.MethodGet, adminURL("app-databases", "backups") + "?name=shop", nil},
		{http.MethodPost, adminURL("app-databases", someone, "restore-backup"), map[string]any{"backupId": someone, "confirmDatabase": "app_shop"}},
		{http.MethodPost, adminURL("app-databases", someone, "start-empty"), map[string]any{"confirmDatabase": "app_shop"}},
		// M7-D01 table health
		{http.MethodGet, adminURL("table-health"), nil},
		{http.MethodPost, adminURL("table-health", "jobs", someone, "cancel"), nil},
	}
	// The list covers every admin route the API has, so a section added
	// later cannot slip past this test.
	assertEveryAdminRouteIsHere(t, func() []string {
		var seen []string
		for _, rc := range routes {
			p := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f-]{27}`).ReplaceAllString(rc.path, "{}")
			seen = append(seen, rc.method+" "+p)
		}
		return seen
	}())
	// An admin's API token is no way in either: the panel is for sessions.
	token := createToken(ada, "script", accessWrite, ws.ID)
	script := s.withToken(token.Secret)

	for _, rc := range routes {
		for who, c := range map[string]*client{"owner": olive, "stranger": stranger, "admin's token": script} {
			c.send(rc.method, rc.path, rc.body).refused(http.StatusNotFound, "not found")
			// Even a request that is wrong in itself does not say the route exists.
			c.send(rc.method, rc.path, "not an object").refused(http.StatusNotFound, "not found")
			_ = who
		}
		s.browser().send(rc.method, rc.path, rc.body).wantStatus(http.StatusUnauthorized)
	}
	// Nothing changed.
	if adminSetting(ada, "registration.mode").Value != "closed" {
		t.Fatal("a non-admin changed the registration policy")
	}
	// And the admin is let in.
	ada.ok(http.MethodGet, adminURL("users"), nil, nil)
}

func TestTheLastAdminCannotBeDemotedOrDisabled(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	adaID := userID(s, adminEmail)
	s.addAccount("grace@example.org", "Grace")
	graceID := userID(s, "grace@example.org")

	ada.send(http.MethodPatch, adminURL("users", adaID.String()), map[string]any{"isAdmin": false}).refused(http.StatusConflict, "last administrator")
	ada.send(http.MethodPatch, adminURL("users", adaID.String()), map[string]any{"disabled": true}).refused(http.StatusConflict, "last administrator")
	if u := adminUserNamed(ada, adminEmail); !u.IsAdmin || u.Disabled {
		t.Fatalf("the last admin changed: %+v", u)
	}

	// Grace becomes an admin, then Ada may step down.
	var granted admin.UserEntry
	ada.ok(http.MethodPatch, adminURL("users", graceID.String()), map[string]any{"isAdmin": true}, &granted)
	if !granted.IsAdmin {
		t.Fatalf("grant: %+v", granted)
	}
	grace := s.signIn("grace@example.org")
	ada.ok(http.MethodPatch, adminURL("users", adaID.String()), map[string]any{"isAdmin": false}, nil)
	ada.send(http.MethodGet, adminURL("users"), nil).refused(http.StatusNotFound, "not found")

	// Grace is the last one now, a disabled admin does not count, and she
	// cannot disable or demote herself.
	grace.send(http.MethodPatch, adminURL("users", graceID.String()), map[string]any{"disabled": true}).refused(http.StatusConflict, "last administrator")
	grace.send(http.MethodPatch, adminURL("users", graceID.String()), map[string]any{"isAdmin": false}).refused(http.StatusConflict, "last administrator")
	grace.ok(http.MethodPatch, adminURL("users", adaID.String()), map[string]any{"isAdmin": true}, nil)
	grace.ok(http.MethodPatch, adminURL("users", adaID.String()), map[string]any{"disabled": true}, nil)
	grace.send(http.MethodPatch, adminURL("users", graceID.String()), map[string]any{"isAdmin": false}).refused(http.StatusConflict, "last administrator")

	if audited(s, "admin.user_grant_admin", nil) != 2 || audited(s, "admin.user_revoke_admin", nil) != 1 ||
		audited(s, "admin.user_disable", nil) != 1 {
		t.Fatal("the admin changes are not all in the audit log")
	}
}

func TestDisablingAUserEndsSessionsAndTokensAndEnableRestores(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	s.addAccount("grace@example.org", "Grace")
	graceID := userID(s, "grace@example.org")
	s.addMember(ws.ID, graceID, "editor")
	grace := s.signIn("grace@example.org")
	secret := createToken(grace, "ci", accessRead, ws.ID).Secret
	script := s.withToken(secret)
	script.ok(http.MethodGet, url("workspaces"), nil, nil)

	u := adminUserNamed(ada, "grace@example.org")
	if u.LastSignIn == nil || len(u.Workspaces) != 1 || u.Workspaces[0].Role != "editor" || u.Disabled {
		t.Fatalf("the listing says %+v", u)
	}
	ada.ok(http.MethodPatch, adminURL("users", graceID.String()), map[string]any{"disabled": true}, &u)
	if !u.Disabled {
		t.Fatalf("not disabled: %+v", u)
	}
	grace.send(http.MethodGet, apiPrefix+"/auth/session", nil).wantStatus(http.StatusUnauthorized)
	script.send(http.MethodGet, url("workspaces"), nil).wantStatus(http.StatusUnauthorized)
	s.browser().send(http.MethodPost, apiPrefix+"/auth/sign-in",
		map[string]string{"email": "grace@example.org", "password": password}).wantStatus(http.StatusUnauthorized)

	ada.ok(http.MethodPatch, adminURL("users", graceID.String()), map[string]any{"disabled": false}, nil)
	s.signIn("grace@example.org").session()
	// The token stays revoked: it was ended, not paused.
	script.send(http.MethodGet, url("workspaces"), nil).wantStatus(http.StatusUnauthorized)
	if audited(s, "admin.user_disable", nil) != 1 || audited(s, "admin.user_enable", nil) != 1 {
		t.Fatal("disable and enable are not in the audit log")
	}
}

func TestUsersAreListedWithSearchAndPaging(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	for _, n := range []string{"anna", "bert", "carl", "dora"} {
		s.addAccount(n+"@example.org", strings.ToUpper(n[:1])+n[1:])
	}
	all := listAdminUsers(ada, "")
	if all.Total != 5 || len(all.Items) != 5 {
		t.Fatalf("all: total %d, %d items", all.Total, len(all.Items))
	}
	first := listAdminUsers(ada, "?limit=2")
	second := listAdminUsers(ada, "?limit=2&offset=2")
	past := listAdminUsers(ada, "?limit=2&offset=40")
	if first.Total != 5 || len(first.Items) != 2 || len(second.Items) != 2 || first.Items[0].ID == second.Items[0].ID {
		t.Fatalf("paging: %+v %+v", first, second)
	}
	if past.Total != 5 || len(past.Items) != 0 {
		t.Fatalf("past the end: %+v", past)
	}
	found := listAdminUsers(ada, "?search=CAR")
	if found.Total != 1 || found.Items[0].Email != "carl@example.org" || found.Items[0].LastSignIn != nil {
		t.Fatalf("search: %+v", found)
	}
	if odd := listAdminUsers(ada, "?search=%25"); odd.Total != 0 {
		t.Fatalf("a percent sign matched %d users; search is plain text", odd.Total)
	}
	if me := adminUserNamed(ada, adminEmail); me.LastSignIn == nil || !me.IsAdmin {
		t.Fatalf("the admin's own row: %+v", me)
	}
}

func TestAdminsResetSecondFactorsAndSendPasswordResetLinks(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	s.addAccount("grace@example.org", "Grace")
	graceID := userID(s, "grace@example.org")
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `INSERT INTO deskdb.user_totp (user_id, secret, confirmed_at) VALUES ($1, '\x00', now())`, graceID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO deskdb.user_recovery_codes (user_id, code_hash) VALUES ($1, '\x01')`, graceID); err != nil {
		t.Fatal(err)
	}
	if u := adminUserNamed(ada, "grace@example.org"); !u.TwoFactor {
		t.Fatalf("the second factor is not shown: %+v", u)
	}
	ada.ok(http.MethodPost, adminURL("users", graceID.String(), "reset-factors"), nil, nil)
	if u := adminUserNamed(ada, "grace@example.org"); u.TwoFactor {
		t.Fatalf("the second factor is still there: %+v", u)
	}
	if s.count(`SELECT count(*) FROM deskdb.user_recovery_codes WHERE user_id = $1`, graceID) != 0 {
		t.Fatal("recovery codes remain")
	}
	if audited(s, "admin.user_reset_factors", map[string]string{"email": "grace@example.org"}) != 1 {
		t.Fatal("the reset is not in the audit log")
	}

	// The link goes through the mail queue and works once.
	oldSession := s.signIn("grace@example.org")
	ada.ok(http.MethodPost, adminURL("users", graceID.String(), "password-reset"), map[string]any{"lang": "de"}, nil)
	mails := s.mailsTo("password_reset", "grace@example.org")
	if len(mails) != 1 {
		t.Fatalf("%d reset mails were queued, want 1", len(mails))
	}
	text := mails[0].Text
	m := regexp.MustCompile(`/reset-password#(reset_[A-Za-z0-9_-]+)`).FindStringSubmatch(text)
	if m == nil || !strings.Contains(text, "Passwort") {
		t.Fatalf("the mail has no German reset link: %s", text)
	}
	token := m[1]
	anon := s.browser()
	anon.send(http.MethodPost, apiPrefix+"/auth/password-reset", map[string]string{"token": token, "password": "short"}).wantStatus(http.StatusUnprocessableEntity)
	anon.send(http.MethodPost, apiPrefix+"/auth/password-reset", map[string]string{"token": "reset_nonsense-token", "password": "a brand new password"}).refused(http.StatusUnprocessableEntity, "not valid")
	anon.ok(http.MethodPost, apiPrefix+"/auth/password-reset", map[string]string{"token": token, "password": "a brand new password"}, nil)
	anon.send(http.MethodPost, apiPrefix+"/auth/password-reset", map[string]string{"token": token, "password": "another new password"}).refused(http.StatusUnprocessableEntity, "not valid")
	oldSession.send(http.MethodGet, apiPrefix+"/auth/session", nil).wantStatus(http.StatusUnauthorized)
	s.browser().send(http.MethodPost, apiPrefix+"/auth/sign-in",
		map[string]string{"email": "grace@example.org", "password": password}).wantStatus(http.StatusUnauthorized)
	s.browser().ok(http.MethodPost, apiPrefix+"/auth/sign-in",
		map[string]string{"email": "grace@example.org", "password": "a brand new password"}, nil)
	if audited(s, "admin.user_password_reset", nil) != 1 || audited(s, "auth.password_reset", nil) != 1 {
		t.Fatal("the reset is not in the audit log")
	}
	// A disabled account gets no link.
	ada.ok(http.MethodPatch, adminURL("users", graceID.String()), map[string]any{"disabled": true}, nil)
	ada.send(http.MethodPost, adminURL("users", graceID.String(), "password-reset"), map[string]any{}).refused(http.StatusConflict, "disabled")
}

func TestWorkspacesAreListedWithUsage(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	table := createTable(ada, base.ID, "Tasks")
	addRecords(ada, table, "a", "b", "c")
	s.addAccount("grace@example.org", "Grace")
	s.addMember(ws.ID, userID(s, "grace@example.org"), "viewer")

	var page admin.WorkspaceList
	ada.ok(http.MethodGet, adminURL("workspaces"), nil, &page)
	if page.Total != 1 || len(page.Items) != 1 {
		t.Fatalf("workspaces: %+v", page)
	}
	w := page.Items[0]
	if w.Name != "Home" || w.Owner == nil || w.Owner.Email != adminEmail || w.MemberCount != 2 ||
		w.Usage.Bases != 1 || w.Usage.Records < 3 || w.Usage.AttachmentBytes != 0 {
		t.Fatalf("workspace: %+v", w)
	}
	ada.ok(http.MethodGet, adminURL("workspaces")+"?search=nomatch", nil, &page)
	if page.Total != 0 {
		t.Fatalf("search: %+v", page)
	}
}

func TestRegistrationPolicy(t *testing.T) {
	s, idp, ada := ssoServerWithMail(t, nil)
	signUp := func(c *client, email string) response {
		return c.send(http.MethodPost, apiPrefix+"/auth/sign-up",
			map[string]string{"email": email, "name": "New", "password": password})
	}
	var info auth_RegistrationInfo
	s.browser().ok(http.MethodGet, apiPrefix+"/auth/registration", nil, &info)
	if info.Mode != "closed" || info.PasswordSignUp {
		t.Fatalf("default registration: %+v", info)
	}
	// Closed is the default: a password sign-up and a provider are refused.
	signUp(s.browser(), "new@example.org").refused(http.StatusForbidden, "closed")
	idp.SignIn(testutil.Person{Subject: "u-1", Email: "grace@example.com", EmailVerified: true, Name: "Grace"})
	_, landed := s.browser().ssoSignIn("oidc")
	wantLanding(t, landed, "/sign-in", "registration_closed")

	// Invalid values are refused with a reason.
	updateAdminSettings(ada, map[string]any{"registration.mode": "everyone"}).refused(http.StatusUnprocessableEntity, "registration.mode")
	updateAdminSettings(ada, map[string]any{"registration.domains": []string{"not a domain"}}).refused(http.StatusUnprocessableEntity, "domain")
	updateAdminSettings(ada, map[string]any{"nope": 1}).wantStatus(http.StatusNotFound)

	// Domains: a verified address in a listed domain gets in through the
	// provider; other domains and password sign-ups do not.
	updateAdminSettings(ada, map[string]any{"registration.mode": "domains", "registration.domains": []string{"@Example.com", "example.com"}}).wantStatus(http.StatusOK)
	if got := adminSetting(ada, "registration.domains").Value; len(got.([]any)) != 1 || got.([]any)[0] != "example.com" {
		t.Fatalf("domains were not normalised: %v", got)
	}
	signUp(s.browser(), "new@example.com").refused(http.StatusForbidden, "single sign-on")
	other := s.browser()
	idp.SignIn(testutil.Person{Subject: "u-2", Email: "mallory@example.net", EmailVerified: true})
	_, landed = other.ssoSignIn("oidc")
	wantLanding(t, landed, "/sign-in", "registration_closed")
	good := s.browser()
	idp.SignIn(testutil.Person{Subject: "u-1", Email: "grace@example.com", EmailVerified: true, Name: "Grace"})
	_, landed = good.ssoSignIn("oidc")
	wantLanding(t, landed, "/", "")
	if good.session().User.Email != "grace@example.com" {
		t.Fatal("the allowed domain did not get in")
	}

	// Open: anybody may sign up with a password and gets a session.
	updateAdminSettings(ada, map[string]any{"registration.mode": "open"}).wantStatus(http.StatusOK)
	s.browser().ok(http.MethodGet, apiPrefix+"/auth/registration", nil, &info)
	if info.Mode != "open" || !info.PasswordSignUp {
		t.Fatalf("open registration: %+v", info)
	}
	signUp(s.browser(), "new@example.org").wantStatus(http.StatusAccepted)
	token, _ := s.mailedLink("signup_verification", "new@example.org", signUpToken)
	verifySignUp(s.browser(), token).wantStatus(http.StatusNoContent)
	newcomer := s.signIn("new@example.org")
	if got := newcomer.session(); got.User.Email != "new@example.org" || got.User.IsAdmin {
		t.Fatalf("signed up as %+v", got.User)
	}
	signUp(s.browser(), "bad").wantStatus(http.StatusUnprocessableEntity)
	if audited(s, "auth.sign_up", map[string]string{"method": "password"}) != 1 {
		t.Fatal("the sign-up is not in the audit log")
	}

	// And back to closed, which takes effect at once (the cache is cleared).
	updateAdminSettings(ada, map[string]any{"registration.mode": "closed"}).wantStatus(http.StatusOK)
	signUp(s.browser(), "late@example.org").refused(http.StatusForbidden, "closed")
	if audited(s, "admin.setting_update", map[string]string{"key": "registration.mode"}) != 3 {
		t.Fatal("the setting changes are not all in the audit log")
	}
}

func TestTheEnvironmentLocksSettings(t *testing.T) {
	t.Run("registration mode", func(t *testing.T) { environmentLocksTheMode(t) })
	t.Run("allowed domains", func(t *testing.T) { environmentLocksTheDomains(t) })
}

func environmentLocksTheMode(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.RegistrationMode = "open"; mailConfigured(cfg) })
	ada, _ := s.admin()
	mode := adminSetting(ada, "registration.mode")
	if !mode.Locked || mode.Value != "open" || mode.Env != "DESKDB_REGISTRATION" {
		t.Fatalf("mode: %+v", mode)
	}
	updateAdminSettings(ada, map[string]any{"registration.mode": "closed"}).refused(http.StatusConflict, "DESKDB_REGISTRATION")
	// Nothing in the request is stored when one setting is refused.
	updateAdminSettings(ada, map[string]any{"quota.default_bases": 3, "registration.mode": "closed"}).wantStatus(http.StatusConflict)
	if adminSetting(ada, "quota.default_bases").Value.(float64) != 0 {
		t.Fatal("a partial update was stored")
	}
	if adminSetting(ada, "quota.default_bases").Locked {
		t.Fatal("an unrelated setting is locked")
	}
	// The environment's mode is what applies.
	signUpAs(s.browser(), "x@example.org", password).wantStatus(http.StatusAccepted)
}

// The old DESKDB_SSO_ALLOWED_DOMAINS keeps its meaning.
func environmentLocksTheDomains(t *testing.T) {
	t2 := startConfigured(t, func(cfg *kernel.Config) { cfg.SSO.AllowedDomains = []string{"example.com"} })
	ada2, _ := t2.admin()
	if m := adminSetting(ada2, "registration.mode"); !m.Locked || m.Value != "domains" {
		t.Fatalf("mode with allowed domains: %+v", m)
	}
	if d := adminSetting(ada2, "registration.domains"); !d.Locked || d.Env != "DESKDB_SSO_ALLOWED_DOMAINS" {
		t.Fatalf("domains: %+v", d)
	}
}

func TestQuotasStopGrowthButNeverRemoveData(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.DataDir = t.TempDir() })
	ada, ws := s.admin()
	createBase(ada, ws.ID, "One")
	createBase(ada, ws.ID, "Two")

	// A default of two bases blocks the third, and only the third.
	updateAdminSettings(ada, map[string]any{"quota.default_bases": 2}).wantStatus(http.StatusOK)
	r := ada.send(http.MethodPost, url("workspaces", ws.ID.String(), "bases"), map[string]string{"name": "Three"})
	r.refused(http.StatusForbidden, "limit of 2 bases")
	if !strings.Contains(string(r.body), "urn:deskdb:problem:quota-exceeded") {
		t.Fatalf("the problem has no type a client can act on: %s", r.body)
	}
	var bases []api.Base
	ada.ok(http.MethodGet, url("workspaces", ws.ID.String(), "bases"), nil, &bases)
	if len(bases) != 2 {
		t.Fatalf("%d bases remain, want 2", len(bases))
	}

	// Lowering the limit below the use removes nothing.
	updateAdminSettings(ada, map[string]any{"quota.default_bases": 1}).wantStatus(http.StatusOK)
	ada.ok(http.MethodGet, url("workspaces", ws.ID.String(), "bases"), nil, &bases)
	if len(bases) != 2 {
		t.Fatalf("a lower limit removed data: %d bases", len(bases))
	}
	ada.send(http.MethodPost, url("workspaces", ws.ID.String(), "bases"), map[string]string{"name": "Three"}).wantStatus(http.StatusForbidden)

	// A workspace's own limit beats the default, and -1 is unlimited.
	var w admin.WorkspaceEntry
	w = admin.WorkspaceEntry{}
	ada.ok(http.MethodPut, adminURL("workspaces", ws.ID.String(), "quota"), map[string]any{"maxBases": 3}, &w)
	if w.Effective.MaxBases == nil || *w.Effective.MaxBases != 3 || w.Override.MaxBases == nil {
		t.Fatalf("own limit: %+v", w)
	}
	createBase(ada, ws.ID, "Three")
	ada.send(http.MethodPost, url("workspaces", ws.ID.String(), "bases"), map[string]string{"name": "Four"}).wantStatus(http.StatusForbidden)
	w = admin.WorkspaceEntry{}
	ada.ok(http.MethodPut, adminURL("workspaces", ws.ID.String(), "quota"), map[string]any{"maxBases": -1}, &w)
	if w.Effective.MaxBases != nil {
		t.Fatalf("unlimited: %+v", w)
	}
	createBase(ada, ws.ID, "Four")
	// Removing the override falls back to the default.
	w = admin.WorkspaceEntry{}
	ada.ok(http.MethodPut, adminURL("workspaces", ws.ID.String(), "quota"), map[string]any{}, &w)
	if w.Effective.MaxBases == nil || *w.Effective.MaxBases != 1 {
		t.Fatalf("inherited: %+v", w)
	}
	ada.send(http.MethodPut, adminURL("workspaces", ws.ID.String(), "quota"), map[string]any{"maxBases": -5}).wantStatus(http.StatusUnprocessableEntity)
	ada.send(http.MethodPut, adminURL("workspaces", uuid.NewString(), "quota"), map[string]any{"maxBases": 1}).wantStatus(http.StatusNotFound)
	if audited(s, "admin.workspace_quota_update", nil) != 3 {
		t.Fatal("the quota changes are not in the audit log")
	}
	// Another workspace is not held to a limit of this one.
	updateAdminSettings(ada, map[string]any{"quota.default_bases": 0}).wantStatus(http.StatusOK)
	createBase(ada, ws.ID, "Five")
}

func TestAttachmentQuota(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.DataDir = t.TempDir() })
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	table := createTable(ada, base.ID, "Tasks")
	files := addField(ada, table.ID, "Files", "attachment", nil)
	records := addRecords(ada, table, "one", "two")
	path := func(r api.Record) string {
		return url("tables", table.ID.String(), "records", r.ID.String(), "fields", files.ID.String(), "attachments")
	}
	text := []byte(strings.Repeat("a", 600))

	ada.ok(http.MethodPut, adminURL("workspaces", ws.ID.String(), "quota"), map[string]any{"maxAttachmentBytes": 1000}, nil)
	uploadAttachment(ada, path(records[0]), "a.txt", text).wantStatus(http.StatusCreated)
	r := uploadAttachment(ada, path(records[1]), "b.txt", text)
	r.refused(http.StatusForbidden, "attachment storage limit")
	if !strings.Contains(string(r.body), "quota-exceeded") {
		t.Fatalf("the problem has no type: %s", r.body)
	}

	var page admin.WorkspaceList
	ada.ok(http.MethodGet, adminURL("workspaces"), nil, &page)
	if page.Items[0].Usage.AttachmentBytes != 600 {
		t.Fatalf("usage %d bytes, want 600", page.Items[0].Usage.AttachmentBytes)
	}
	// The file that is there stays when the limit drops below it.
	ada.ok(http.MethodPut, adminURL("workspaces", ws.ID.String(), "quota"), map[string]any{"maxAttachmentBytes": 100}, nil)
	ada.ok(http.MethodGet, adminURL("workspaces"), nil, &page)
	if page.Items[0].Usage.AttachmentBytes != 600 {
		t.Fatal("a lower limit removed a file")
	}
	uploadAttachment(ada, path(records[1]), "c.txt", []byte("tiny")).wantStatus(http.StatusForbidden)
	// Without a limit the upload works again, through the instance default too.
	ada.ok(http.MethodPut, adminURL("workspaces", ws.ID.String(), "quota"), map[string]any{}, nil)
	uploadAttachment(ada, path(records[1]), "d.txt", text).wantStatus(http.StatusCreated)
	updateAdminSettings(ada, map[string]any{"quota.default_attachment_bytes": 1300}).wantStatus(http.StatusOK)
	uploadAttachment(ada, path(records[1]), "e.txt", text).refused(http.StatusForbidden, "limit")
}

func TestAdminChangesAreAudited(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	ada.ok(http.MethodPut, adminURL("workspaces", ws.ID.String(), "quota"), map[string]any{"maxBases": 4}, nil)
	var n int
	if err := s.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM deskdb.audit_events WHERE action = 'admin.workspace_quota_update' AND workspace_id = $1`, ws.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("workspace quota events: %d, %v", n, err)
	}
	// The settings are recorded without secrets and with before and after.
	updateAdminSettings(ada, map[string]any{"quota.default_bases": 5}).wantStatus(http.StatusOK)
	updateAdminSettings(ada, map[string]any{"quota.default_bases": 6}).wantStatus(http.StatusOK)
	if audited(s, "admin.setting_update", map[string]string{"key": "quota.default_bases"}) != 2 {
		t.Fatal("setting changes not audited")
	}
}

// assertEveryAdminRouteIsHere compares the routes a test exercised with the
// admin routes in the API description.
func assertEveryAdminRouteIsHere(t *testing.T, exercised []string) {
	t.Helper()
	data, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, e := range exercised {
		have[e] = true
	}
	for path, ops := range doc.Paths {
		if !strings.HasPrefix(path, apiPrefix+"/admin") {
			continue
		}
		for method := range ops {
			key := strings.ToUpper(method) + " " + regexp.MustCompile(`\{[^}]*\}`).ReplaceAllString(path, "{}")
			if !have[key] {
				t.Errorf("%s is an admin route that this test does not try as a non-admin: add it to routes in TestOnlyInstanceAdminsReachTheAdminAPI (authz_matrix_test.go already tries every admin route in the API description as every kind of caller)", key)
			}
		}
	}
}

// addMember makes an account a member of a workspace.
func (s *server) addMember(workspace, user uuid.UUID, role string) {
	s.t.Helper()
	if _, err := s.pool.Exec(context.Background(),
		`INSERT INTO deskdb.memberships (workspace_id, user_id, role) VALUES ($1, $2, $3)`, workspace, user, role); err != nil {
		s.t.Fatal(err)
	}
}

// auth_RegistrationInfo mirrors the sign-in page's view of the policy.
type auth_RegistrationInfo struct {
	Mode           string `json:"mode"`
	PasswordSignUp bool   `json:"passwordSignUp"`
}
