package backupops

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/fsinfo"
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/scorecard/scorecardtest"
)

// Tests of the scorecard rows of backups (#88).

func newCard(t *testing.T) *scorecardtest.Card {
	t.Helper()
	var checks []scorecard.Check
	checks = append(checks, ScheduleChecks()...)
	checks = append(checks, StorageChecks()...)
	checks = append(checks, VerifyChecks()...)
	return scorecardtest.New(t, checks, destinations.DefineSettings)
}

func TestBackupsCheck(t *testing.T) {
	c := newCard(t)
	// Never configured: the daily default is in force (M5-S04).
	c.Want("backups", scorecard.StatusWarning, "none_yet")
	c.Set(destinations.KeySchedule, "") // switched off on purpose
	c.Want("backups", scorecard.StatusFailing, "none")
	c.Set(destinations.KeySchedule, "@daily")
	c.Want("backups", scorecard.StatusWarning, "none_yet")

	insert := func(status string, finished time.Time) {
		_, err := c.Pool.Exec(context.Background(), `
			INSERT INTO deskdb.backup_runs (trigger, status, finished_at) VALUES ('scheduled', $1, $2)`, status, finished)
		if err != nil {
			t.Fatal(err)
		}
	}
	insert("failed", time.Now())
	c.Want("backups", scorecard.StatusFailing, "never_succeeded")
	insert("succeeded", time.Now().Add(-72*time.Hour))
	c.Want("backups", scorecard.StatusFailing, "stale")
	insert("succeeded", time.Now().Add(-3*time.Hour))
	c.Want("backups", scorecard.StatusPass, "ok")
	// A later failure does not hide the fresh success: the last backup is recent.
	insert("failed", time.Now())
	c.Want("backups", scorecard.StatusPass, "ok")
}

func TestBackupEncryptionAndLocationChecks(t *testing.T) {
	c := newCard(t)
	c.Want("backup_encryption", scorecard.StatusPass, "recovery_key") // the default
	c.Set(destinations.KeyEncryption, crypt.EncryptionPassphrase)
	c.Want("backup_encryption", scorecard.StatusPass, "passphrase")
	c.Set(destinations.KeyEncryption, crypt.EncryptionInstanceKey)
	c.Want("backup_encryption", scorecard.StatusPass, "instance_key")
	c.Set(destinations.KeyEncryption, crypt.EncryptionNone)
	c.Want("backup_encryption", scorecard.StatusFailing, "none")

	// The default backup directory is inside the data directory: same disk.
	if _, known := fsinfo.SameDevice(c.Cfg.DataDir, c.Cfg.DataDir); known {
		c.Want("backup_location", scorecard.StatusWarning, "same_disk")
	}
	c.Set(destinations.KeyTarget, "s3")
	c.Want("backup_location", scorecard.StatusPass, "remote")
}

// versionProgram writes a program that prints a pg_dump style version line.
func versionProgram(t *testing.T, dir, name string, major int) string {
	t.Helper()
	p := filepath.Join(dir, name)
	body := fmt.Sprintf("#!/bin/sh\necho '%s (PostgreSQL) %d.0'\n", name, major)
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBackupToolsCheck(t *testing.T) {
	c := newCard(t)
	var num int
	if err := c.Pool.QueryRow(context.Background(), `SELECT current_setting('server_version_num')::int`).Scan(&num); err != nil {
		t.Fatal(err)
	}
	server := num / 10000
	dir := t.TempDir()

	c.Cfg.PgDump = filepath.Join(dir, "absent")
	c.Cfg.PgRestore = ""
	c.Want("backup_tools", scorecard.StatusFailing, "missing")
	c.Cfg.PgDump = versionProgram(t, dir, "pg_dump", server-1)
	c.Cfg.PgRestore = versionProgram(t, dir, "pg_restore", server-1)
	c.Want("backup_tools", scorecard.StatusFailing, "too_old")
	c.Cfg.PgDump = versionProgram(t, dir, "pg_dump", server)
	c.Cfg.PgRestore = versionProgram(t, dir, "pg_restore", server+1)
	c.Want("backup_tools", scorecard.StatusPass, "ok")

	// German text exists for every code.
	for _, code := range []string{"missing", "too_old", "error", "ok"} {
		if _, ok := scorecardtest.GermanFinding(ScheduleChecks(), "backup_tools/"+code); !ok {
			t.Errorf("no German text for backup_tools/%s", code)
		}
	}
}
