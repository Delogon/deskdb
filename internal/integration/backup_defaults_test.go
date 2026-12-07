package integration

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/app"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/backupops"
	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/fsinfo"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/secrets/secretstest"
	"github.com/Delogon/deskdb/internal/testutil"
	"github.com/Delogon/deskdb/internal/upgrade"
)

// M5-S04: backups are on and encrypted by default.

var dailyCron = regexp.MustCompile(`^([0-5]?\d) ([01]?\d|2[0-3]) \* \* \*$`)

func TestAFreshInstanceBacksUpDailyWithTheRecoveryKey(t *testing.T) {
	s := startConfigured(t, withDataDir(t))
	ada, _ := s.admin()
	o := getBackups(ada)
	st := o.Settings
	if !dailyCron.MatchString(st.Schedule) || st.Target != "local" || st.KeepLast != 7 || st.KeepDaily != 7 || st.KeepWeekly != 4 ||
		st.Encryption != "recovery_key" {
		t.Fatalf("defaults: %+v", st)
	}
	if o.DefaultSchedule == nil || o.DefaultSchedule.Upgraded || o.DefaultSchedule.Schedule != st.Schedule || o.DefaultSchedule.LocalTime == "" {
		t.Fatalf("default schedule: %+v", o.DefaultSchedule)
	}
	if o.NextRunAt == nil || o.NextRunAt.Before(time.Now()) || o.NextRunAt.After(time.Now().Add(25*time.Hour)) {
		t.Fatalf("next run %v", o.NextRunAt)
	}
	// The default is not stored: it is what an unset schedule means.
	if n := s.count(`SELECT count(*) FROM deskdb.instance_settings WHERE key = 'backup.schedule'`); n != 0 {
		t.Fatalf("the default was stored (%d rows)", n)
	}

	// The scheduler really starts it when due.
	if err := s.app.Backups.Tick(context.Background()); err != nil { // makes sure the schedule has a position
		t.Fatal(err)
	}
	s.exec(`UPDATE deskdb.backup_state SET scheduled_from = now() - interval '2 days'`)
	if err := s.app.Backups.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.backup_runs WHERE trigger = 'scheduled'`); n != 1 {
		t.Fatalf("%d scheduled runs, want 1", n)
	}
	if sched := waitBackup(t, s, ada, getBackups(ada).Runs[0].ID); sched.Status != backupops.StatusSucceeded || sched.Encryption != "recovery_key" {
		t.Fatalf("the scheduled run: %+v", sched)
	}

	run := backupAndWait(t, s, ada)
	rk, err := recovery.Current(context.Background(), s.pool, secretstest.Keyring(t, 7))
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != backupops.StatusSucceeded || run.Encryption != "recovery_key" || run.RecoveryKeyID != rk.ID() || !strings.HasSuffix(run.Name, ".tar.gz.enc") {
		t.Fatalf("run: %+v", run)
	}
	data, err := os.ReadFile(run.Location)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte("DESKDBENC\x02")) {
		t.Fatalf("the archive starts with %q", data[:10])
	}
	h, ok, err := crypt.IsEncrypted(bytes.NewReader(data))
	if err != nil || !ok || h.Mode != crypt.EncryptionRecoveryKey || h.RecoveryKeyID != rk.ID() {
		t.Fatalf("header %+v %v %v", h, ok, err)
	}
	var cmd struct{ Command, Encryption string }
	ada.ok(http.MethodGet, adminURL("backups", "runs", run.ID.String(), "restore-command"), nil, &cmd)
	if cmd.Encryption != "recovery_key" || !strings.Contains(cmd.Command, "--kit ") {
		t.Fatalf("command %+v", cmd)
	}
}

// TestRestoreDrillNeedsOnlyTheArchiveAndTheKit restores into an empty
// database with nothing but the archive and the text of the recovery kit: no
// secret key, no keyring, no running instance.
func TestRestoreDrillNeedsOnlyTheArchiveAndTheKit(t *testing.T) {
	s := startConfigured(t, withDataDir(t))
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Drill")
	table := createTable(ada, base.ID, "Tasks")
	addRecords(ada, table, "One", "Two")
	run := backupAndWait(t, s, ada)
	if run.Status != backupops.StatusSucceeded || run.Encryption != "recovery_key" {
		t.Fatalf("run: %+v", run)
	}

	// What an admin keeps offline.
	ctx := context.Background()
	kit, err := recovery.Build(ctx, s.pool, secretstest.Keyring(t, 7), "drill")
	if err != nil {
		t.Fatal(err)
	}
	kitFile := filepath.Join(t.TempDir(), "kit.txt")
	if err := os.WriteFile(kitFile, []byte(kit.Text()), 0o600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), run.Name)
	data, err := os.ReadFile(run.Location)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, data, 0o600); err != nil {
		t.Fatal(err)
	}
	s.app.Close() // the old server is gone

	// The new machine: read the kit, decrypt, restore into an empty database.
	f, err := os.Open(kitFile)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := recovery.ParseKit(f)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	plain := filepath.Join(t.TempDir(), "plain.tar.gz")
	out, err := os.Create(plain)
	if err != nil {
		t.Fatal(err)
	}
	if err := crypt.DecryptTo(out, src, crypt.KeySource{RecoveryKeys: []*recovery.Key{parsed.RecoveryKey}}); err != nil {
		t.Fatalf("decrypt with the kit alone: %v", err)
	}
	_ = out.Close()

	target := restoreTarget(t, "s04drill")
	eng := &backup.Engine{Pool: target, Tools: toolsFor(target), DataDir: t.TempDir()}
	plan, err := eng.Preflight(ctx, openArchive(t, plain), backup.RestoreOptions{})
	if err != nil {
		t.Fatalf("preflight: %v", err)
	}
	if _, err := eng.Restore(ctx, openArchive(t, plain), backup.RestoreOptions{Plan: plan}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	var email string
	if err := target.QueryRow(ctx, `SELECT email FROM deskdb.users`).Scan(&email); err != nil || email != adminEmail {
		t.Fatalf("restored user %q, %v", email, err)
	}
	var names int
	if err := target.QueryRow(ctx, `SELECT count(*) FROM deskdb.bases WHERE name = 'Drill'`).Scan(&names); err != nil || names != 1 {
		t.Fatalf("restored bases %d, %v", names, err)
	}
	// The restored instance still has the recovery key (restore brings the
	// sealed key table), so it can open its own archives with its secret key.
	if all, err := recovery.All(ctx, target, secretstest.Keyring(t, 7)); err != nil || len(all) == 0 || all[0].ID() != parsed.RecoveryKey.ID() {
		t.Fatalf("the restored instance's recovery keys: %v %v", all, err)
	}
	// Another instance's kit does not open it, and the error names the key.
	other, _ := recovery.GenerateKey()
	err = crypt.DecryptTo(&bytes.Buffer{}, bytes.NewReader(data), crypt.KeySource{RecoveryKeys: []*recovery.Key{other}})
	if err == nil || !strings.Contains(err.Error(), parsed.RecoveryKey.ID()) {
		t.Fatalf("a foreign key: %v", err)
	}
}

func TestSwitchingBackupsOffOrEncryptionOffIsRespectedAndFailsTheScorecard(t *testing.T) {
	s := startConfigured(t, withDataDir(t))
	ada, _ := s.admin()
	saveBackupSettings(ada, map[string]any{"schedule": "", "encryption": "none"}).wantStatus(http.StatusOK)
	o := getBackups(ada)
	if o.Settings.Schedule != "" || o.DefaultSchedule != nil || o.NextRunAt != nil {
		t.Fatalf("off was not respected: %+v", o)
	}
	var r admin.ScorecardReport
	ada.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
	if got := scorecardRow(r, "backups"); got.Status != scorecard.StatusFailing || got.Code != "none" {
		t.Errorf("backups: %+v", got)
	}
	if got := scorecardRow(r, "backup_encryption"); got.Status != scorecard.StatusFailing || got.Code != "none" {
		t.Errorf("backup_encryption: %+v", got)
	}
	s.exec(`UPDATE deskdb.backup_state SET scheduled_from = now() - interval '3 days'`)
	_ = s.app.Backups.Tick(context.Background())
	if n := s.count(`SELECT count(*) FROM deskdb.backup_runs`); n != 0 {
		t.Fatalf("%d runs while switched off", n)
	}
}

func TestTheEnvironmentOverridesTheDefaultScheduleAndEncryption(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.DataDir = t.TempDir()
		cfg.Backup = map[string]string{"DESKDB_BACKUP_SCHEDULE": "off", "DESKDB_BACKUP_ENCRYPTION": "instance_key"}
	})
	ada, _ := s.admin()
	o := getBackups(ada)
	// "off" in the environment switches scheduled backups off.
	if o.Settings.Schedule != "" || o.DefaultSchedule != nil || o.Locked["schedule"] != "DESKDB_BACKUP_SCHEDULE" || o.Settings.Encryption != "instance_key" {
		t.Fatalf("overview: %+v", o)
	}
}

func TestBackupsOnTheSameDiskAsTheDataWarn(t *testing.T) {
	data := t.TempDir()
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.DataDir = data })
	ada, _ := s.admin()
	var r admin.ScorecardReport
	ada.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
	same, known := fsinfo.SameDevice(filepath.Join(data, "backups"), data)
	if !known {
		t.Skip("device ids are not readable here")
	}
	got := scorecardRow(r, "backup_location")
	if !same || got.Status != scorecard.StatusWarning || got.Code != "same_disk" {
		t.Fatalf("same device %v: %+v", same, got)
	}
	// A directory on another device clears it; /dev/shm usually is one.
	if st, err := os.Stat("/dev/shm"); err == nil && st.IsDir() {
		if other, _ := fsinfo.SameDevice("/dev/shm", data); !other {
			dir, err := os.MkdirTemp("/dev/shm", "deskdb-s04-")
			if err != nil {
				t.Skip(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			saveBackupSettings(ada, map[string]any{"schedule": "@daily", "localDir": dir, "encryption": "recovery_key"}).wantStatus(http.StatusOK)
			ada.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
			if got := scorecardRow(r, "backup_location"); got.Status != scorecard.StatusPass {
				t.Fatalf("another disk: %+v", got)
			}
		}
	}
	saveBackupSettings(ada, map[string]any{"target": "s3", "s3Bucket": "bucket-s04", "schedule": "@daily"}).wantStatus(http.StatusOK)
	ada.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
	if got := scorecardRow(r, "backup_location"); got.Status != scorecard.StatusPass || got.Code != "remote" {
		t.Fatalf("s3: %+v", got)
	}
}

// m4Fixture is the database of the last M4 release (migration 40, the layout
// before M5), with an account and optionally a stored backup schedule.
func m4Fixture(t *testing.T, suffix, schedule string) (p *pgxpool.Pool, dir string, run func() (*upgrade.Result, error)) {
	t.Helper()
	p = restoreTarget(t, suffix)
	ctx := context.Background()
	all, err := db.LoadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := all.UpTo(40).Apply(ctx, p); err != nil {
		t.Fatal(err)
	}
	user := uuid.New()
	if _, err := p.Exec(ctx, `INSERT INTO deskdb.users (id, email, name, password_hash, is_admin) VALUES ($1, 'old@example.org', 'Old', '', true)`, user); err != nil {
		t.Fatal(err)
	}
	if schedule != "-" {
		if _, err := p.Exec(ctx, `INSERT INTO deskdb.instance_settings (key, value) VALUES ('backup.schedule', to_jsonb($1::text))`, schedule); err != nil {
			t.Fatal(err)
		}
	}
	dir = t.TempDir()
	return p, dir, func() (*upgrade.Result, error) {
		var out bytes.Buffer
		o := upgradeOptions(p, dir, &out)
		o.KeySource = func(context.Context) (crypt.KeySource, string, error) {
			return crypt.KeySource{Keyring: secretstest.Keyring(t, 7)}, "encrypted with the instance's secret key", nil
		}
		return upgrade.Run(ctx, o)
	}
}

func TestUpgradedM4InstancesGetTheDefaultScheduleUnlessTheyChoseOne(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name, suffix, stored string
		wantSchedule         string // "" means the default
		defaultInForce       bool
		scorecard            scorecard.Status
		scorecardCode        string
	}{
		{"never configured", "s04m4a", "-", "", true, scorecard.StatusWarning, "none_yet"},
		{"own schedule", "s04m4b", "0 4 * * *", "0 4 * * *", false, scorecard.StatusWarning, "none_yet"},
		{"explicitly off", "s04m4c", "", "", false, scorecard.StatusFailing, "none"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, dir, upgradeNow := m4Fixture(t, c.suffix, c.stored)
			res, err := upgradeNow()
			if err != nil {
				t.Fatalf("upgrade: %v", err)
			}
			// The pre-upgrade backup is encrypted: the recovery key does not
			// exist before this upgrade, so the instance's secret key is used.
			if !strings.HasSuffix(res.BackupPath, ".tar.gz.enc") || !strings.HasPrefix(res.BackupPath, filepath.Join(dir, "backups")) {
				t.Fatalf("backup path %q", res.BackupPath)
			}
			raw, err := os.ReadFile(res.BackupPath)
			if err != nil {
				t.Fatal(err)
			}
			if h, ok, err := crypt.IsEncrypted(bytes.NewReader(raw)); err != nil || !ok || h.Mode != crypt.EncryptionInstanceKey {
				t.Fatalf("pre-upgrade archive header %+v %v %v", h, ok, err)
			}
			if bytes.Contains(raw, []byte("manifest.json")) {
				t.Fatal("the pre-upgrade archive is readable")
			}

			s := startOn(t, p, dir)
			o, err := s.app.Backups.Overview(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if c.defaultInForce {
				if o.DefaultSchedule == nil || !o.DefaultSchedule.Upgraded || !dailyCron.MatchString(o.Settings.Schedule) {
					t.Fatalf("an instance without a schedule: %+v / %+v", o.Settings, o.DefaultSchedule)
				}
			} else if o.DefaultSchedule != nil || o.Settings.Schedule != c.wantSchedule {
				t.Fatalf("a chosen schedule changed: %+v / %+v", o.Settings, o.DefaultSchedule)
			}
			if o.Settings.Encryption != "recovery_key" || o.Settings.KeepDaily != 7 {
				t.Fatalf("settings: %+v", o.Settings)
			}
			var r admin.ScorecardReport
			cfg := testutil.Config(t, p)
			rows := app.NewScorecard().Evaluate(ctx, &scorecard.CheckEnv{Pool: p, Cfg: cfg, Settings: s.app.Settings, Version: "test"})
			r.Checks = append(r.Checks, rows...)
			if got := scorecardRow(r, "backups"); got.Status != c.scorecard || got.Code != c.scorecardCode {
				t.Fatalf("backups row: %+v", got)
			}
		})
	}
}
