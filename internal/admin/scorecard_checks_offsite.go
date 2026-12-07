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
