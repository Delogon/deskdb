package admin

// M5-S07: a backup that never leaves the server's disks is lost with them.
// Registered in builtinChecks() by offsiteChecks().

import (
	"context"

	"github.com/Delogon/deskdb/internal/backup/backupops"
	"github.com/Delogon/deskdb/internal/backup/destinations"
)

func offsiteChecks() []Check {
	return []Check{{
		ID: "backup_offsite", Title: "Off-site copy",
		Why: "Backups on the same server are lost with it: a fire, a theft or a failed disk takes the data and its backups together. A copy in an S3-compatible bucket, on an SFTP server or in a WebDAV folder survives that.",
		Fix: ScorecardFix{Section: "backups"}, Run: checkOffsite,

		TitleDE: "Off-Site-Kopie",
		WhyDE:   "Backups auf demselben Server gehen mit ihm verloren: Brand, Diebstahl oder ein defekter Datenträger nehmen Daten und Backups zugleich. Eine Kopie in einem S3-kompatiblen Bucket, auf einem SFTP-Server oder in einem WebDAV-Ordner übersteht das.",
		FindingsDE: map[string]Finding{
			"none":           plain("Backups liegen nur auf diesem Server. Fügen Sie im Bereich Backups ein Off-Site-Ziel (S3, SFTP oder WebDAV) hinzu, damit jedes Backup auch weggeschrieben wird."),
			"never":          plain("Ein Off-Site-Ziel ist eingerichtet, aber noch kein Backup wurde dorthin kopiert. Starten Sie ein Backup und sehen Sie sich seine Kopien im Bereich Backups an."),
			"failing":        format("Das letzte Backup konnte nicht off-site kopiert werden: %v"),
			"ok":             format("Die letzte Off-Site-Kopie entstand am %[2]v (%[1]v)."),
			"ok_protected":   format("Die letzte Off-Site-Kopie entstand am %[2]v (%[1]v). Der Bucket hat Versionierung oder Object Lock, gelöschte oder überschriebene Archive lassen sich wiederherstellen."),
			"ok_unprotected": format("Die letzte Off-Site-Kopie entstand am %[2]v (%[1]v). Der Bucket behält keine alten Versionen und hat kein Object Lock: Wer seine Schlüssel hat, kann die Backups löschen. Schalten Sie Versionierung oder Object Lock ein."),
		},
	}}
}

func checkOffsite(ctx context.Context, env *CheckEnv) (Result, error) {
	o, err := backupops.Offsite(ctx, env.Pool, env.Settings)
	if err != nil {
		return Result{}, err
	}
	switch {
	case !o.Configured:
		return res(StatusWarning, "none", "Backups are kept only on this server. Add an off-site target (S3, SFTP or WebDAV) in the Backups section, so that every backup is also copied away.")
	case !o.Succeeded:
		return res(StatusWarning, "never", "An off-site target is set, but no backup has been copied to it yet. Run a backup and look at its copies in the Backups section.")
	case o.LatestFailed:
		return res(StatusWarning, "failing", "The latest backup could not be copied off-site: "+o.LatestError, o.LatestError)
	}
	when := o.LastSuccess.UTC().Format("2006-01-02 15:04 UTC")
	switch o.Protection {
	case destinations.ProtectionNone:
		return pass("ok_unprotected", "The latest off-site copy was made on "+when+" ("+o.LastSuccessTarget+"). The bucket keeps no old versions and has no Object Lock: whoever holds its keys can delete the backups. Switch on versioning or Object Lock.", o.LastSuccessTarget, when)
	case destinations.ProtectionVersioning, destinations.ProtectionLock, destinations.ProtectionBoth:
		return pass("ok_protected", "The latest off-site copy was made on "+when+" ("+o.LastSuccessTarget+"). The bucket has versioning or Object Lock on, so deleted or overwritten archives can be recovered.", o.LastSuccessTarget, when)
	}
	return pass("ok", "The latest off-site copy was made on "+when+" ("+o.LastSuccessTarget+").", o.LastSuccessTarget, when)
}

// offsiteSucceeded reports whether an off-site copy has succeeded, which
// makes the same-disk warning of the local copy moot.
func offsiteSucceeded(ctx context.Context, env *CheckEnv) bool {
	o, err := backupops.Offsite(ctx, env.Pool, env.Settings)
	return err == nil && o.Succeeded
}
