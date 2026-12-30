package admin

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/pqsign"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/scorecard/scorecardtest"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/testutil"
)

// Tests of the setup scorecard (#88): each check in its passing and failing
// states, the alerting rule and the update check.

type card struct{ *scorecardtest.Card }

// adminChecks are the checks this package defines, in the order the app adds them.
func adminChecks() []scorecard.Check {
	var all []scorecard.Check
	for _, g := range [][]scorecard.Check{
		EntryChecks(), AccessChecks(), PostgresChecks(), ServerChecks(), DatabaseChecks(),
		FilesystemChecks(), RoleChecks(), TLSChecks(), PostQuantumChecks(), PgConnChecks(),
	} {
		all = append(all, g...)
	}
	return all
}

// adminScorecard is a scorecard of adminChecks.
func adminScorecard() *scorecard.Scorecard {
	sc := scorecard.New()
	sc.Add(adminChecks()...)
	return sc
}

func newCard(t *testing.T) *card {
	t.Helper()
	return &card{scorecardtest.New(t, adminChecks(), DefineEmail, DefineScorecard, destinations.DefineSettings)}
}

func TestPublicOriginCheck(t *testing.T) {
	c := newCard(t)
	for _, tc := range []struct {
		origin string
		status scorecard.Status
		code   string
	}{
		{"https://desk.example.org", scorecard.StatusPass, "https"},
		{"http://desk.example.org", scorecard.StatusFailing, "http"},
		{"http://localhost:8080", scorecard.StatusWarning, "local_http"},
		{"", scorecard.StatusFailing, "no_origin"},
	} {
		c.Cfg.PublicOrigin = tc.origin
		c.Want("public_origin", tc.status, tc.code)
	}
}

func TestHTTPSRequestsCheck(t *testing.T) {
	c := newCard(t)
	c.Cfg.PublicOrigin, c.Cfg.SecureCookies = "https://desk.example.org", true
	proxy := netip.MustParsePrefix("10.0.0.0/8")

	c.Want("https_requests", scorecard.StatusSkipped, "offline") // no running server (deskdb doctor)

	c.Env.Schemes = &httpx.SchemeStats{}
	c.Want("https_requests", scorecard.StatusWarning, "no_data")

	send := func(remote, proto string, trusted []netip.Prefix) {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/session", nil)
		r.RemoteAddr = remote
		if proto != "" {
			r.Header.Set("X-Forwarded-Proto", proto)
		}
		c.Env.Schemes.Record(r, trusted)
	}
	// A proxy that is not trusted: its X-Forwarded-Proto is ignored, so the
	// server sees plain HTTP. This is the misconfiguration the check is for.
	send("10.0.0.5:4000", "https", nil)
	c.Want("https_requests", scorecard.StatusFailing, "plain")
	// Health probes are no evidence either way.
	probe := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	probe.RemoteAddr = "127.0.0.1:1"
	c.Env.Schemes.Record(probe, nil)
	if s := c.Env.Schemes.Snapshot(); s.HTTP != 1 || s.HTTPS != 0 {
		t.Fatalf("snapshot %+v", s)
	}
	// With the proxy trusted the same request counts as HTTPS.
	send("10.0.0.5:4000", "http, https", []netip.Prefix{proxy})
	c.Want("https_requests", scorecard.StatusPass, "https")
	// Not applicable while the address is not HTTPS at all.
	c.Cfg.SecureCookies = false
	c.Want("https_requests", scorecard.StatusSkipped, "not_https")
}

func TestRecoveryKitCheck(t *testing.T) {
	c := newCard(t)
	ctx := context.Background()
	// No kit yet (an upgraded install before the server made one): failing.
	c.Want("secret_key", scorecard.StatusFailing, "unconfirmed")
	k, err := secrets.NewKeyring(1, bytes.Repeat([]byte{7}, secrets.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := recovery.Ensure(ctx, c.Pool, k); err != nil {
		t.Fatal(err)
	}
	// The server makes the signing key through the owner (M5 review S2).
	if err := pqsign.NewStore(testutil.OwnerPool(t, c.Pool), k).Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	c.Want("secret_key", scorecard.StatusFailing, "unconfirmed")
	if err := recovery.Confirm(ctx, c.Pool, k, "https://x", c.Actor(), "0000-0000"); !errors.Is(err, recovery.ErrBadCode) {
		t.Fatalf("a wrong code confirmed the kit: %v", err)
	}
	c.Want("secret_key", scorecard.StatusFailing, "unconfirmed")
	kit, err := recovery.Build(ctx, c.Pool, k, "https://x")
	if err != nil {
		t.Fatal(err)
	}
	if err := recovery.Confirm(ctx, c.Pool, k, "https://x", c.Actor(), strings.ToLower(kit.CheckCode)); err != nil {
		t.Fatal(err)
	}
	c.Want("secret_key", scorecard.StatusPass, "ok")
	// A new recovery key means a new kit to save.
	if _, err := recovery.Rotate(ctx, c.Pool, k, c.Actor()); err != nil {
		t.Fatal(err)
	}
	c.Want("secret_key", scorecard.StatusFailing, "unconfirmed")
}

func TestEmailCheck(t *testing.T) {
	c := newCard(t)
	ctx := context.Background()
	c.Want("email", scorecard.StatusWarning, "unset")
	c.Set(KeyMailHost, "smtp.example.org")
	c.Want("email", scorecard.StatusWarning, "untested")
	if err := settings.WriteState(ctx, c.Pool, stateEmailTest, emailTestState{OK: false, At: time.Now(), Host: "smtp.example.org", Error: "connection refused"}); err != nil {
		t.Fatal(err)
	}
	c.Want("email", scorecard.StatusFailing, "failed")
	if got := c.Run("email"); !strings.Contains(got.Detail, "connection refused") {
		t.Fatalf("the failure is not shown: %s", got.Detail)
	}
	if err := settings.WriteState(ctx, c.Pool, stateEmailTest, emailTestState{OK: true, At: time.Now(), Host: "smtp.example.org"}); err != nil {
		t.Fatal(err)
	}
	c.Want("email", scorecard.StatusPass, "ok")
	c.Set(KeyMailHost, "other.example.org")
	c.Want("email", scorecard.StatusWarning, "changed")
}

func TestRegistrationCheck(t *testing.T) {
	c := newCard(t)
	c.Want("registration", scorecard.StatusPass, "closed")
	c.Set(settings.KeyRegistrationMode, settings.RegistrationOpen)
	// Open registration without a limit on workspaces per person also says so.
	c.Want("registration", scorecard.StatusFailing, "open_unlimited")
	c.Set(settings.KeyQuotaWorkspacesPerUser, 2)
	c.Want("registration", scorecard.StatusFailing, "open")
	c.Set(settings.KeyRegistrationMode, settings.RegistrationDomains)
	c.Want("registration", scorecard.StatusWarning, "no_domains")
	c.Set(settings.KeyRegistrationDomains, []string{"example.org"})
	c.Want("registration", scorecard.StatusPass, "domains")
}

func TestAdminsCheck(t *testing.T) {
	c := newCard(t)
	ctx := context.Background()
	c.Want("admins", scorecard.StatusWarning, "one") // nobody at all
	c.AddAdmin("one@example.org")
	c.Want("admins", scorecard.StatusWarning, "one")
	// A tested e-mail server is a recovery path for the one admin.
	if err := settings.WriteState(ctx, c.Pool, stateEmailTest, emailTestState{OK: true, At: time.Now(), Host: "smtp.example.org"}); err != nil {
		t.Fatal(err)
	}
	c.Want("admins", scorecard.StatusPass, "recovery")
	c.AddAdmin("two@example.org")
	c.Want("admins", scorecard.StatusPass, "two")
}

func TestPostgresCheck(t *testing.T) {
	c := newCard(t)
	c.Want("postgres", scorecard.StatusPass, "ok")
	// A pool larger than the server's connections is a warning.
	c.Cfg.Limits.DBPoolSize = 100000
	c.Want("postgres", scorecard.StatusWarning, "connections")
}

func TestDiskCheck(t *testing.T) {
	c := newCard(t)
	t.Cleanup(func() { diskSpace = defaultDiskSpace })
	diskSpace = func(string) (int64, int64) { return 50, 100 }
	c.Want("disk", scorecard.StatusPass, "ok")
	diskSpace = func(dir string) (int64, int64) { return 5, 100 }
	c.Want("disk", scorecard.StatusFailing, "low")
	diskSpace = func(string) (int64, int64) { return -1, -1 }
	c.Want("disk", scorecard.StatusSkipped, "unknown")
	// The backup directory is checked too, when backups are local.
	var seen []string
	diskSpace = func(dir string) (int64, int64) { seen = append(seen, dir); return 50, 100 }
	c.Set(destinations.KeyLocalDir, "/srv/backups-not-created-yet/deeper")
	c.Want("disk", scorecard.StatusPass, "ok")
	if len(seen) != 2 {
		t.Fatalf("checked %v, want the data and the backup disk", seen)
	}
}

func TestUpdateCheckIsOffByDefaultAndMakesNoCall(t *testing.T) {
	c := newCard(t)
	ctx := context.Background()
	calls := 0
	ops := &Ops{pool: c.Pool, cfg: c.Cfg, store: c.Settings, version: "1.2.3", scorecard: c.SC,
		fetchLatest: func(context.Context) (string, error) { calls++; return "v1.2.3", nil }}

	c.Want("updates", scorecard.StatusSkipped, "off")
	if err := ops.RunScorecardTick(ctx); err != nil || calls != 0 {
		t.Fatalf("a tick with update checks off: err %v, %d calls", err, calls)
	}

	c.Set(KeyUpdateCheck, true)
	c.Want("updates", scorecard.StatusWarning, "pending")
	if err := ops.RunScorecardTick(ctx); err != nil || calls != 1 {
		t.Fatalf("first tick: err %v, %d calls", err, calls)
	}
	c.Want("updates", scorecard.StatusPass, "ok")
	// Once a day: the next tick reuses the answer.
	if err := ops.RunScorecardTick(ctx); err != nil || calls != 1 {
		t.Fatalf("second tick: err %v, %d calls", err, calls)
	}

	// A newer release is a warning; a development build only informs.
	if err := settings.WriteState(ctx, c.Pool, stateUpdate, updateState{Latest: "v1.3.0", CheckedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	c.Want("updates", scorecard.StatusWarning, "outdated")
	c.Env.Version = "0.0.0-dev"
	c.Want("updates", scorecard.StatusSkipped, "dev")
	c.Env.Version = "1.2.3"

	// A failed look-up is shown, and retried after an hour, not a day.
	if err := settings.WriteState(ctx, c.Pool, stateUpdate, updateState{CheckedAt: time.Now().Add(-2 * time.Hour), Error: "boom"}); err != nil {
		t.Fatal(err)
	}
	c.Want("updates", scorecard.StatusWarning, "error")
	ops.fetchLatest = func(context.Context) (string, error) { calls++; return "", errors.New("offline") }
	if err := ops.RunScorecardTick(ctx); err != nil || calls != 2 {
		t.Fatalf("retry: err %v, %d calls", err, calls)
	}
	c.Want("updates", scorecard.StatusWarning, "error")
}

func TestReleaseComparison(t *testing.T) {
	for _, tc := range []struct {
		latest, current string
		newer           bool
	}{
		{"v1.3.0", "1.2.3", true}, {"1.2.3", "v1.2.3", false}, {"v1.2.4", "1.2.3", true},
		{"v1.2.3", "1.10.0", false}, {"v2.0.0", "1.99.99", true}, {"nightly", "1.0.0", false},
	} {
		if got := newerRelease(tc.latest, tc.current); got != tc.newer {
			t.Errorf("newerRelease(%q, %q) = %v", tc.latest, tc.current, got)
		}
	}
	if validRelease("0.0.0-dev") || !validRelease("v1.2.3") {
		t.Error("validRelease")
	}
}

// alertOps builds Ops with a real alert store and mail queue, and a clock the
// test moves, so that alerts can be counted.
func alertOps(t *testing.T, c *card) (*Ops, func() int, *time.Time) {
	t.Helper()
	q := jobs.New(c.Pool, jobs.Options{})
	ms, err := mail.New(c.Cfg, q, testutil.Logger(t), mail.Options{})
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Now().UTC()
	store, err := alerts.New(alerts.Options{Pool: c.Pool, Queue: q, Mail: ms, Now: func() time.Time { return clock }})
	if err != nil {
		t.Fatal(err)
	}
	ops := &Ops{pool: c.Pool, cfg: c.Cfg, store: c.Settings, version: "1.2.3", scorecard: adminScorecard(), mail: ms, alerts: store}
	count := func() int {
		var n int
		if err := c.Pool.QueryRow(context.Background(), `SELECT count(*) FROM deskdb.jobs WHERE kind = $1`, mail.KindSend).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	return ops, count, &clock
}

func TestAdminsAreToldOncePerAlertAndDay(t *testing.T) {
	c := newCard(t)
	ctx := context.Background()
	ops, sent, clock := alertOps(t, c)
	ops.scorecard = scorecard.New()
	failing := true
	ops.scorecard.Add(scorecard.Check{ID: "flaky", Title: "Flaky", Why: "w", Run: func(context.Context, *scorecard.CheckEnv) (scorecard.Result, error) {
		if failing {
			return scorecard.Result{Status: scorecard.StatusFailing, Code: "bad", Detail: "it is bad"}, nil
		}
		return scorecard.Result{Status: scorecard.StatusPass, Code: "ok", Detail: "fine"}, nil
	}})
	ops.scorecard.Add(scorecard.Check{ID: "warn", Title: "Warn", Why: "w", Run: func(context.Context, *scorecard.CheckEnv) (scorecard.Result, error) {
		return scorecard.Result{Status: scorecard.StatusWarning, Code: "w", Detail: "meh"}, nil
	}})
	c.AddAdmin("a@example.org")
	c.AddAdmin("b@example.org")
	start := *clock
	tick := func(after time.Duration) {
		t.Helper()
		*clock = start.Add(after)
		if err := ops.alertFailing(ctx, ops.scorecard.Evaluate(ctx, c.Env)); err != nil {
			t.Fatal(err)
		}
	}
	open := func() int {
		t.Helper()
		ov, err := ops.alerts.List(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		return len(ov.Open)
	}

	tick(0) // turned failing: both admins hear of it, once; a warning tells nobody
	if n := sent(); n != 2 || open() != 1 {
		t.Fatalf("%d messages and %d open alerts after the first failure, want 2 and 1", n, open())
	}
	tick(time.Minute) // still failing, same day: nothing new
	if n := sent(); n != 2 {
		t.Fatalf("%d messages while it stays failing, want 2", n)
	}
	failing = false
	tick(2 * time.Minute)
	if open() != 0 {
		t.Fatal("the alert stays open after the check passes")
	}
	failing = true
	tick(3 * time.Minute) // flapping: at most once a day
	if n := sent(); n != 2 || open() != 1 {
		t.Fatalf("%d messages after a flap within a day, want 2", n)
	}
	tick(25 * time.Hour) // still failing the next day: one reminder
	if n := sent(); n != 4 {
		t.Fatalf("%d messages the next day, want 4", n)
	}
}

// An acknowledgement covers what the admin saw: a higher severity, or a new
// member of the alert, brings it back to the banner and tells the channels.
func TestAcknowledgedAlertComesBackWhenItGetsWorse(t *testing.T) {
	c := newCard(t)
	ctx := context.Background()
	ops, sent, clock := alertOps(t, c)
	admin := c.AddAdmin("a@example.org")
	unacked := func(key string) bool {
		t.Helper()
		ov, err := ops.alerts.List(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range ov.Open {
			if a.Key == key {
				return a.AcknowledgedAt == nil
			}
		}
		t.Fatalf("no open alert %s", key)
		return false
	}
	ack := func(key string) {
		t.Helper()
		ov, err := ops.alerts.List(ctx, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range ov.Open {
			if a.Key == key {
				if _, err := ops.alerts.Acknowledge(ctx, a.ID, admin); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	raise := func(key string, sev alerts.Severity, args map[string]any) {
		t.Helper()
		if err := ops.alerts.Raise(ctx, key, sev, args); err != nil {
			t.Fatal(err)
		}
	}

	raise("tls.certificate_expiring", alerts.SeverityWarning, map[string]any{"days": 19})
	if sent() != 1 {
		t.Fatalf("%d messages for the warning, want 1", sent())
	}
	ack("tls.certificate_expiring")
	raise("tls.certificate_expiring", alerts.SeverityWarning, map[string]any{"days": 18})
	if unacked("tls.certificate_expiring") || sent() != 1 {
		t.Fatal("the same severity must stay acknowledged and silent")
	}
	*clock = clock.Add(13 * 24 * time.Hour)
	raise("tls.certificate_expiring", alerts.SeverityCritical, map[string]any{"days": 5})
	if !unacked("tls.certificate_expiring") || sent() != 2 {
		t.Fatalf("a critical alert must be back in the banner and sent (unacked=%v, %d messages)", unacked("tls.certificate_expiring"), sent())
	}

	// A set alert: a member that joins is news, one that leaves or stays is not.
	raise("scorecard.failing", alerts.SeverityWarning, map[string]any{"members": []string{"a"}})
	ack("scorecard.failing")
	raise("scorecard.failing", alerts.SeverityWarning, map[string]any{"members": []string{"a"}})
	if unacked("scorecard.failing") {
		t.Fatal("the same members must stay acknowledged")
	}
	*clock = clock.Add(24 * time.Hour)
	raise("scorecard.failing", alerts.SeverityWarning, map[string]any{"members": []string{"a", "b"}})
	if !unacked("scorecard.failing") {
		t.Fatal("a new failing check must bring the alert back")
	}
}
