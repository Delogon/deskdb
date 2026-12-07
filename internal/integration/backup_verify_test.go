package integration

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/backupops"
	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/scrub"
	"github.com/Delogon/deskdb/internal/testutil"
)

// Restore verification and scrubbing (M5-S06, docs/BACKUP.md "Verification").

// scratchTemplate makes the drill work on a server older than 18, where the
// tests keep a stand-in for uuidv7() in template1.
func scratchTemplate(s *server) {
	var num int
	if err := s.pool.QueryRow(context.Background(), `SELECT current_setting('server_version_num')::int`).Scan(&num); err == nil && num < 180000 {
		s.app.Backups.Checker().Template = "template1"
	}
}

func openAlerts(s *server, key string) int {
	return s.count(`SELECT count(*) FROM deskdb.instance_alerts WHERE key = $1 AND cleared_at IS NULL`, key)
}

func TestEveryBackupIsReadBackFromEachTargetAndRecorded(t *testing.T) {
	extra := t.TempDir()
	s := startConfigured(t, withDataDir(t))
	ada, _ := s.admin()
	saveBackupSettings(ada, map[string]any{"encryption": "recovery_key"}).wantStatus(http.StatusOK)
	postTarget(ada, map[string]any{"name": "Second disk", "kind": "local", "enabled": true, "values": map[string]string{"dir": extra}})

	run := backupAndWait(t, s, ada)
	if run.Status != backupops.StatusSucceeded || run.Encryption != "recovery_key" {
		t.Fatalf("run: %+v", run)
	}
	if run.Verify == nil || run.Verify.Status != backupops.VerifyOK || run.Verify.DumpEntries == nil || *run.Verify.DumpEntries < 10 || run.Verify.Error != "" {
		t.Fatalf("the primary copy was not verified: %+v", run.Verify)
	}
	if len(run.Copies) != 1 || run.Copies[0].Verify == nil || run.Copies[0].Verify.Status != backupops.VerifyOK {
		t.Fatalf("the further copy was not verified: %+v", run.Copies)
	}
	if n := openAlerts(s, backupops.KeyVerifyFailed); n != 0 {
		t.Fatalf("%d verification alerts for a sound backup", n)
	}

	// The same checks by hand, on the file, find it sound and name its parts.
	ks := crypt.KeySource{}
	for _, f := range []string{run.Location, filepath.Join(extra, run.Name)} {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if ks.RecoveryKeys == nil {
			keys, err := recovery.All(context.Background(), s.pool, s.app.Secrets)
			if err != nil {
				t.Fatal(err)
			}
			ks.RecoveryKeys = keys
		}
		rep, err := s.app.Backups.Checker().CheckArchive(context.Background(), bytes.NewReader(data), ks)
		if err != nil || !rep.Encrypted {
			t.Fatalf("%s: %v %+v", f, err, rep)
		}
		// A damaged copy is caught.
		bad := bytes.Clone(data)
		bad[len(bad)/2] ^= 1
		if _, err := s.app.Backups.Checker().CheckArchive(context.Background(), bytes.NewReader(bad), ks); err == nil {
			t.Fatalf("a damaged copy in %s passed", f)
		}
	}
}

func TestTheDrillRestoresTheNewestBackupAndTheScorecardAndMetricsSeeIt(t *testing.T) {
	s := startConfigured(t, withDataDir(t))
	ada, _ := s.admin()
	scratchTemplate(s)
	saveBackupSettings(ada, map[string]any{"encryption": "recovery_key"}).wantStatus(http.StatusOK)

	verifiedRow := func() scorecard.ScorecardRow {
		var r admin.ScorecardReport
		ada.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
		return scorecardRow(r, "backup_verified")
	}
	if row := verifiedRow(); row.Status != scorecard.StatusSkipped || row.Code != "no_backup" {
		t.Fatalf("before the first backup: %+v", row)
	}
	// A drill with nothing to restore is skipped, with the reason, and is no alarm.
	d, err := s.app.Backups.RunDrill(context.Background())
	if err != nil || d.Status != backupops.DrillSkipped || !strings.Contains(d.Reason, "No backup") {
		t.Fatalf("no backup: %+v %v", d, err)
	}

	run := backupAndWait(t, s, ada)
	if row := verifiedRow(); row.Status != scorecard.StatusWarning || row.Code != "never_skipped" || !strings.Contains(row.Detail, "No backup") {
		t.Fatalf("a backup, no drill yet: %+v", row)
	}
	d, err = s.app.Backups.RunDrill(context.Background())
	if err != nil || d.Status != backupops.DrillSucceeded || d.Archive != run.Name || d.TablesChecked == nil || *d.TablesChecked < 20 {
		t.Fatalf("drill: %+v %v", d, err)
	}
	if d.AmcheckStatus != backup.AmcheckOK && d.AmcheckStatus != backup.AmcheckSkipped {
		t.Fatalf("amcheck: %+v", d)
	}
	if row := verifiedRow(); row.Status != scorecard.StatusPass || !strings.HasPrefix(row.Code, "ok") {
		t.Fatalf("after a drill: %+v", row)
	}
	body := string(ada.send(http.MethodGet, "/metrics", nil).body)
	if !strings.Contains(body, "deskdb_backup_last_verified_timestamp_seconds 1") || !strings.Contains(body, "deskdb_attachment_scrub_failures_total 0") {
		t.Errorf("/metrics:\n%s", grepLines(body, "verified")+grepLines(body, "scrub"))
	}
	if left := s.rows(`SELECT datname FROM pg_database WHERE starts_with(datname, 'deskdb_verify_' || current_database() || '_')`); len(left) != 0 {
		t.Fatalf("scratch databases left: %v", left)
	}

	// The scorecard row ages: warning after 14 days, failing after 30.
	for _, c := range []struct {
		days   int
		status scorecard.Status
		code   string
	}{{10, scorecard.StatusPass, "ok"}, {15, scorecard.StatusWarning, "old"}, {31, scorecard.StatusFailing, "stale"}} {
		s.exec(`UPDATE deskdb.restore_drills SET finished_at = now() - make_interval(days => $1) WHERE status = 'succeeded'`, c.days)
		if row := verifiedRow(); row.Status != c.status || !strings.HasPrefix(row.Code, c.code) {
			t.Fatalf("%d days: %+v, want %s %s", c.days, row, c.status, c.code)
		}
	}

	// The archive is damaged on its disk: the next drill fails, loudly.
	data, err := os.ReadFile(run.Location)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)/2] ^= 1
	if err := os.WriteFile(run.Location, data, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err = s.app.Backups.RunDrill(context.Background())
	if err != nil || d.Status != backupops.DrillFailed || d.Error == "" {
		t.Fatalf("a damaged archive: %+v %v", d, err)
	}
	if n := openAlerts(s, backupops.KeyDrillFailed); n != 1 {
		t.Fatalf("%d drill alerts", n)
	}
	if row := verifiedRow(); row.Status != scorecard.StatusFailing || row.Code != "failed" {
		t.Fatalf("a failed drill: %+v", row)
	}
	if left := s.rows(`SELECT datname FROM pg_database WHERE starts_with(datname, 'deskdb_verify_' || current_database() || '_')`); len(left) != 0 {
		t.Fatalf("scratch databases left: %v", left)
	}

	// A good backup and a good drill make it right again.
	data[len(data)/2] ^= 1
	if err := os.WriteFile(run.Location, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if d, err = s.app.Backups.RunDrill(context.Background()); err != nil || d.Status != backupops.DrillSucceeded {
		t.Fatalf("after repairing it: %+v %v", d, err)
	}
	if n := openAlerts(s, backupops.KeyDrillFailed); n != 0 {
		t.Fatalf("the drill alert stays: %d", n)
	}

	// Switched off, the row says so.
	ada.send(http.MethodPatch, adminURL("settings"), map[string]any{"values": map[string]any{"verify.restore_drill": false}}).wantStatus(http.StatusOK)
	if row := verifiedRow(); row.Status != scorecard.StatusSkipped || row.Code != "off" {
		t.Fatalf("switched off: %+v", row)
	}
}

func TestADrillThatCannotRunIsSkippedWithItsReasonOnTheScorecard(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.DataDir = t.TempDir() })
	ada, _ := s.admin()
	scratchTemplate(s)
	saveBackupSettings(ada, map[string]any{"encryption": "recovery_key"}).wantStatus(http.StatusOK)
	backupAndWait(t, s, ada)
	// Another drill (or a leftover lock) is in the way.
	conn, err := s.pool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(context.Background(), `SELECT pg_advisory_lock($1)`, backup.DrillLockKey); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, backup.DrillLockKey) }()
	d, err := s.app.Backups.RunDrill(context.Background())
	if err != nil || d.Status != backupops.DrillSkipped || !strings.Contains(d.Reason, "another") {
		t.Fatalf("drill: %+v %v", d, err)
	}
	var r admin.ScorecardReport
	ada.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
	if row := scorecardRow(r, "backup_verified"); row.Status != scorecard.StatusWarning || !strings.Contains(row.Detail, "another") {
		t.Fatalf("row: %+v", row)
	}
	if n := openAlerts(s, backupops.KeyDrillFailed); n != 0 {
		t.Fatalf("a skipped drill is no failure, but %d alerts are open", n)
	}
}

// ---------------------------------------------------------------- scrub

func TestTheScrubFindsMissingAndChangedAttachmentFiles(t *testing.T) {
	dataDir := t.TempDir()
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.DataDir = dataDir })
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	table := createTable(ada, base.ID, "Tasks")
	files := addField(ada, table.ID, "Files", "attachment", nil)
	record := addRecords(ada, table, "Row")[0]
	path := url("tables", table.ID.String(), "records", record.ID.String(), "fields", files.ID.String(), "attachments")
	upload := func(name, text string) api.Attachment {
		var a api.Attachment
		r := uploadAttachment(ada, path, name, []byte(text))
		r.wantStatus(http.StatusCreated)
		r.into(&a)
		return a
	}
	keep := upload("keep.txt", "this file stays as it is")
	gone := upload("gone.txt", "this file will be deleted")
	edit := upload("edit.txt", "this file will be edited!")
	if keep.SHA256 == "" || len(keep.SHA256) != 64 {
		t.Fatalf("an upload records its checksum: %+v", keep)
	}
	file := func(a api.Attachment) string {
		return filepath.Join(dataDir, "attachments", ws.ID.String(), a.ID.String())
	}

	res, err := s.app.Scrub.Run(context.Background(), scrub.ModeFull)
	if err != nil || res.Checked != 3 || len(res.Failing) != 0 || res.New != 0 {
		t.Fatalf("an intact store: %+v %v", res, err)
	}
	if n := openAlerts(s, scrub.KeyAlert); n != 0 {
		t.Fatalf("%d alerts for an intact store", n)
	}

	if err := os.Remove(file(gone)); err != nil {
		t.Fatal(err)
	}
	// Same size, other bytes: only the checksum sees it.
	if err := os.WriteFile(file(edit), []byte("this file will be EDITED!"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = s.app.Scrub.Run(context.Background(), scrub.ModeSample)
	if err != nil {
		t.Fatal(err)
	}
	problems := map[string]string{}
	for _, f := range res.Failing {
		problems[f.Key] = f.Problem
	}
	if len(problems) != 2 || problems[ws.ID.String()+"/"+gone.ID.String()] != scrub.ProblemMissing ||
		problems[ws.ID.String()+"/"+edit.ID.String()] != scrub.ProblemChanged || res.New != 2 {
		t.Fatalf("the sample found %+v", res)
	}
	if n := openAlerts(s, scrub.KeyAlert); n != 1 {
		t.Fatalf("%d scrub alerts", n)
	}
	var open struct{ Severity string }
	if err := s.pool.QueryRow(context.Background(), `SELECT severity FROM deskdb.instance_alerts WHERE key = $1 AND cleared_at IS NULL`, scrub.KeyAlert).Scan(&open.Severity); err != nil || open.Severity != "critical" {
		t.Fatalf("severity %q %v", open.Severity, err)
	}
	if body := string(ada.send(http.MethodGet, "/metrics", nil).body); !strings.Contains(body, "deskdb_attachment_scrub_failures_total 2") {
		t.Errorf("/metrics:\n%s", grepLines(body, "scrub"))
	}
	// The next night's sample looks at them again and does not count them twice.
	if res, err = s.app.Scrub.Run(context.Background(), scrub.ModeSample); err != nil || len(res.Failing) != 2 || res.New != 0 {
		t.Fatalf("the second night: %+v %v", res, err)
	}
	if body := string(ada.send(http.MethodGet, "/metrics", nil).body); !strings.Contains(body, "deskdb_attachment_scrub_failures_total 2") {
		t.Errorf("a failure was counted twice:\n%s", grepLines(body, "scrub"))
	}

	// Restored from a backup: the alert goes away.
	if err := os.WriteFile(file(gone), []byte("this file will be deleted"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file(edit), []byte("this file will be edited!"), 0o600); err != nil {
		t.Fatal(err)
	}
	if res, err = s.app.Scrub.Run(context.Background(), scrub.ModeSample); err != nil || len(res.Failing) != 0 {
		t.Fatalf("after repairing: %+v %v", res, err)
	}
	if n := openAlerts(s, scrub.KeyAlert); n != 0 {
		t.Fatalf("the alert stays: %d", n)
	}
	if st, err := s.app.Scrub.ReadState(context.Background()); err != nil || st.LastFullAt == nil || st.LastRunMode != scrub.ModeSample {
		t.Fatalf("state: %+v %v", st, err)
	}
}

func TestTheNightlyScrubIsARollingSampleWithACursor(t *testing.T) {
	dataDir := t.TempDir()
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.DataDir = dataDir })
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	table := createTable(ada, base.ID, "Tasks")
	files := addField(ada, table.ID, "Files", "attachment", nil)
	record := addRecords(ada, table, "Row")[0]
	path := url("tables", table.ID.String(), "records", record.ID.String(), "fields", files.ID.String(), "attachments")
	for i := 0; i < 5; i++ {
		uploadAttachment(ada, path, "f.txt", []byte("file "+strings.Repeat("x", i+1))).wantStatus(http.StatusCreated)
	}
	// A scrub that may look at two files a night walks through five in three nights.
	sc, err := scrub.New(scrub.Options{Pool: s.pool, Files: s.app.Attachments, Alerts: s.app.Alerts, SampleFiles: 2})
	if err != nil {
		t.Fatal(err)
	}
	var seen []int
	for night := 0; night < 4; night++ {
		res, err := sc.Run(context.Background(), scrub.ModeSample)
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, res.Checked)
	}
	if want := []int{2, 2, 1, 2}; !slices.Equal(seen, want) {
		t.Fatalf("files checked per night: %v, want %v", seen, want)
	}
	st, _ := sc.ReadState(context.Background())
	if st.Cursor == "" || st.LastRunMode != scrub.ModeSample {
		t.Fatalf("state after the wrap and two files more: %+v", st)
	}
}

// M5 review D2: an archive whose read-back failed does not count toward the
// retention, and the newest archive that verified is never deleted.
func TestRetentionIgnoresArchivesThatFailedTheirReadBack(t *testing.T) {
	var dataDir string
	s := startConfigured(t, func(cfg *kernel.Config) { dataDir = t.TempDir(); cfg.DataDir = dataDir })
	ada, _ := s.admin()
	saveBackupSettings(ada, map[string]any{"keepLast": 10}).wantStatus(http.StatusOK)

	var runs []backupops.BackupRun
	for i := 0; i < 3; i++ {
		run := backupAndWait(t, s, ada)
		if run.Status != backupops.StatusSucceeded || run.Verify == nil || run.Verify.Status != backupops.VerifyOK {
			t.Fatalf("run %d: %+v", i, run)
		}
		runs = append(runs, run)
		time.Sleep(1100 * time.Millisecond) // archive names carry the second
	}
	// The two newest archives turn out damaged.
	s.exec(`UPDATE deskdb.backup_runs SET verify_status = 'failed' WHERE id = ANY($1)`, []uuid.UUID{runs[1].ID, runs[2].ID})
	ctx := context.Background()
	local := &targets.Local{Dir: filepath.Join(dataDir, "backups")}
	if err := s.app.Backups.Prune(ctx, local, destinations.Retention{Last: 1}); err != nil {
		t.Fatal(err)
	}
	present := func(r backupops.BackupRun) bool { _, err := os.Stat(r.Location); return err == nil }
	if !present(runs[0]) {
		t.Fatal("the only archive that verified was pruned in favour of damaged ones")
	}
	if !present(runs[1]) || !present(runs[2]) {
		t.Fatal("damaged archives newer than the newest good one were deleted")
	}

	// Once a newer archive verifies, the damaged ones and the old one go.
	saveBackupSettings(ada, map[string]any{"keepLast": 1}).wantStatus(http.StatusOK)
	last := backupAndWait(t, s, ada)
	if last.Verify == nil || last.Verify.Status != backupops.VerifyOK {
		t.Fatalf("last run: %+v", last)
	}
	// The prune runs after the run is marked as succeeded.
	testutil.EventuallyState(t, 30*time.Second, "the old archives to be pruned", func() (bool, string) {
		ok := present(last) && !present(runs[0]) && !present(runs[1]) && !present(runs[2])
		return ok, fmt.Sprintf("new %v, old %v %v %v", present(last), present(runs[0]), present(runs[1]), present(runs[2]))
	})
}

// M5 review D2: a run whose primary copy does not read back does not ping the
// dead-man heartbeat and does not clear the failure alert.
func TestAFailedReadBackDoesNotPingTheHeartbeat(t *testing.T) {
	dir := t.TempDir()
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.Outbound.AllowedNetworks = loopback
		cfg.DataDir = dir
	})
	ada, _ := s.admin()
	beat := newReceiver(t)
	ada.ok(http.MethodPut, adminURL("alerts", "channels"), map[string]any{
		"emailEnabled": true, "webhookUrl": "", "heartbeatUrl": beat.srv.URL + "/ping/abc", "language": "en",
	}, nil)

	run := backupAndWait(t, s, ada)
	if run.Status != backupops.StatusSucceeded || run.Verify == nil || run.Verify.Status != backupops.VerifyOK {
		t.Fatalf("first run: %+v", run)
	}
	// Wait for at least one ping, then insist on exactly one: a second ping
	// (a run that was reclaimed and ran again) is then a clear failure and not
	// a timeout.
	waitFor(t, s, 0, "the heartbeat of a good run", func() bool { return len(beat.all()) >= 1 })
	if n := len(beat.all()); n != 1 {
		t.Fatalf("%d heartbeats after the first good run, want 1", n)
	}

	// From now on no signing key is trusted: the read-back refuses the archive.
	s.app.Backups.Checker().TrustedSigningKeys = func(context.Context) []string { return []string{"00000000000000000000000000000000"} }
	time.Sleep(1100 * time.Millisecond)
	run = backupAndWait(t, s, ada)
	if run.Verify == nil || run.Verify.Status != backupops.VerifyFailed {
		t.Fatalf("the read-back should have failed: %+v", run.Verify)
	}
	time.Sleep(300 * time.Millisecond)
	if n := len(beat.all()); n != 1 {
		t.Fatalf("%d heartbeats, want 1: a run that does not read back must not ping", n)
	}
	if openAlerts(s, backupops.KeyVerifyFailed) != 1 {
		t.Fatal("no verification alert")
	}
}
