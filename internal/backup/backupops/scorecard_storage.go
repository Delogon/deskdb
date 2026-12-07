package backupops

// M5-S04: backups are encrypted, and not on the disk they protect, and a
// copy is off-site.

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
	"github.com/Delogon/deskdb/internal/scorecard"
)

// StorageChecks are the rows "backup_encryption", "backup_location" and
// "backup_offsite".
func StorageChecks() []scorecard.Check {
	return []scorecard.Check{
		{
			ID: "backup_encryption", Title: "Backups are encrypted",
			Why: "A plain archive holds every record and every attachment. Anybody who gets a copy of it, from a cloud bucket, a lost disk or a forgotten download, can read all of it.",
			Fix: scorecard.ScorecardFix{Section: "backups", Setting: "DESKDB_BACKUP_ENCRYPTION"}, Run: checkBackupEncryption,

			TitleDE: "Backups sind verschlüsselt",
			WhyDE:   "Ein unverschlüsseltes Archiv enthält jeden Datensatz und jeden Anhang. Wer eine Kopie bekommt, aus einem Cloud-Bucket, von einem verlorenen Datenträger oder aus einem vergessenen Download, kann alles lesen.",
			FindingsDE: map[string]scorecard.Finding{
				"none":         scorecard.Plain("Backups werden unverschlüsselt geschrieben. Wer eine Kopie bekommt, kann alle Daten lesen. Wählen Sie im Bereich Backups den Wiederherstellungsschlüssel (Standard) oder eine Passphrase."),
				"passphrase":   scorecard.Plain("Backups sind mit einer Passphrase verschlüsselt."),
				"instance_key": scorecard.Plain("Backups sind mit dem geheimen Schlüssel der Instanz verschlüsselt."),
				"recovery_key": scorecard.Plain("Backups sind mit dem Wiederherstellungsschlüssel verschlüsselt."),
			},
		},
		{
			ID: "backup_location", Title: "Backups are not on the same disk as the data",
			Why: "A backup on the disk it protects is lost with that disk, and a full disk stops both. Keep archives on another disk or in an S3-compatible bucket.",
			Fix: scorecard.ScorecardFix{Section: "backups", Setting: "DESKDB_BACKUP_DIR"}, Run: checkBackupLocation,

			TitleDE: "Backups liegen nicht auf demselben Datenträger wie die Daten",
			WhyDE:   "Ein Backup auf dem Datenträger, den es schützt, geht mit ihm verloren, und ein voller Datenträger stoppt beides. Legen Sie Archive auf einen anderen Datenträger oder in einen S3-kompatiblen Bucket.",
			FindingsDE: map[string]scorecard.Finding{
				"remote": scorecard.Plain("Backups gehen in einen S3-kompatiblen Bucket, nicht auf einen Datenträger dieses Servers."),
				"same_disk": func(a []any) string {
					name := fmt.Sprint(a[1])
					if name == "the PostgreSQL data directory" {
						name = "dem PostgreSQL-Datenverzeichnis"
					}
					return fmt.Sprintf("Backups werden nach %v geschrieben, das auf demselben Datenträger liegt wie %s (%v). "+
						"Ein Datenträgerausfall verliert Daten und Backups zugleich. Nutzen Sie einen anderen Datenträger (DESKDB_BACKUP_DIR) oder einen S3-kompatiblen Bucket.", a[0], name, a[2])
				},
				"unknown": scorecard.Plain("Auf welchem Datenträger das Backup-Verzeichnis liegt, lässt sich auf diesem System nicht lesen."),
				"ok":      scorecard.Format("Das Backup-Verzeichnis %v liegt auf einem anderen Datenträger als die Daten."),
				"same_disk_offsite": func(a []any) string {
					name := fmt.Sprint(a[1])
					if name == "the PostgreSQL data directory" {
						name = "dem PostgreSQL-Datenverzeichnis"
					}
					return fmt.Sprintf("Backups werden auch off-site kopiert; die lokale Kopie in %v liegt auf demselben Datenträger wie %s (%v), das ist vertretbar.", a[0], name, a[2])
				},
			},
		},
		{
			ID: "backup_offsite", Title: "Off-site copy",
			Why: "Backups on the same server are lost with it: a fire, a theft or a failed disk takes the data and its backups together. A copy in an S3-compatible bucket, on an SFTP server or in a WebDAV folder survives that.",
			Fix: scorecard.ScorecardFix{Section: "backups"}, Run: checkOffsite,

			TitleDE: "Off-Site-Kopie",
			WhyDE:   "Backups auf demselben Server gehen mit ihm verloren: Brand, Diebstahl oder ein defekter Datenträger nehmen Daten und Backups zugleich. Eine Kopie in einem S3-kompatiblen Bucket, auf einem SFTP-Server oder in einem WebDAV-Ordner übersteht das.",
			FindingsDE: map[string]scorecard.Finding{
				"none":           scorecard.Plain("Backups liegen nur auf diesem Server. Fügen Sie im Bereich Backups ein Off-Site-Ziel (S3, SFTP oder WebDAV) hinzu, damit jedes Backup auch weggeschrieben wird."),
				"never":          scorecard.Plain("Ein Off-Site-Ziel ist eingerichtet, aber noch kein Backup wurde dorthin kopiert. Starten Sie ein Backup und sehen Sie sich seine Kopien im Bereich Backups an."),
				"failing":        scorecard.Format("Das letzte Backup konnte nicht off-site kopiert werden: %v"),
				"ok":             scorecard.Format("Die letzte Off-Site-Kopie entstand am %[2]v (%[1]v)."),
				"ok_protected":   scorecard.Format("Die letzte Off-Site-Kopie entstand am %[2]v (%[1]v). Der Bucket hat Versionierung oder Object Lock, gelöschte oder überschriebene Archive lassen sich wiederherstellen."),
				"ok_unprotected": scorecard.Format("Die letzte Off-Site-Kopie entstand am %[2]v (%[1]v). Der Bucket behält keine alten Versionen und hat kein Object Lock: Wer seine Schlüssel hat, kann die Backups löschen. Schalten Sie Versionierung oder Object Lock ein."),
			},
		},
	}
}

func checkBackupEncryption(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	mode, err := env.Settings.String(ctx, destinations.KeyEncryption)
	if err != nil {
		return scorecard.Result{}, err
	}
	switch mode {
	case crypt.EncryptionNone:
		return scorecard.Found(scorecard.StatusFailing, "none", "Backups are written without encryption. Anybody who gets a copy can read all data. Choose the recovery key (the default) or a passphrase in the Backups section.")
	case crypt.EncryptionPassphrase:
		return scorecard.Pass("passphrase", "Backups are encrypted with a passphrase.")
	case crypt.EncryptionInstanceKey:
		return scorecard.Pass("instance_key", "Backups are encrypted with the instance's secret key.")
	}
	return scorecard.Pass("recovery_key", "Backups are encrypted with the recovery key.")
}

// backupDirOf is the local directory archives go to, or "" for an S3 target.
func backupDirOf(ctx context.Context, env *scorecard.CheckEnv) (string, error) {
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

func checkBackupLocation(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	dir, err := backupDirOf(ctx, env)
	if err != nil {
		return scorecard.Result{}, err
	}
	if dir == "" {
		return scorecard.Pass("remote", "Backups go to an S3-compatible bucket, not to a disk of this server.")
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
				return scorecard.Pass("same_disk_offsite", "Backups are also copied off-site; the local copy in "+dir+" shares a disk with "+p.name+" ("+p.path+"), which is acceptable.", dir, p.name, p.path)
			}
			return scorecard.Found(scorecard.StatusWarning, "same_disk", "Backups are written to "+dir+", which is on the same disk as "+p.name+" ("+p.path+"). "+
				"A disk failure loses both the data and its backups. Use another disk (DESKDB_BACKUP_DIR) or an S3-compatible bucket.", dir, p.name, p.path)
		}
	}
	if !known {
		return scorecard.Found(scorecard.StatusSkipped, "unknown", "Which disk the backup directory is on cannot be read on this system.")
	}
	return scorecard.Pass("ok", "The backup directory "+dir+" is on a different disk than the data.", dir)
}

// M5-S07: a backup that never leaves the server's disks is lost with them.

func checkOffsite(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	o, err := Offsite(ctx, env.Pool, env.Settings)
	if err != nil {
		return scorecard.Result{}, err
	}
	switch {
	case !o.Configured:
		return scorecard.Found(scorecard.StatusWarning, "none", "Backups are kept only on this server. Add an off-site target (S3, SFTP or WebDAV) in the Backups section, so that every backup is also copied away.")
	case !o.Succeeded:
		return scorecard.Found(scorecard.StatusWarning, "never", "An off-site target is set, but no backup has been copied to it yet. Run a backup and look at its copies in the Backups section.")
	case o.LatestFailed:
		return scorecard.Found(scorecard.StatusWarning, "failing", "The latest backup could not be copied off-site: "+o.LatestError, o.LatestError)
	}
	when := o.LastSuccess.UTC().Format("2006-01-02 15:04 UTC")
	switch o.Protection {
	case destinations.ProtectionNone:
		return scorecard.Pass("ok_unprotected", "The latest off-site copy was made on "+when+" ("+o.LastSuccessTarget+"). The bucket keeps no old versions and has no Object Lock: whoever holds its keys can delete the backups. Switch on versioning or Object Lock.", o.LastSuccessTarget, when)
	case destinations.ProtectionVersioning, destinations.ProtectionLock, destinations.ProtectionBoth:
		return scorecard.Pass("ok_protected", "The latest off-site copy was made on "+when+" ("+o.LastSuccessTarget+"). The bucket has versioning or Object Lock on, so deleted or overwritten archives can be recovered.", o.LastSuccessTarget, when)
	}
	return scorecard.Pass("ok", "The latest off-site copy was made on "+when+" ("+o.LastSuccessTarget+").", o.LastSuccessTarget, when)
}

// offsiteSucceeded reports whether an off-site copy has succeeded, which
// makes the same-disk warning of the local copy moot.
func offsiteSucceeded(ctx context.Context, env *scorecard.CheckEnv) bool {
	o, err := Offsite(ctx, env.Pool, env.Settings)
	return err == nil && o.Succeeded
}
