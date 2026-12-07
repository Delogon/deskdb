package admin

// M5-S04: backups are encrypted, and not on the disk they protect.
// Registered in builtinChecks() by backupChecks().

import (
	"context"
	"fmt"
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

			TitleDE: "Backups sind verschlüsselt",
			WhyDE:   "Ein unverschlüsseltes Archiv enthält jeden Datensatz und jeden Anhang. Wer eine Kopie bekommt, aus einem Cloud-Bucket, von einem verlorenen Datenträger oder aus einem vergessenen Download, kann alles lesen.",
			FindingsDE: map[string]Finding{
				"none":         plain("Backups werden unverschlüsselt geschrieben. Wer eine Kopie bekommt, kann alle Daten lesen. Wählen Sie im Bereich Backups den Wiederherstellungsschlüssel (Standard) oder eine Passphrase."),
				"passphrase":   plain("Backups sind mit einer Passphrase verschlüsselt."),
				"instance_key": plain("Backups sind mit dem geheimen Schlüssel der Instanz verschlüsselt."),
				"recovery_key": plain("Backups sind mit dem Wiederherstellungsschlüssel verschlüsselt."),
			},
		},
		{
			ID: "backup_location", Title: "Backups are not on the same disk as the data",
			Why: "A backup on the disk it protects is lost with that disk, and a full disk stops both. Keep archives on another disk or in an S3-compatible bucket.",
			Fix: ScorecardFix{Section: "backups", Setting: "DESKDB_BACKUP_DIR"}, Run: checkBackupLocation,

			TitleDE: "Backups liegen nicht auf demselben Datenträger wie die Daten",
			WhyDE:   "Ein Backup auf dem Datenträger, den es schützt, geht mit ihm verloren, und ein voller Datenträger stoppt beides. Legen Sie Archive auf einen anderen Datenträger oder in einen S3-kompatiblen Bucket.",
			FindingsDE: map[string]Finding{
				"remote": plain("Backups gehen in einen S3-kompatiblen Bucket, nicht auf einen Datenträger dieses Servers."),
				"same_disk": func(a []any) string {
					name := fmt.Sprint(a[1])
					if name == "the PostgreSQL data directory" {
						name = "dem PostgreSQL-Datenverzeichnis"
					}
					return fmt.Sprintf("Backups werden nach %v geschrieben, das auf demselben Datenträger liegt wie %s (%v). "+
						"Ein Datenträgerausfall verliert Daten und Backups zugleich. Nutzen Sie einen anderen Datenträger (DESKDB_BACKUP_DIR) oder einen S3-kompatiblen Bucket.", a[0], name, a[2])
				},
				"unknown": plain("Auf welchem Datenträger das Backup-Verzeichnis liegt, lässt sich auf diesem System nicht lesen."),
				"ok":      format("Das Backup-Verzeichnis %v liegt auf einem anderen Datenträger als die Daten."),
				"same_disk_offsite": func(a []any) string {
					name := fmt.Sprint(a[1])
					if name == "the PostgreSQL data directory" {
						name = "dem PostgreSQL-Datenverzeichnis"
					}
					return fmt.Sprintf("Backups werden auch off-site kopiert; die lokale Kopie in %v liegt auf demselben Datenträger wie %s (%v), das ist vertretbar.", a[0], name, a[2])
				},
			},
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
