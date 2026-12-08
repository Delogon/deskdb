package integration

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/backup/backupops"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/targets/s3test"
	"github.com/Delogon/deskdb/internal/backup/targets/sftptest"
	"github.com/Delogon/deskdb/internal/backup/targets/webdavtest"
	"github.com/Delogon/deskdb/internal/fsinfo"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/testutil"
)

// Off-site targets (M5-S07, docs/BACKUP.md): a run writes to the primary
// target and to every further target, records each outcome and alerts when an
// off-site copy fails.

func postTarget(c *client, in map[string]any) backupops.BackupTarget {
	c.t.Helper()
	var out backupops.BackupTarget
	c.ok(http.MethodPost, adminURL("backups", "targets"), in, &out)
	return out
}

func sftpValues(srv *sftptest.Server, dir string) map[string]string {
	host, port, _ := strings.Cut(srv.Addr, ":")
	return map[string]string{"host": host, "port": port, "user": srv.User, "password": srv.Password, "dir": dir, "hostKey": srv.Fingerprint}
}

func testTarget(c *client, kind string, values map[string]string) destinations.TargetTestResult {
	c.t.Helper()
	var out destinations.TargetTestResult
	c.ok(http.MethodPost, adminURL("backups", "targets", "test"), map[string]any{
		"target": map[string]any{"name": "t", "kind": kind, "enabled": true, "values": values},
	}, &out)
	return out
}

func TestARunWritesToEveryTargetAndRecordsEachOutcome(t *testing.T) {
	s3 := s3test.New("offsite")
	defer s3.Close()
	sftp, err := sftptest.New("alice", "pw")
	if err != nil {
		t.Fatal(err)
	}
	defer sftp.Close()
	davRoot := t.TempDir()
	dav := webdavtest.New(davRoot, "bob", "dav-pw")
	defer dav.Close()
	sftpDir := filepath.Join(t.TempDir(), "sftp-backups")

	s := startConfigured(t, withDataDir(t))
	ada, _ := s.admin()
	saveBackupSettings(ada, map[string]any{"encryption": "none", "keepLast": 2}).wantStatus(http.StatusOK)

	// Without an off-site target the row warns.
	var r admin.ScorecardReport
	ada.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
	if got := scorecardRow(r, "backup_offsite"); got.Status != scorecard.StatusWarning || got.Code != "none" {
		t.Fatalf("no off-site target: %+v", got)
	}

	// The wizard's test shows the exact failure, and the fingerprint to pin.
	noPin := sftpValues(sftp, sftpDir)
	delete(noPin, "hostKey")
	res := testTarget(ada, "sftp", noPin)
	if res.OK || res.HostKey == nil || res.HostKey.Fingerprint != sftp.Fingerprint || res.Field != "hostKey" {
		t.Fatalf("test without a pinned key: %+v", res)
	}
	wrong := sftpValues(sftp, sftpDir)
	wrong["password"] = "nope"
	if res := testTarget(ada, "sftp", wrong); res.OK || res.Step != "connect" || !strings.Contains(res.Error, "sign in") {
		t.Fatalf("test with a wrong password: %+v", res)
	}
	if res := testTarget(ada, "webdav", map[string]string{"url": dav.URL + "/b", "user": "bob", "password": "x"}); res.OK || !strings.Contains(res.Error, "401") {
		t.Fatalf("test with a wrong WebDAV password: %+v", res)
	}
	if res := testTarget(ada, "local", map[string]string{"dir": "relative"}); res.OK || res.Step != "settings" || res.Field != "dir" {
		t.Fatalf("test with a bad setting: %+v", res)
	}
	if res := testTarget(ada, "sftp", sftpValues(sftp, sftpDir)); !res.OK {
		t.Fatalf("test of a good SFTP target: %+v", res)
	}
	if res := testTarget(ada, "s3", map[string]string{"bucket": "offsite", "endpoint": s3.URL, "accessKeyId": "AKIA", "secretAccessKey": "x"}); !res.OK || res.Protection != "none" {
		t.Fatalf("test of a good S3 target: %+v", res)
	}
	if files, _ := os.ReadDir(sftpDir); len(files) != 0 {
		t.Fatalf("a test left %v", files)
	}

	sftpT := postTarget(ada, map[string]any{"name": "Office SFTP", "kind": "sftp", "enabled": true, "values": sftpValues(sftp, sftpDir)})
	postTarget(ada, map[string]any{"name": "NAS", "kind": "webdav", "enabled": true,
		"values": map[string]string{"url": dav.URL + "/deskdb", "user": "bob", "password": "dav-pw"}})
	s3.Versioning = true
	postTarget(ada, map[string]any{"name": "Bucket", "kind": "s3", "enabled": true,
		"values": map[string]string{"bucket": "offsite", "endpoint": s3.URL, "prefix": "nightly", "accessKeyId": "AKIA", "secretAccessKey": "s3-secret"}})
	// A name is unique, and the list never holds a secret.
	ada.send(http.MethodPost, adminURL("backups", "targets"), map[string]any{
		"name": "nas", "kind": "local", "enabled": true, "values": map[string]string{"dir": "/tmp/x"}}).refused(http.StatusConflict, "name")
	o := getBackups(ada)
	if len(o.Targets) != 3 || len(o.TargetKinds) != 4 {
		t.Fatalf("targets: %+v", o.Targets)
	}
	for _, tg := range o.Targets {
		if tg.Values["password"] != "" || tg.Values["secretAccessKey"] != "" || strings.Contains(tg.Location, "pw") {
			t.Fatalf("a secret is in the list: %+v", tg)
		}
	}
	if string(ada.send(http.MethodGet, adminURL("backups"), nil).body) == "" || strings.Contains(string(ada.send(http.MethodGet, adminURL("backups"), nil).body), "s3-secret") {
		t.Fatal("the overview shows a secret")
	}

	run := backupAndWait(t, s, ada)
	if run.Status != backupops.StatusSucceeded || len(run.Copies) != 3 || run.Warning != "" {
		t.Fatalf("run: %+v", run)
	}
	for _, c := range run.Copies {
		if c.Status != "succeeded" || c.Name != run.Name || c.SHA256 != run.SHA256 || c.SizeBytes == nil || *c.SizeBytes != *run.SizeBytes {
			t.Fatalf("copy: %+v, run %s %s", c, run.Name, run.SHA256)
		}
	}
	for _, dir := range []string{sftpDir, filepath.Join(davRoot, "deskdb")} {
		if _, err := os.Stat(filepath.Join(dir, run.Name)); err != nil {
			t.Fatalf("the archive is not in %s: %v", dir, err)
		}
	}
	if keys := s3.Keys(); len(keys) != 1 || keys[0] != "nightly/"+run.Name {
		t.Fatalf("bucket %v", keys)
	}
	if got := s.rows(`SELECT protection FROM deskdb.backup_run_targets WHERE kind = 's3'`); len(got) != 1 || got[0] != "versioning" {
		t.Fatalf("protection %v", got)
	}
	ada.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
	if got := scorecardRow(r, "backup_offsite"); got.Status != scorecard.StatusPass || got.Code != "ok_protected" {
		t.Fatalf("after an off-site copy: %+v", got)
	}

	// Retention prunes the archives of every target, and only DeskDB's own.
	for _, f := range []string{filepath.Join(sftpDir, "holiday.zip"), filepath.Join(davRoot, "deskdb", "notes.txt")} {
		if err := os.WriteFile(f, []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s3.Put("nightly/other.bin", []byte("mine"))
	backupAndWait(t, s, ada)
	last := backupAndWait(t, s, ada)
	// Pruning runs after the run is recorded as succeeded: wait for the last
	// target in line (S3) to be pruned before looking.
	testutil.Eventually(t, 10*time.Second, "the further targets are pruned", func() bool {
		return len(s3.Keys()) == 3 && s.count(`SELECT count(*) FROM deskdb.backup_run_targets WHERE pruned_at IS NOT NULL`) == 3
	})
	for _, dir := range []string{sftpDir, filepath.Join(davRoot, "deskdb")} {
		entries, _ := os.ReadDir(dir)
		own, foreign := 0, 0
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "deskdb-backup-") {
				own++
			} else {
				foreign++
			}
		}
		if own != 2 || foreign != 1 {
			t.Fatalf("%s: %d archives and %d foreign files after pruning, want 2 and 1", dir, own, foreign)
		}
	}
	if keys := s3.Keys(); len(keys) != 3 { // two archives and the foreign object
		t.Fatalf("bucket after pruning: %v", keys)
	}
	if _, ok := s3.Object("nightly/other.bin"); !ok {
		t.Fatal("a foreign object was pruned")
	}
	if n := s.count(`SELECT count(*) FROM deskdb.backup_run_targets WHERE pruned_at IS NOT NULL`); n != 3 {
		t.Fatalf("%d pruned copies, want 3", n)
	}
	_ = last

	// An off-site target that goes away fails its copy, not the run, and
	// raises the alert until a later run reaches it again.
	sftp.Close()
	failed := backupAndWait(t, s, ada)
	if failed.Status != backupops.StatusSucceeded || !strings.Contains(failed.Warning, "failed") {
		t.Fatalf("run with a dead target: %+v", failed)
	}
	var bad *backupops.RunCopy
	for i := range failed.Copies {
		if failed.Copies[i].Status == "failed" {
			bad = &failed.Copies[i]
		}
	}
	if bad == nil || bad.Label != "Office SFTP" || bad.Error == "" || len(failed.Copies) != 3 {
		t.Fatalf("copies: %+v", failed.Copies)
	}
	if _, err := os.Stat(filepath.Join(sftpDir, failed.Name)); err == nil {
		t.Fatal("a failed copy left an archive")
	}
	// Only the backup alerts count: the scorecard raises one of its own
	// whenever its periodic run finds the test instance's setup lacking.
	out := backupAlerts(getAlerts(ada, "en"))
	if len(out) != 1 || out[0].Key != backupops.KeyOffsiteFailed || !strings.Contains(out[0].Message, "Office SFTP") {
		t.Fatalf("alerts: %+v", out)
	}
	if de := backupAlerts(getAlerts(ada, "de")); !strings.Contains(de[0].Title, "Off-Site") {
		t.Fatalf("German alert: %+v", de)
	}
	ada.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
	if got := scorecardRow(r, "backup_offsite"); got.Status != scorecard.StatusWarning || got.Code != "failing" {
		t.Fatalf("with a failing target: %+v", got)
	}
	if tg := getBackups(ada).Targets[0]; tg.LastStatus != "failed" || tg.LastError == "" || tg.LastSuccessAt == nil {
		t.Fatalf("target state: %+v", tg)
	}

	// Disabling the dead target stops the failure; the alert clears with the next run.
	var upd backupops.BackupTarget
	ada.ok(http.MethodPut, adminURL("backups", "targets", sftpT.ID.String()), map[string]any{
		"name": "Office SFTP", "kind": "sftp", "enabled": false, "values": sftpValues(sftp, sftpDir)}, &upd)
	if upd.Enabled {
		t.Fatal("the target is still enabled")
	}
	backupAndWait(t, s, ada)
	if out := backupAlerts(getAlerts(ada, "en")); len(out) != 0 {
		t.Fatalf("alerts after the target was disabled: %+v", out)
	}
	ada.send(http.MethodDelete, adminURL("backups", "targets", sftpT.ID.String()), nil).wantStatus(http.StatusNoContent)
	if len(getBackups(ada).Targets) != 2 {
		t.Fatal("the target was not deleted")
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action LIKE 'admin.backup_target_%'`); n < 9 {
		t.Fatalf("%d audit entries for targets", n)
	}
}

func TestAnOffsiteCopyClearsTheSameDiskWarning(t *testing.T) {
	dav := webdavtest.New(t.TempDir(), "bob", "pw")
	defer dav.Close()
	data := t.TempDir()
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.DataDir = data })
	ada, _ := s.admin()
	var r admin.ScorecardReport
	ada.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
	if same, known := fsinfo.SameDevice(filepath.Join(data, "backups"), data); !known || !same {
		t.Skip("device ids are not readable here")
	}
	if got := scorecardRow(r, "backup_location"); got.Code != "same_disk" {
		t.Fatalf("before: %+v", got)
	}
	// An off-site target that no run has reached does not clear it.
	postTarget(ada, map[string]any{"name": "NAS", "kind": "webdav", "enabled": true,
		"values": map[string]string{"url": dav.URL + "/b", "user": "bob", "password": "pw"}})
	ada.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
	if got := scorecardRow(r, "backup_location"); got.Code != "same_disk" {
		t.Fatalf("before a successful copy: %+v", got)
	}
	if got := scorecardRow(r, "backup_offsite"); got.Status != scorecard.StatusWarning || got.Code != "never" {
		t.Fatalf("offsite before a copy: %+v", got)
	}
	backupAndWait(t, s, ada)
	ada.ok(http.MethodGet, adminURL("scorecard"), nil, &r)
	if got := scorecardRow(r, "backup_location"); got.Status != scorecard.StatusPass || got.Code != "same_disk_offsite" {
		t.Fatalf("after a successful copy: %+v", got)
	}
}

// backupAlerts are the open alerts that backups raise.
func backupAlerts(o admin.AlertOverview) []admin.AlertView {
	var out []admin.AlertView
	for _, a := range o.Open {
		if strings.HasPrefix(a.Key, "backup.") {
			out = append(out, a)
		}
	}
	return out
}
