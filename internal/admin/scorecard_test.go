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

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/fsinfo"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/pqsign"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/testutil"
)

// Tests of the setup scorecard (#88): each check in its passing and failing
// states, the alerting rule and the update check.

type card struct {
	t    *testing.T
	pool *pgxpool.Pool
	cfg  *kernel.Config
	st   *settings.Store
	env  *CheckEnv
	sc   *Scorecard
}

func newCard(t *testing.T) *card {
	t.Helper()
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	cfg := testutil.Config(t, pool)
	st := settings.New(pool, nil)
	settings.DefineInstance(st)
	DefineEmail(st)
	DefineScorecard(st)
	destinations.DefineSettings(st)
	return &card{
		t: t, pool: pool, cfg: cfg, st: st, sc: NewScorecard(),
		env: &CheckEnv{Pool: pool, Cfg: cfg, Settings: st, Version: "1.2.3"},
	}
}

func (c *card) run(id string) Result {
	c.t.Helper()
	for _, r := range c.sc.Evaluate(context.Background(), c.env) {
		if r.ID == id {
			if r.Why == "" || r.Title == "" || r.Detail == "" {
				c.t.Fatalf("%s: incomplete row %+v", id, r)
			}
			return Result{Status: r.Status, Code: r.Code, Detail: r.Detail}
		}
	}
	c.t.Fatalf("no check %q", id)
	return Result{}
}

func (c *card) want(id string, status Status, code string) {
	c.t.Helper()
	got := c.run(id)
	if got.Status != status || got.Code != code {
		c.t.Fatalf("%s: got %s/%s (%s), want %s/%s", id, got.Status, got.Code, got.Detail, status, code)
	}
}

func (c *card) set(key string, value any) {
	c.t.Helper()
	if err := c.st.Update(context.Background(), c.admin(), map[string]any{key: value}); err != nil {
		c.t.Fatalf("set %s: %v", key, err)
	}
}

// admin returns the id of a user to attribute settings changes to.
func (c *card) admin() uuid.UUID {
	c.t.Helper()
	var id uuid.UUID
	err := c.pool.QueryRow(context.Background(), `SELECT id FROM deskdb.users WHERE email = 'actor@example.org'`).Scan(&id)
	if err != nil {
		id = testutil.NewUser(c.t, c.pool, "actor@example.org", "Actor").ID
	}
	return id
}

func (c *card) addAdmin(email string) uuid.UUID {
	c.t.Helper()
	u := testutil.NewUser(c.t, c.pool, email, email)
	if _, err := c.pool.Exec(context.Background(), `UPDATE deskdb.users SET is_admin = true WHERE id = $1`, u.ID); err != nil {
		c.t.Fatal(err)
	}
	return u.ID
}

func TestRegistryHasEveryCheckAndRefusesDuplicates(t *testing.T) {
	sc := NewScorecard()
	var ids []string
	for _, c := range sc.Checks() {
		ids = append(ids, c.ID)
		if c.Title == "" || c.Why == "" || (c.Fix.Section == "" && c.Fix.Setting == "" && c.Fix.Action == "") {
			t.Errorf("%s needs a title, a reason and a place to fix it", c.ID)
		}
	}
	want := "public_origin https_requests backups backup_tools secret_key email registration admins admin_2fa postgres dead_jobs disk updates" +
		" db_checksums db_checksum_failures db_collation db_wraparound db_transactions db_replication_slots db_tls db_clock filesystem backup_encryption backup_location backup_offsite db_role backup_verified tls_certificate post_quantum_transport pitr" +
		" table_health" +
		" ai_tls ai_private_endpoint ai_redaction" +
		" agents_https agents_unused agents_manage agents_idle_power" +
		" sql_role sql_unused" +
		" personal_unflagged personal_idle_token"
	if strings.Join(ids, " ") != want {
		t.Fatalf("checks: %v", ids)
	}
	// A module adds its own check.
	sc = &Scorecard{checks: sc.checks[:0:0]} // only the custom checks run without a database
	sc.Add(Check{ID: "mine", Title: "Mine", Why: "w", Run: func(context.Context, *CheckEnv) (Result, error) {
		return Result{Status: StatusPass, Detail: "ok"}, nil
	}})
	sc.Add(Check{ID: "broken", Title: "Broken", Why: "w", Run: func(context.Context, *CheckEnv) (Result, error) {
		return Result{}, errors.New("boom")
	}})
	rows := sc.Evaluate(context.Background(), &CheckEnv{})
	last := rows
	if last[0].Status != StatusPass || last[1].Status != StatusWarning || !strings.Contains(last[1].Detail, "boom") {
		t.Fatalf("custom checks: %+v", last)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("a duplicate ID did not panic")
			}
		}()
		sc.Add(Check{ID: "mine", Run: func(context.Context, *CheckEnv) (Result, error) { return Result{}, nil }})
	}()
}

func TestPublicOriginCheck(t *testing.T) {
	c := newCard(t)
	for _, tc := range []struct {
		origin string
		status Status
		code   string
	}{
		{"https://desk.example.org", StatusPass, "https"},
		{"http://desk.example.org", StatusFailing, "http"},
		{"http://localhost:8080", StatusWarning, "local_http"},
		{"", StatusFailing, "no_origin"},
	} {
		c.cfg.PublicOrigin = tc.origin
		c.want("public_origin", tc.status, tc.code)
	}
}

func TestHTTPSRequestsCheck(t *testing.T) {
	c := newCard(t)
	c.cfg.PublicOrigin, c.cfg.SecureCookies = "https://desk.example.org", true
	proxy := netip.MustParsePrefix("10.0.0.0/8")

	c.want("https_requests", StatusSkipped, "offline") // no running server (deskdb doctor)

	c.env.Schemes = &httpx.SchemeStats{}
	c.want("https_requests", StatusWarning, "no_data")

	send := func(remote, proto string, trusted []netip.Prefix) {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/session", nil)
		r.RemoteAddr = remote
		if proto != "" {
			r.Header.Set("X-Forwarded-Proto", proto)
		}
		c.env.Schemes.Record(r, trusted)
	}
	// A proxy that is not trusted: its X-Forwarded-Proto is ignored, so the
	// server sees plain HTTP. This is the misconfiguration the check is for.
	send("10.0.0.5:4000", "https", nil)
	c.want("https_requests", StatusFailing, "plain")
	// Health probes are no evidence either way.
	probe := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	probe.RemoteAddr = "127.0.0.1:1"
	c.env.Schemes.Record(probe, nil)
	if s := c.env.Schemes.Snapshot(); s.HTTP != 1 || s.HTTPS != 0 {
		t.Fatalf("snapshot %+v", s)
	}
	// With the proxy trusted the same request counts as HTTPS.
	send("10.0.0.5:4000", "http, https", []netip.Prefix{proxy})
	c.want("https_requests", StatusPass, "https")
	// Not applicable while the address is not HTTPS at all.
	c.cfg.SecureCookies = false
	c.want("https_requests", StatusSkipped, "not_https")
}

func TestBackupsCheck(t *testing.T) {
	c := newCard(t)
	// Never configured: the daily default is in force (M5-S04).
	c.want("backups", StatusWarning, "none_yet")
	c.set(destinations.KeySchedule, "") // switched off on purpose
	c.want("backups", StatusFailing, "none")
	c.set(destinations.KeySchedule, "@daily")
	c.want("backups", StatusWarning, "none_yet")

	insert := func(status string, finished time.Time) {
		_, err := c.pool.Exec(context.Background(), `
			INSERT INTO deskdb.backup_runs (trigger, status, finished_at) VALUES ('scheduled', $1, $2)`, status, finished)
		if err != nil {
			t.Fatal(err)
		}
	}
	insert("failed", time.Now())
	c.want("backups", StatusFailing, "never_succeeded")
	insert("succeeded", time.Now().Add(-72*time.Hour))
	c.want("backups", StatusFailing, "stale")
	insert("succeeded", time.Now().Add(-3*time.Hour))
	c.want("backups", StatusPass, "ok")
	// A later failure does not hide the fresh success: the last backup is recent.
	insert("failed", time.Now())
	c.want("backups", StatusPass, "ok")
}

func TestRecoveryKitCheck(t *testing.T) {
	c := newCard(t)
	ctx := context.Background()
	// No kit yet (an upgraded install before the server made one): failing.
	c.want("secret_key", StatusFailing, "unconfirmed")
	k, err := secrets.NewKeyring(1, bytes.Repeat([]byte{7}, secrets.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := recovery.Ensure(ctx, c.pool, k); err != nil {
		t.Fatal(err)
	}
	// The server makes the signing key through the owner (M5 review S2).
	if err := pqsign.NewStore(testutil.OwnerPool(t, c.pool), k).Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	c.want("secret_key", StatusFailing, "unconfirmed")
	if err := recovery.Confirm(ctx, c.pool, k, "https://x", c.admin(), "0000-0000"); !errors.Is(err, recovery.ErrBadCode) {
		t.Fatalf("a wrong code confirmed the kit: %v", err)
	}
	c.want("secret_key", StatusFailing, "unconfirmed")
	kit, err := recovery.Build(ctx, c.pool, k, "https://x")
	if err != nil {
		t.Fatal(err)
	}
	if err := recovery.Confirm(ctx, c.pool, k, "https://x", c.admin(), strings.ToLower(kit.CheckCode)); err != nil {
		t.Fatal(err)
	}
	c.want("secret_key", StatusPass, "ok")
	// A new recovery key means a new kit to save.
	if _, err := recovery.Rotate(ctx, c.pool, k, c.admin()); err != nil {
		t.Fatal(err)
	}
	c.want("secret_key", StatusFailing, "unconfirmed")
}

func TestEmailCheck(t *testing.T) {
	c := newCard(t)
	ctx := context.Background()
	c.want("email", StatusWarning, "unset")
	c.set(KeyMailHost, "smtp.example.org")
	c.want("email", StatusWarning, "untested")
	if err := writeState(ctx, c.pool, stateEmailTest, emailTestState{OK: false, At: time.Now(), Host: "smtp.example.org", Error: "connection refused"}); err != nil {
		t.Fatal(err)
	}
	c.want("email", StatusFailing, "failed")
	if got := c.run("email"); !strings.Contains(got.Detail, "connection refused") {
		t.Fatalf("the failure is not shown: %s", got.Detail)
	}
	if err := writeState(ctx, c.pool, stateEmailTest, emailTestState{OK: true, At: time.Now(), Host: "smtp.example.org"}); err != nil {
		t.Fatal(err)
	}
	c.want("email", StatusPass, "ok")
	c.set(KeyMailHost, "other.example.org")
	c.want("email", StatusWarning, "changed")
}

func TestRegistrationCheck(t *testing.T) {
	c := newCard(t)
	c.want("registration", StatusPass, "closed")
	c.set(settings.KeyRegistrationMode, settings.RegistrationOpen)
	// Open registration without a limit on workspaces per person also says so.
	c.want("registration", StatusFailing, "open_unlimited")
	c.set(settings.KeyQuotaWorkspacesPerUser, 2)
	c.want("registration", StatusFailing, "open")
	c.set(settings.KeyRegistrationMode, settings.RegistrationDomains)
	c.want("registration", StatusWarning, "no_domains")
	c.set(settings.KeyRegistrationDomains, []string{"example.org"})
	c.want("registration", StatusPass, "domains")
}

func TestAdminsAndSecondFactorChecks(t *testing.T) {
	c := newCard(t)
	ctx := context.Background()
	c.want("admins", StatusWarning, "one") // nobody at all
	first := c.addAdmin("one@example.org")
	c.want("admins", StatusWarning, "one")
	c.want("admin_2fa", StatusWarning, "missing")
	// A tested e-mail server is a recovery path for the one admin.
	if err := writeState(ctx, c.pool, stateEmailTest, emailTestState{OK: true, At: time.Now(), Host: "smtp.example.org"}); err != nil {
		t.Fatal(err)
	}
	c.want("admins", StatusPass, "recovery")
	second := c.addAdmin("two@example.org")
	c.want("admins", StatusPass, "two")

	// One admin with an authenticator app, one with a passkey.
	if _, err := c.pool.Exec(ctx, `INSERT INTO deskdb.user_totp (user_id, secret, confirmed_at) VALUES ($1, '\x00', now())`, first); err != nil {
		t.Fatal(err)
	}
	c.want("admin_2fa", StatusWarning, "missing")
	if _, err := c.pool.Exec(ctx, `
		INSERT INTO deskdb.user_passkeys (user_id, credential_id, name, data) VALUES ($1, '\x01', 'key', '{}')`, second); err != nil {
		t.Fatal(err)
	}
	c.want("admin_2fa", StatusPass, "ok")
	// An unconfirmed authenticator does not count, and neither does a disabled admin.
	if _, err := c.pool.Exec(ctx, `UPDATE deskdb.user_totp SET confirmed_at = NULL`); err != nil {
		t.Fatal(err)
	}
	c.want("admin_2fa", StatusWarning, "missing")
	if _, err := c.pool.Exec(ctx, `UPDATE deskdb.users SET disabled_at = now() WHERE id = $1`, first); err != nil {
		t.Fatal(err)
	}
	c.want("admin_2fa", StatusPass, "ok")
}

func TestPostgresCheck(t *testing.T) {
	c := newCard(t)
	c.want("postgres", StatusPass, "ok")
	// A pool larger than the server's connections is a warning.
	c.cfg.Limits.DBPoolSize = 100000
	c.want("postgres", StatusWarning, "connections")
}

func TestDeadJobsCheck(t *testing.T) {
	c := newCard(t)
	c.want("dead_jobs", StatusPass, "ok")
	insert := func(finished time.Time) {
		_, err := c.pool.Exec(context.Background(), `
			INSERT INTO deskdb.jobs (kind, state, max_attempts, attempts, finished_at) VALUES ('x', 'dead', 3, 3, $1)`, finished)
		if err != nil {
			t.Fatal(err)
		}
	}
	insert(time.Now().Add(-2 * time.Hour)) // dead, but not for a day yet
	c.want("dead_jobs", StatusPass, "ok")
	insert(time.Now().Add(-30 * time.Hour))
	c.want("dead_jobs", StatusFailing, "dead")
}

func TestDiskCheck(t *testing.T) {
	c := newCard(t)
	t.Cleanup(func() { diskSpace = defaultDiskSpace })
	diskSpace = func(string) (int64, int64) { return 50, 100 }
	c.want("disk", StatusPass, "ok")
	diskSpace = func(dir string) (int64, int64) { return 5, 100 }
	c.want("disk", StatusFailing, "low")
	diskSpace = func(string) (int64, int64) { return -1, -1 }
	c.want("disk", StatusSkipped, "unknown")
	// The backup directory is checked too, when backups are local.
	var seen []string
	diskSpace = func(dir string) (int64, int64) { seen = append(seen, dir); return 50, 100 }
	c.set(destinations.KeyLocalDir, "/srv/backups-not-created-yet/deeper")
	c.want("disk", StatusPass, "ok")
	if len(seen) != 2 {
		t.Fatalf("checked %v, want the data and the backup disk", seen)
	}
}

func TestUpdateCheckIsOffByDefaultAndMakesNoCall(t *testing.T) {
	c := newCard(t)
	ctx := context.Background()
	calls := 0
	ops := &Ops{pool: c.pool, cfg: c.cfg, store: c.st, version: "1.2.3", scorecard: c.sc,
		fetchLatest: func(context.Context) (string, error) { calls++; return "v1.2.3", nil }}

	c.want("updates", StatusSkipped, "off")
	if err := ops.RunScorecardTick(ctx); err != nil || calls != 0 {
		t.Fatalf("a tick with update checks off: err %v, %d calls", err, calls)
	}

	c.set(KeyUpdateCheck, true)
	c.want("updates", StatusWarning, "pending")
	if err := ops.RunScorecardTick(ctx); err != nil || calls != 1 {
		t.Fatalf("first tick: err %v, %d calls", err, calls)
	}
	c.want("updates", StatusPass, "ok")
	// Once a day: the next tick reuses the answer.
	if err := ops.RunScorecardTick(ctx); err != nil || calls != 1 {
		t.Fatalf("second tick: err %v, %d calls", err, calls)
	}

	// A newer release is a warning; a development build only informs.
	if err := writeState(ctx, c.pool, stateUpdate, updateState{Latest: "v1.3.0", CheckedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	c.want("updates", StatusWarning, "outdated")
	c.env.Version = "0.0.0-dev"
	c.want("updates", StatusSkipped, "dev")
	c.env.Version = "1.2.3"

	// A failed look-up is shown, and retried after an hour, not a day.
	if err := writeState(ctx, c.pool, stateUpdate, updateState{CheckedAt: time.Now().Add(-2 * time.Hour), Error: "boom"}); err != nil {
		t.Fatal(err)
	}
	c.want("updates", StatusWarning, "error")
	ops.fetchLatest = func(context.Context) (string, error) { calls++; return "", errors.New("offline") }
	if err := ops.RunScorecardTick(ctx); err != nil || calls != 2 {
		t.Fatalf("retry: err %v, %d calls", err, calls)
	}
	c.want("updates", StatusWarning, "error")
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
	q := jobs.New(c.pool, jobs.Options{})
	ms, err := mail.New(c.cfg, q, testutil.Logger(t), mail.Options{})
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Now().UTC()
	store, err := alerts.New(alerts.Options{Pool: c.pool, Queue: q, Mail: ms, Now: func() time.Time { return clock }})
	if err != nil {
		t.Fatal(err)
	}
	ops := &Ops{pool: c.pool, cfg: c.cfg, store: c.st, version: "1.2.3", scorecard: NewScorecard(), mail: ms, alerts: store}
	count := func() int {
		var n int
		if err := c.pool.QueryRow(context.Background(), `SELECT count(*) FROM deskdb.jobs WHERE kind = $1`, mail.KindSend).Scan(&n); err != nil {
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
	ops.scorecard = &Scorecard{}
	failing := true
	ops.scorecard.Add(Check{ID: "flaky", Title: "Flaky", Why: "w", Run: func(context.Context, *CheckEnv) (Result, error) {
		if failing {
			return Result{Status: StatusFailing, Code: "bad", Detail: "it is bad"}, nil
		}
		return Result{Status: StatusPass, Code: "ok", Detail: "fine"}, nil
	}})
	ops.scorecard.Add(Check{ID: "warn", Title: "Warn", Why: "w", Run: func(context.Context, *CheckEnv) (Result, error) {
		return Result{Status: StatusWarning, Code: "w", Detail: "meh"}, nil
	}})
	c.addAdmin("a@example.org")
	c.addAdmin("b@example.org")
	start := *clock
	tick := func(after time.Duration) {
		t.Helper()
		*clock = start.Add(after)
		if err := ops.alertFailing(ctx, ops.scorecard.Evaluate(ctx, c.env)); err != nil {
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

func TestBackupEncryptionAndLocationChecks(t *testing.T) {
	c := newCard(t)
	c.want("backup_encryption", StatusPass, "recovery_key") // the default
	c.set(destinations.KeyEncryption, crypt.EncryptionPassphrase)
	c.want("backup_encryption", StatusPass, "passphrase")
	c.set(destinations.KeyEncryption, crypt.EncryptionInstanceKey)
	c.want("backup_encryption", StatusPass, "instance_key")
	c.set(destinations.KeyEncryption, crypt.EncryptionNone)
	c.want("backup_encryption", StatusFailing, "none")

	// The default backup directory is inside the data directory: same disk.
	if _, known := fsinfo.SameDevice(c.cfg.DataDir, c.cfg.DataDir); known {
		c.want("backup_location", StatusWarning, "same_disk")
	}
	c.set(destinations.KeyTarget, "s3")
	c.want("backup_location", StatusPass, "remote")
}

// An acknowledgement covers what the admin saw: a higher severity, or a new
// member of the alert, brings it back to the banner and tells the channels.
func TestAcknowledgedAlertComesBackWhenItGetsWorse(t *testing.T) {
	c := newCard(t)
	ctx := context.Background()
	ops, sent, clock := alertOps(t, c)
	admin := c.addAdmin("a@example.org")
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
