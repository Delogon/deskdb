package admin

// M5-S12: point-in-time recovery (docs/PITR.md). With the WAL spool
// configured, the row judges DeskDB's own shipping, base backups and chain;
// without it, it reports what PostgreSQL says about archiving that someone
// else runs. Registered in builtinChecks() by pitrChecks().

import (
	"context"
	"fmt"
	"time"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/pitr"
)

// Thresholds of the "Point-in-time recovery" row.
const (
	pitrLagFail        = time.Hour
	pitrBaseWarnAfter  = 8 * 24 * time.Hour
	pitrBaseFailAfter  = 14 * 24 * time.Hour
	pitrReplicationFix = "docker compose exec postgres sh /docker-entrypoint-initdb.d/20-deskdb-replication.sh"
)

func pitrChecks() []Check {
	return []Check{{
		ID: "pitr", Title: "Point-in-time recovery",
		Why: "The daily backup loses the day's work when a disk fails in the evening. With WAL archiving and a weekly base backup, the database can be restored to any moment, minutes before the loss.",
		Fix: ScorecardFix{Section: "backups", Setting: "DESKDB_PITR_SPOOL"}, Run: checkPITR,
	}}
}

func checkPITR(ctx context.Context, env *CheckEnv) (Result, error) {
	cfg := kernel.PITRConfig{}
	var profile kernel.Profile
	if env.Cfg != nil {
		cfg, profile = env.Cfg.PITR, env.Cfg.Profile
	}
	now := env.now()
	st, err := pitr.ReadStatus(ctx, pitr.StatusOptions{
		Pool: env.Pool, Cfg: cfg, Profile: profile, Settings: env.Settings, Now: func() time.Time { return now },
	})
	if err != nil {
		return Result{}, err
	}
	a := st.Archiver
	switch st.Mode {
	case pitr.ModeOff:
		return res(StatusWarning, "off", "PostgreSQL does not archive its WAL, so a restore reaches only the last daily backup. The compose and all-in-one setups archive by themselves; for your own PostgreSQL see docs/PITR.md, for a managed database use the provider's point-in-time recovery.")
	case pitr.ModeExternal:
		if a.Failing() {
			return res(StatusFailing, "external_failing", "PostgreSQL archives its WAL outside DeskDB, but the last attempt failed ("+a.LastFailedWAL+"). Check the server's archive_command.", a.LastFailedWAL)
		}
		return pass("external_ok", fmt.Sprintf("PostgreSQL archives its WAL outside DeskDB (archive_mode %s, %d files archived). Restores to a point in time are done with that setup's own tools.", a.ArchiveMode, a.ArchivedCount), a.ArchiveMode, a.ArchivedCount)
	}

	lag := time.Duration(st.ArchiveLagSeconds * float64(time.Second))
	lagWarn := 3*time.Duration(st.ArchiveTimeoutSeconds)*time.Second + 5*time.Minute
	var newest *pitr.BaseRecord
	if len(st.BaseBackups) > 0 {
		newest = &st.BaseBackups[0]
	}
	switch {
	case a.ArchiveMode != "on" && a.ArchiveMode != "always":
		return res(StatusFailing, "archive_mode_off", "DESKDB_PITR_SPOOL is set, but PostgreSQL's archive_mode is "+a.ArchiveMode+": nothing reaches the spool. Start PostgreSQL with the archive settings of deploy/compose.yml.", a.ArchiveMode)
	case a.Failing():
		return res(StatusFailing, "archive_failing", "PostgreSQL's last attempt to archive WAL failed ("+a.LastFailedWAL+"). Check PostgreSQL's log and the spool directory.", a.LastFailedWAL)
	case lag > pitrLagFail:
		detail := fmt.Sprintf("The oldest WAL file has waited in the spool for %d minutes: a disk loss now loses that much.", int(lag.Minutes()))
		if st.LastError != "" {
			detail += " Shipping fails: " + st.LastError
		}
		return res(StatusFailing, "lag_high", detail, int(lag.Minutes()), st.LastError)
	case newest != nil && newest.Verify == "failed" && (st.LastBaseBackup == nil || newest.StartedAt.After(st.LastBaseBackup.StartedAt)):
		return res(StatusFailing, "verify_failed", "The newest base backup did not verify: "+newest.VerifyError, newest.VerifyError)
	}
	if st.LastBaseBackup == nil || st.LastBaseBackup.FinishedAt == nil {
		if !st.Replication {
			return res(StatusWarning, "no_replication", "WAL is archived, but no base backup can be taken: the replication connection (DESKDB_REPLICATION_DATABASE_URL) is not set. On an existing compose install run once: "+pitrReplicationFix+", then set DESKDB_REPLICATION_PASSWORD (docs/UPGRADING.md).", pitrReplicationFix)
		}
		return res(StatusWarning, "no_base", "WAL is archived; the first base backup has not finished yet, so no moment can be restored to. It starts by itself within minutes.")
	}
	when := st.LastBaseBackup.FinishedAt.UTC().Format("2006-01-02 15:04 UTC")
	age := now.Sub(*st.LastBaseBackup.FinishedAt)
	switch {
	case age > pitrBaseFailAfter:
		return res(StatusFailing, "base_stale", "The newest verified base backup is from "+when+", more than 14 days ago.", when)
	case age > pitrBaseWarnAfter:
		return res(StatusWarning, "base_old", "The newest verified base backup is from "+when+", more than 8 days ago. The weekly one did not succeed.", when)
	case st.OpenGap != nil:
		from := st.OpenGap.From.UTC().Format("2006-01-02 15:04 UTC")
		return res(StatusWarning, "gap_open", "WAL archiving was paused to keep the server running ("+st.OpenGap.Reason+"): changes since "+from+" cannot be restored to a point in time until the next base backup.", from, st.OpenGap.Reason)
	case lag > lagWarn:
		return res(StatusWarning, "lag", fmt.Sprintf("The oldest WAL file has waited in the spool for %d minutes.", int(lag.Minutes())), int(lag.Minutes()))
	case !st.Replication:
		return res(StatusWarning, "no_replication", "The replication connection (DESKDB_REPLICATION_DATABASE_URL) is missing, so the weekly base backup cannot run. On an existing compose install run once: "+pitrReplicationFix+", then set DESKDB_REPLICATION_PASSWORD (docs/UPGRADING.md).", pitrReplicationFix)
	}
	off, err := backup.Offsite(ctx, env.Pool, env.Settings)
	if err != nil {
		return Result{}, err
	}
	since := "-"
	if st.Window != nil {
		since = st.Window.From.UTC().Format("2006-01-02 15:04 UTC")
	}
	if !off.Configured {
		return res(StatusWarning, "local_only", "Restores reach back to "+since+", but WAL and base backups stay on this server: this protects against mistakes, not against losing this disk. Add an off-site target in the Backups section.", since)
	}
	if st.Encryption == backup.EncryptionNone {
		return pass("ok_plain", "Restores reach any moment since "+since+" (newest base backup "+when+"). WAL and base backups are not encrypted, like the backups.", since, when)
	}
	return pass("ok", "Restores reach any moment since "+since+" (newest base backup "+when+"); WAL is shipped off-site and encrypted.", since, when)
}
