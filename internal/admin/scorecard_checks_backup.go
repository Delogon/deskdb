package admin

// M5-S04: backups are encrypted, and not on the disk they protect.
// Registered in builtinChecks() by backupChecks().

import (
	"context"
	"os"
	"path/filepath"

	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/fsinfo"
)

func backupChecks() []Check {
	return []Check{
		{
			ID: "backup_encryption", Title: "Backups are encrypted",
			Why: "A plain archive holds every record and every attachment. Anybody who gets a copy of it, from a cloud bucket, a lost disk or a forgotten download, can read all of it.",
			Fix: ScorecardFix{Section: "backups", Setting: "DESKDB_BACKUP_ENCRYPTION"}, Run: checkBackupEncryption,
		},
		{
			ID: "backup_location", Title: "Backups are not on the same disk as the data",
			Why: "A backup on the disk it protects is lost with that disk, and a full disk stops both. Keep archives on another disk or in an S3-compatible bucket.",
			Fix: ScorecardFix{Section: "backups", Setting: "DESKDB_BACKUP_DIR"}, Run: checkBackupLocation,
		},
	}
}

func checkBackupEncryption(ctx context.Context, env *CheckEnv) (Result, error) {
	mode, err := env.Settings.String(ctx, destinations.KeyEncryption)
	if err != nil {
		return Result{}, err
	}
	switch mode {
	case crypt.EncryptionNone:
		return res(StatusFailing, "none", "Backups are written without encryption. Anybody who gets a copy can read all data. Choose the recovery key (the default) or a passphrase in the Backups section.")
	case crypt.EncryptionPassphrase:
		return pass("passphrase", "Backups are encrypted with a passphrase.")
	case crypt.EncryptionInstanceKey:
		return pass("instance_key", "Backups are encrypted with the instance's secret key.")
	}
	return pass("recovery_key", "Backups are encrypted with the recovery key.")
}

// backupDirOf is the local directory archives go to, or "" for an S3 target.
func backupDirOf(ctx context.Context, env *CheckEnv) (string, error) {
	target, err := env.Settings.String(ctx, destinations.KeyTarget)
	if err != nil || target == targets.KindS3 {
		return "", err
	}
	dir, err := env.Settings.String(ctx, destinations.KeyLocalDir)
	if err != nil {
		return "", err
	}
	if dir == "" {
		dir = filepath.Join(env.Cfg.DataDir, "backups")
	}
	return dir, nil
}

func checkBackupLocation(ctx context.Context, env *CheckEnv) (Result, error) {
	dir, err := backupDirOf(ctx, env)
	if err != nil {
		return Result{}, err
	}
	if dir == "" {
		return pass("remote", "Backups go to an S3-compatible bucket, not to a disk of this server.")
	}
	// The data directory, and the PostgreSQL data directory where this role
	// may read its path and it exists on this host.
	type place struct{ name, path string }
	places := []place{{"DESKDB_DATA_DIR", env.Cfg.DataDir}}
	if env.Pool != nil {
		// M5-S12: empty, without an error in PostgreSQL's log, when the role may not see it.
		if pgdir, err := db.DataDirectory(ctx, env.Pool); err == nil && pgdir != "" {
			if _, err := os.Stat(pgdir); err == nil {
				places = append(places, place{"the PostgreSQL data directory", pgdir})
			}
		}
	}
	known := false
	for _, p := range places {
		if p.path == "" {
			continue
		}
		same, ok := fsinfo.SameDevice(dir, p.path)
		known = known || ok
		if ok && same {
			if offsiteSucceeded(ctx, env) { // M5-S07: a copy elsewhere makes this one a convenience
				return pass("same_disk_offsite", "Backups are also copied off-site; the local copy in "+dir+" shares a disk with "+p.name+" ("+p.path+"), which is acceptable.", dir, p.name, p.path)
			}
			return res(StatusWarning, "same_disk", "Backups are written to "+dir+", which is on the same disk as "+p.name+" ("+p.path+"). "+
				"A disk failure loses both the data and its backups. Use another disk (DESKDB_BACKUP_DIR) or an S3-compatible bucket.", dir, p.name, p.path)
		}
	}
	if !known {
		return res(StatusSkipped, "unknown", "Which disk the backup directory is on cannot be read on this system.")
	}
	return pass("ok", "The backup directory "+dir+" is on a different disk than the data.", dir)
}
