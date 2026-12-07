package integration

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/backupops"
	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/targets/s3test"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Scheduled backups (#83, docs/BACKUP.md): the admin panel's Backups
// section, the job that performs a run, retention, alerts and encrypted
// archives, against a local directory and an in-process S3 server.

func backupForm(over map[string]any) map[string]any {
	form := map[string]any{
		"schedule": "", "target": "local", "localDir": "", "s3Bucket": "", "s3Endpoint": "", "s3Region": "", "s3Prefix": "",
		"keepLast": 7, "keepDaily": 0, "keepWeekly": 0, "keepMonthly": 0, "encryption": "none",
	}
	for k, v := range over {
		form[k] = v
	}
	return form
}

func getBackups(c *client) backupops.BackupOverview {
	c.t.Helper()
	var o backupops.BackupOverview
	c.ok(http.MethodGet, adminURL("backups"), nil, &o)
	return o
}

func saveBackupSettings(c *client, over map[string]any) response {
	c.t.Helper()
	return c.send(http.MethodPut, adminURL("backups", "settings"), backupForm(over))
}

func backupNow(c *client) backupops.BackupRun {
	c.t.Helper()
	var run backupops.BackupRun
	c.ok(http.MethodPost, adminURL("backups", "runs"), nil, &run)
	return run
}

// waitBackup waits until the run has ended. Retries wait minutes in
// production; the test makes them due at once.
func waitBackup(t *testing.T, s *server, c *client, id uuid.UUID) backupops.BackupRun {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		for _, r := range getBackups(c).Runs {
			if r.ID == id && (r.Status == backupops.StatusSucceeded || r.Status == backupops.StatusFailed) {
				return r
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the backup %s did not finish: %+v", id, getBackups(c).Runs)
		}
		_, _ = s.pool.Exec(context.Background(), `UPDATE deskdb.jobs SET run_at = now() WHERE kind = 'backups.run' AND state = 'failed'`)
		time.Sleep(100 * time.Millisecond)
	}
}

func backupAndWait(t *testing.T, s *server, c *client) backupops.BackupRun {
	t.Helper()
	return waitBackup(t, s, c, backupNow(c).ID)
}

// manifestOf reads the manifest of a plain archive.
func manifestOf(t *testing.T, archive []byte) backup.Manifest {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatalf("the archive is not gzip: %v", err)
	}
	tr := tar.NewReader(zr)
	hdr, err := tr.Next()
	if err != nil || hdr.Name != "manifest.json" {
		t.Fatalf("first entry %v, %v", hdr, err)
	}
	var m backup.Manifest
	if err := json.NewDecoder(tr).Decode(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

// exec runs a statement on the test database.
func (s *server) exec(sql string, args ...any) {
	s.t.Helper()
	if _, err := s.pool.Exec(context.Background(), sql, args...); err != nil {
		s.t.Fatalf("exec: %v", err)
	}
}

// rows returns the first column of every row as text.
func (s *server) rows(sql string, args ...any) []string {
	s.t.Helper()
	rows, err := s.pool.Query(context.Background(), sql, args...)
	if err != nil {
		s.t.Fatalf("query: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v *string
		if err := rows.Scan(&v); err != nil {
			s.t.Fatal(err)
		}
		if v != nil {
			out = append(out, *v)
		}
	}
	return out
}

func withDataDir(t *testing.T) func(*kernel.Config) {
	dir := t.TempDir()
	return func(cfg *kernel.Config) { cfg.DataDir = dir }
}

func TestBackUpNowWritesAVerifiedArchiveToTheDefaultDirectory(t *testing.T) {
	var dataDir string
	s := startConfigured(t, func(cfg *kernel.Config) { dataDir = t.TempDir(); cfg.DataDir = dataDir })
	ada, _ := s.admin()

	o := getBackups(ada)
	// M5-S04: backups are on and encrypted by default (backup_defaults_test.go).
	if o.DefaultDir != filepath.Join(dataDir, "backups") || o.Settings.Target != "local" || o.Settings.KeepLast != 7 ||
		o.NextRunAt == nil || o.Settings.Encryption != "recovery_key" || len(o.Runs) != 0 || !o.CanStoreSecrets {
		t.Fatalf("defaults: %+v", o)
	}
	// This test reads the plain archive: switch encryption (and the schedule) off.
	saveBackupSettings(ada, nil).wantStatus(http.StatusOK)
	run := backupAndWait(t, s, ada)
	if run.Status != backupops.StatusSucceeded || run.Trigger != "manual" || run.Target != "local" || run.Attempts != 1 ||
		run.SizeBytes == nil || *run.SizeBytes <= 0 || len(run.SHA256) != 64 || run.Encryption != "none" ||
		run.StartedAt == nil || run.FinishedAt == nil || run.Error != "" || !run.Downloadable {
		t.Fatalf("run: %+v", run)
	}
	file := filepath.Join(dataDir, "backups", run.Name)
	if run.Location != file {
		t.Fatalf("location %q, want %q", run.Location, file)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(data)) != *run.SizeBytes {
		t.Fatalf("the file has %d bytes, the run says %d", len(data), *run.SizeBytes)
	}
	if m := manifestOf(t, data); m.Kind != backup.Kind || m.Scope.Kind != "instance" {
		t.Fatalf("manifest %+v", m)
	}
	if st, _ := os.Stat(file); st.Mode().Perm() != 0o600 {
		t.Fatalf("archive mode %v", st.Mode().Perm())
	}
	if n := auditCount(s, audit.AdminBackupRun); n != 1 {
		t.Fatalf("%d backup_run events", n)
	}
	// The metrics of #86 hear about it.
	if body := string(ada.send(http.MethodGet, "/metrics", nil).body); !strings.Contains(body, "deskdb_backup_last_success_timestamp_seconds 1") {
		t.Errorf("/metrics does not show the backup:\n%s", grepLines(body, "deskdb_backup"))
	}
	// One at a time.
	s.exec(`INSERT INTO deskdb.backup_runs (trigger, status) VALUES ('manual', 'running')`)
	ada.send(http.MethodPost, adminURL("backups", "runs"), nil).refused(http.StatusConflict, "already running")
}

func TestRetentionKeepsTheNewestAndPrunesTheRest(t *testing.T) {
	var dataDir string
	s := startConfigured(t, func(cfg *kernel.Config) { dataDir = t.TempDir(); cfg.DataDir = dataDir })
	ada, _ := s.admin()
	saveBackupSettings(ada, map[string]any{"keepLast": 2}).wantStatus(http.StatusOK)

	var runs []backupops.BackupRun
	for i := 0; i < 4; i++ {
		run := backupAndWait(t, s, ada)
		if run.Status != backupops.StatusSucceeded {
			t.Fatalf("run %d: %+v", i, run)
		}
		runs = append(runs, run)
		time.Sleep(1100 * time.Millisecond) // archive names carry the second
	}
	entries, _ := os.ReadDir(filepath.Join(dataDir, "backups"))
	if len(entries) != 2 {
		t.Fatalf("%d archives remain, want 2", len(entries))
	}
	byID := map[uuid.UUID]backupops.BackupRun{}
	for _, r := range getBackups(ada).Runs {
		byID[r.ID] = r
	}
	for i, r := range runs {
		got := byID[r.ID]
		pruned := got.PrunedAt != nil
		if pruned != (i < 2) || got.Downloadable == pruned {
			t.Errorf("run %d: pruned %v, downloadable %v", i, pruned, got.Downloadable)
		}
		_, err := os.Stat(r.Location)
		if (err == nil) == pruned {
			t.Errorf("run %d: file present %v, pruned %v", i, err == nil, pruned)
		}
	}

	// An archive that vanished is noticed and does not count as a kept backup.
	if err := os.Remove(runs[3].Location); err != nil {
		t.Fatal(err)
	}
	last := backupAndWait(t, s, ada)
	byID = map[uuid.UUID]backupops.BackupRun{}
	for _, r := range getBackups(ada).Runs {
		byID[r.ID] = r
	}
	if byID[runs[3].ID].MissingAt == nil || byID[last.ID].Status != backupops.StatusSucceeded {
		t.Fatalf("missing archive not noticed: %+v", byID[runs[3].ID])
	}
	if _, err := os.Stat(runs[2].Location); err != nil {
		t.Fatalf("the second newest archive went: %v", err)
	}
}

func TestEncryptedArchivesToAnS3TargetRestoreWithThePassphrase(t *testing.T) {
	fake := s3test.New("backups")
	defer fake.Close()
	s := startConfigured(t, withDataDir(t))
	s.app.Destinations.SetPartSize(2_000)
	ada, _ := s.admin()

	// Settings that cannot work are refused with a reason.
	saveBackupSettings(ada, map[string]any{"target": "s3"}).refused(http.StatusUnprocessableEntity, "bucket")
	saveBackupSettings(ada, map[string]any{"encryption": "passphrase"}).refused(http.StatusUnprocessableEntity, "passphrase")
	saveBackupSettings(ada, map[string]any{"schedule": "every day"}).refused(http.StatusUnprocessableEntity, "cron")
	saveBackupSettings(ada, map[string]any{"target": "s3", "s3Bucket": "backups", "s3AccessKeyId": "AKIATEST"}).refused(http.StatusUnprocessableEntity, "together")

	const passphrase = "correct horse battery staple, again"
	const secret = "s3-secret-value-123"
	var o backupops.BackupOverview
	saveBackupSettings(ada, map[string]any{
		"target": "s3", "s3Bucket": "backups", "s3Endpoint": fake.URL, "s3Region": "eu-test", "s3Prefix": "/nightly/",
		"s3AccessKeyId": "AKIATEST", "s3SecretAccessKey": secret, "encryption": "passphrase", "passphrase": passphrase,
	}).wantStatus(http.StatusOK)
	r := ada.send(http.MethodGet, adminURL("backups"), nil)
	r.into(&o)
	for _, leak := range []string{secret, passphrase, "AKIATEST"} {
		if strings.Contains(string(r.body), leak) {
			t.Fatalf("the settings API shows %q", leak)
		}
	}
	if !o.Settings.S3AccessKeyIDSet || !o.Settings.S3SecretAccessKeySet || !o.Settings.PassphraseSet || o.Settings.S3Prefix != "nightly" {
		t.Fatalf("settings: %+v", o.Settings)
	}
	// Sealed at rest.
	var sealed []byte
	if err := s.pool.QueryRow(context.Background(), `SELECT value FROM deskdb.backup_secrets WHERE name = 's3_secret_access_key'`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte(secret)) || len(sealed) == 0 {
		t.Fatal("the secret is not sealed")
	}
	if n := auditCount(s, audit.AdminBackupSecretUpdate); n != 3 {
		t.Fatalf("%d secret events, want 3", n)
	}
	for _, e := range s.rows(`SELECT details::text FROM deskdb.audit_events`) {
		if strings.Contains(e, secret) || strings.Contains(e, passphrase) {
			t.Fatalf("an audit event holds a secret: %s", e)
		}
	}

	run := backupAndWait(t, s, ada)
	if run.Status != backupops.StatusSucceeded || run.Target != "s3" || run.Encryption != "passphrase" || !strings.HasSuffix(run.Name, ".tar.gz.enc") ||
		run.Downloadable || !strings.HasPrefix(run.Location, "s3://backups/nightly/deskdb-backup-") {
		t.Fatalf("run: %+v", run)
	}
	stored, ok := fake.Object("nightly/" + run.Name)
	if !ok || int64(len(stored)) != *run.SizeBytes {
		t.Fatalf("stored %d bytes (found %v), run says %d", len(stored), ok, *run.SizeBytes)
	}
	if fake.Parts() < 2 {
		t.Fatalf("the upload was not multipart: %d parts", fake.Parts())
	}
	if fake.AccessKeys()["AKIATEST"] == 0 || fake.OpenUploads() != 0 {
		t.Fatalf("credentials %v, open uploads %d", fake.AccessKeys(), fake.OpenUploads())
	}
	if bytes.Contains(stored, []byte("manifest.json")) || bytes.Contains(stored, []byte("deskdb")) {
		t.Fatal("the stored archive is readable")
	}

	// It decrypts with the passphrase only, and restores.
	var plain bytes.Buffer
	if err := crypt.DecryptTo(&plain, bytes.NewReader(stored), crypt.KeySource{Passphrase: "wrong"}); err == nil {
		t.Fatal("a wrong passphrase decrypted the archive")
	}
	plain.Reset()
	if err := crypt.DecryptTo(&plain, bytes.NewReader(stored), crypt.KeySource{Passphrase: passphrase}); err != nil {
		t.Fatal(err)
	}
	if m := manifestOf(t, plain.Bytes()); m.Scope.Kind != "instance" {
		t.Fatalf("manifest %+v", m)
	}
	file := filepath.Join(t.TempDir(), "restored.tar.gz")
	if err := os.WriteFile(file, plain.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	target := restoreTarget(t, "r83")
	eng := &backup.Engine{Pool: target, Tools: toolsFor(target), DataDir: t.TempDir()}
	plan, err := eng.Preflight(context.Background(), openArchive(t, file), backup.RestoreOptions{})
	if err != nil {
		t.Fatalf("preflight: %v", err)
	}
	if _, err := eng.Restore(context.Background(), openArchive(t, file), backup.RestoreOptions{Plan: plan}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	var email string
	if err := target.QueryRow(context.Background(), `SELECT email FROM deskdb.users`).Scan(&email); err != nil || email != adminEmail {
		t.Fatalf("restored user %q, %v", email, err)
	}

	// The restore command names the passphrase file and the download of an S3 archive.
	var cmd struct{ Command, Encryption string }
	ada.ok(http.MethodGet, adminURL("backups", "runs", run.ID.String(), "restore-command"), nil, &cmd)
	if cmd.Encryption != "passphrase" || !strings.Contains(cmd.Command, "aws s3 cp --endpoint-url "+fake.URL+" s3://backups/nightly/"+run.Name) ||
		!strings.Contains(cmd.Command, "deskdb restore --passphrase-file /path/to/passphrase.txt ./"+run.Name) {
		t.Fatalf("command:\n%s", cmd.Command)
	}
	// Only local archives can be downloaded.
	ada.send(http.MethodPost, adminURL("backups", "runs", run.ID.String(), "download-link"), nil).refused(http.StatusConflict, "backup directory")
}

func TestEncryptingWithTheInstanceKey(t *testing.T) {
	s := startConfigured(t, withDataDir(t))
	ada, _ := s.admin()
	saveBackupSettings(ada, map[string]any{"encryption": "instance_key"}).wantStatus(http.StatusOK)
	run := backupAndWait(t, s, ada)
	if run.Status != backupops.StatusSucceeded || run.Encryption != "instance_key" {
		t.Fatalf("run: %+v", run)
	}
	data, err := os.ReadFile(run.Location)
	if err != nil {
		t.Fatal(err)
	}
	header, ok, err := crypt.IsEncrypted(bytes.NewReader(data))
	if err != nil || !ok || header.Mode != crypt.EncryptionInstanceKey {
		t.Fatalf("header %+v %v %v", header, ok, err)
	}
	var plain bytes.Buffer
	if err := crypt.DecryptTo(&plain, bytes.NewReader(data), crypt.KeySource{Keyring: testKeyring(t)}); err != nil {
		t.Fatal(err)
	}
	manifestOf(t, plain.Bytes())
	if err := crypt.DecryptTo(io.Discard, bytes.NewReader(data), crypt.KeySource{}); err == nil {
		t.Fatal("decrypted without the instance key")
	}
	var cmd struct{ Command string }
	ada.ok(http.MethodGet, adminURL("backups", "runs", run.ID.String(), "restore-command"), nil, &cmd)
	if cmd.Command != "deskdb restore "+run.Location {
		t.Fatalf("command %q", cmd.Command)
	}
}

func TestAFailingTargetRetriesThenAlertsTheAdmins(t *testing.T) {
	fake := s3test.New("backups")
	defer fake.Close()
	s := startConfigured(t, withDataDir(t))
	ada, _ := s.admin()
	s.addAccount("second@example.org", "Grace")
	s.exec(`UPDATE deskdb.users SET is_admin = true WHERE email = 'second@example.org'`)
	s.addAccount("plain@example.org", "Plain")
	saveBackupSettings(ada, map[string]any{
		"target": "s3", "s3Bucket": "backups", "s3Endpoint": fake.URL, "s3AccessKeyId": "AKIATEST", "s3SecretAccessKey": "x",
	}).wantStatus(http.StatusOK)

	fake.FailCreates = 100
	run := backupAndWait(t, s, ada)
	if run.Status != backupops.StatusFailed || run.Attempts != backupops.MaxAttempts || run.Error == "" || run.FinishedAt == nil {
		t.Fatalf("run: %+v", run)
	}
	if len(fake.Keys()) != 0 || fake.OpenUploads() != 0 {
		t.Fatal("a failed run left something in the bucket")
	}
	// Both admins, not the plain user, are told by e-mail.
	waitMail := func() []string {
		deadline := time.Now().Add(10 * time.Second)
		for {
			got := s.rows(`SELECT payload->>'to' FROM deskdb.jobs WHERE kind = 'mail.send' AND payload->>'template' = 'instance_alert' ORDER BY 1`)
			if len(got) >= 2 || time.Now().After(deadline) {
				return got
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	got := waitMail()
	if len(got) != 2 || !strings.Contains(got[0]+got[1], adminEmail) || !strings.Contains(got[0]+got[1], "second@example.org") {
		t.Fatalf("alerts went to %v", got)
	}
	if body := string(ada.send(http.MethodGet, "/metrics", nil).body); !strings.Contains(body, "deskdb_backup_failures_total 1") {
		t.Errorf("/metrics: %s", grepLines(body, "deskdb_backup"))
	}

	// A failing part is retried and the second attempt succeeds, without an alert.
	fake.FailCreates = 0
	fake.FailParts = 3 // the SDK tries each request three times
	s.app.Destinations.SetPartSize(2_000)
	run = backupAndWait(t, s, ada)
	if run.Status != backupops.StatusSucceeded || run.Attempts != 2 {
		t.Fatalf("a retried run: %+v", run)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind = 'mail.send' AND payload->>'template' = 'instance_alert'`); n != 2 {
		t.Fatalf("%d alerts after a recovered run, want 2", n)
	}
	if fake.OpenUploads() != 0 || len(fake.Keys()) != 1 {
		t.Fatalf("bucket: %v, open uploads %d", fake.Keys(), fake.OpenUploads())
	}

	// A bucket that returns damaged objects fails verification and is not kept.
	fake.Corrupt = true
	for _, k := range fake.Keys() {
		fake.Put(k+".keep", nil) // keep the first archive out of the way
	}
	bad := backupAndWait(t, s, ada)
	if bad.Status != backupops.StatusFailed || !strings.Contains(bad.Error, "verify") {
		t.Fatalf("a damaged upload: %+v", bad)
	}
}

func TestTheScheduleStartsRunsWhenDue(t *testing.T) {
	s := startConfigured(t, withDataDir(t))
	ada, _ := s.admin()
	ctx := context.Background()
	tick := func() { s.t.Helper(); _ = s.app.Backups.Tick(ctx) }
	runs := func() int { return s.count(`SELECT count(*) FROM deskdb.backup_runs`) }

	// Scheduled backups switched off on purpose: nothing runs, however long
	// it has been. (A schedule that was never set is the default, daily.)
	saveBackupSettings(ada, map[string]any{"schedule": ""}).wantStatus(http.StatusOK)
	tick()
	s.exec(`UPDATE deskdb.backup_state SET scheduled_from = now() - interval '3 days'`)
	tick()
	if runs() != 0 {
		t.Fatal("a run started without a schedule")
	}

	saveBackupSettings(ada, map[string]any{"schedule": "@hourly"}).wantStatus(http.StatusOK)
	o := getBackups(ada)
	if o.NextRunAt == nil || !o.NextRunAt.After(time.Now()) || o.NextRunAt.After(time.Now().Add(time.Hour+time.Minute)) {
		t.Fatalf("next run %v", o.NextRunAt)
	}
	// Setting a schedule does not make up for the past.
	tick()
	if runs() != 0 {
		t.Fatal("changing the schedule ran a backup at once")
	}
	s.exec(`UPDATE deskdb.backup_state SET scheduled_from = now() - interval '2 hours'`)
	tick()
	tick() // the second tick finds nothing due
	if runs() != 1 {
		t.Fatalf("%d runs after a due tick, want 1", runs())
	}
	run := getBackups(ada).Runs[0]
	if run.Trigger != "scheduled" || run.CreatedBy != nil {
		t.Fatalf("run: %+v", run)
	}
	done := waitBackup(t, s, ada, run.ID)
	if done.Status != backupops.StatusSucceeded {
		t.Fatalf("scheduled run: %+v", done)
	}
	// A due slot while the last run is unfinished is skipped, not queued up.
	s.exec(`INSERT INTO deskdb.backup_runs (trigger, status) VALUES ('scheduled', 'running')`)
	s.exec(`UPDATE deskdb.backup_state SET scheduled_from = now() - interval '2 hours'`)
	tick()
	if runs() != 2 {
		t.Fatalf("%d runs; a slot was queued behind a running backup", runs())
	}
	// An unfinished run that is a day old is closed as interrupted.
	s.exec(`UPDATE deskdb.backup_runs SET created_at = now() - interval '2 days' WHERE status = 'running'`)
	tick()
	if n := s.count(`SELECT count(*) FROM deskdb.backup_runs WHERE status = 'failed' AND error LIKE '%interrupted%'`); n != 1 {
		t.Fatalf("%d interrupted runs", n)
	}
	// Turning the schedule off stops runs.
	saveBackupSettings(ada, map[string]any{"schedule": ""}).wantStatus(http.StatusOK)
	s.exec(`UPDATE deskdb.backup_state SET scheduled_from = now() - interval '2 days'`)
	before := runs()
	tick()
	if runs() != before {
		t.Fatal("a run started with the schedule off")
	}
}

func TestLocalArchivesDownloadThroughASignedShortLivedLink(t *testing.T) {
	s := startConfigured(t, withDataDir(t))
	ada, _ := s.admin()
	run := backupAndWait(t, s, ada)
	disk, err := os.ReadFile(run.Location)
	if err != nil {
		t.Fatal(err)
	}

	var link struct {
		URL       string    `json:"url"`
		ExpiresAt time.Time `json:"expiresAt"`
	}
	ada.ok(http.MethodPost, adminURL("backups", "runs", run.ID.String(), "download-link"), nil, &link)
	if !strings.HasPrefix(link.URL, "/api/v1/admin/backups/runs/"+run.ID.String()+"/download?expires=") ||
		time.Until(link.ExpiresAt) > 5*time.Minute || time.Until(link.ExpiresAt) < 30*time.Second {
		t.Fatalf("link %+v", link)
	}
	got := ada.send(http.MethodGet, link.URL, nil)
	got.wantStatus(http.StatusOK)
	if !bytes.Equal(got.body, disk) || !strings.Contains(got.header.Get("Content-Disposition"), run.Name) {
		t.Fatalf("download: %d bytes, %q", len(got.body), got.header.Get("Content-Disposition"))
	}
	if n := auditCount(s, audit.AdminBackupDownload); n != 1 {
		t.Fatalf("%d download events", n)
	}

	// A link is no good once tampered with, expired, or without a session.
	ada.send(http.MethodGet, strings.Replace(link.URL, "&signature=", "&signature=x", 1), nil).refused(http.StatusNotFound, "not found")
	expired := fmt.Sprintf("%s?expires=%d&signature=%s", adminURL("backups", "runs", run.ID.String(), "download"), time.Now().Add(-time.Minute).Unix(), "abc")
	ada.send(http.MethodGet, expired, nil).refused(http.StatusNotFound, "not found")
	s.browser().send(http.MethodGet, link.URL, nil).wantStatus(http.StatusUnauthorized)
	// Another admin cannot use it either: it is bound to who asked.
	s.addAccount("second@example.org", "Grace")
	s.exec(`UPDATE deskdb.users SET is_admin = true WHERE email = 'second@example.org'`)
	grace := s.signIn("second@example.org")
	grace.send(http.MethodGet, link.URL, nil).refused(http.StatusNotFound, "not found")

	// A pruned archive has no link.
	s.exec(`UPDATE deskdb.backup_runs SET pruned_at = now()`)
	ada.send(http.MethodPost, adminURL("backups", "runs", run.ID.String(), "download-link"), nil).refused(http.StatusConflict, "backup directory")
	ada.send(http.MethodGet, adminURL("backups", "runs", uuid.NewString(), "restore-command"), nil).refused(http.StatusNotFound, "not found")
}

func TestRestoreCommandNamesTheLocalArchive(t *testing.T) {
	s := startConfigured(t, withDataDir(t))
	ada, _ := s.admin()
	saveBackupSettings(ada, map[string]any{"encryption": "passphrase", "passphrase": "pw"}).wantStatus(http.StatusOK)
	run := backupAndWait(t, s, ada)
	var cmd struct{ Command, Encryption string }
	ada.ok(http.MethodGet, adminURL("backups", "runs", run.ID.String(), "restore-command"), nil, &cmd)
	if cmd.Command != "deskdb restore --passphrase-file /path/to/passphrase.txt "+run.Location || cmd.Encryption != "passphrase" {
		t.Fatalf("command %+v", cmd)
	}
	// A queued run cannot be restored.
	var queued uuid.UUID
	if err := s.pool.QueryRow(context.Background(), `INSERT INTO deskdb.backup_runs (trigger) VALUES ('manual') RETURNING id`).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	ada.send(http.MethodGet, adminURL("backups", "runs", queued.String(), "restore-command"), nil).refused(http.StatusConflict, "finished")
}

func TestTheEnvironmentWinsOverTheBackupSettings(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.DataDir = t.TempDir()
		cfg.Backup = map[string]string{
			"DESKDB_BACKUP_SCHEDULE": "@daily", "DESKDB_BACKUP_KEEP_LAST": "3", "DESKDB_BACKUP_ENCRYPTION": "passphrase",
			"DESKDB_BACKUP_PASSPHRASE": "env passphrase", "DESKDB_BACKUP_S3_ACCESS_KEY_ID": "AKIAENV",
		}
	})
	ada, _ := s.admin()
	o := getBackups(ada)
	if o.Settings.Schedule != "@daily" || o.Settings.KeepLast != 3 || o.Settings.Encryption != "passphrase" || !o.Settings.PassphraseSet ||
		o.Locked["schedule"] != "DESKDB_BACKUP_SCHEDULE" || o.Locked["keepLast"] != "DESKDB_BACKUP_KEEP_LAST" ||
		o.Locked["passphrase"] != "DESKDB_BACKUP_PASSPHRASE" || o.Locked["s3AccessKeyId"] != "DESKDB_BACKUP_S3_ACCESS_KEY_ID" ||
		o.Locked["target"] != "" {
		t.Fatalf("overview: %+v", o)
	}
	// What is forced can be submitted as it is, but not changed.
	saveBackupSettings(ada, map[string]any{"schedule": "@hourly", "keepLast": 3, "encryption": "passphrase"}).refused(http.StatusConflict, "DESKDB_BACKUP_SCHEDULE")
	saveBackupSettings(ada, map[string]any{"schedule": "@daily", "keepLast": 4, "encryption": "passphrase"}).refused(http.StatusConflict, "DESKDB_BACKUP_KEEP_LAST")
	ada.send(http.MethodPut, adminURL("backups", "settings"), backupForm(map[string]any{
		"schedule": "@daily", "keepLast": 3, "encryption": "passphrase", "passphrase": "new",
	})).refused(http.StatusConflict, "DESKDB_BACKUP_PASSPHRASE")
	saveBackupSettings(ada, map[string]any{"schedule": "@daily", "keepLast": 3, "encryption": "passphrase", "keepDaily": 5}).wantStatus(http.StatusOK)
	if got := getBackups(ada).Settings.KeepDaily; got != 5 {
		t.Fatalf("an unlocked setting did not change: %d", got)
	}
	// The generic settings API does not change backup settings at all.
	updateAdminSettings(ada, map[string]any{"backup.schedule": "@weekly"}).refused(http.StatusUnprocessableEntity, "backups section")

	// The environment's passphrase is the one used.
	run := backupAndWait(t, s, ada)
	data, err := os.ReadFile(run.Location)
	if err != nil || run.Status != backupops.StatusSucceeded {
		t.Fatalf("%v %+v", err, run)
	}
	if err := crypt.DecryptTo(io.Discard, bytes.NewReader(data), crypt.KeySource{Passphrase: "env passphrase"}); err != nil {
		t.Fatalf("the environment's passphrase did not decrypt: %v", err)
	}
}

func TestBackupLocksRejectWhatDoesNotFit(t *testing.T) {
	for env, want := range map[string]string{
		"DESKDB_BACKUP_SCHEDULE":    "DESKDB_BACKUP_SCHEDULE",
		"DESKDB_BACKUP_DIR":         "absolute",
		"DESKDB_BACKUP_S3_PREFIX":   "prefix",
		"DESKDB_BACKUP_S3_ENDPOINT": "HTTP",
	} {
		value := "not valid"
		if env == "DESKDB_BACKUP_S3_PREFIX" {
			value = "a/../b"
		}
		if _, err := destinations.Locks(map[string]string{env: value}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s=%q: %v", env, value, err)
		}
	}
	if locks, err := destinations.Locks(map[string]string{"DESKDB_BACKUP_SCHEDULE": "15 3 * * *", "DESKDB_BACKUP_KEEP_WEEKLY": "4"}); err != nil || len(locks) != 2 {
		t.Fatalf("%v %v", locks, err)
	}
}

func TestWithoutASecretKeyOnlyPlainSettingsCanBeStored(t *testing.T) {
	s := startWithKeys(t, withDataDir(t), nil)
	ada, _ := s.admin()
	if getBackups(ada).CanStoreSecrets {
		t.Fatal("a server without a key says it can store secrets")
	}
	saveBackupSettings(ada, map[string]any{"encryption": "passphrase", "passphrase": "pw"}).refused(http.StatusConflict, "secret key")
	saveBackupSettings(ada, map[string]any{"encryption": "instance_key"}).refused(http.StatusConflict, "secret key")
	saveBackupSettings(ada, map[string]any{"keepLast": 5, "schedule": "@daily"}).wantStatus(http.StatusOK)
	// An unencrypted local backup needs no key.
	run := backupAndWait(t, s, ada)
	if run.Status != backupops.StatusSucceeded {
		t.Fatalf("run: %+v", run)
	}
}
