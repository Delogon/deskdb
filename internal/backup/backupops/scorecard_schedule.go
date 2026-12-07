package backupops

// The scorecard rows of scheduled backups (#88, M5-S04): a schedule that runs,
// and the client programs it runs with.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/scorecard"
)

// backupMaxAge is how old the last successful backup may be.
const backupMaxAge = 48 * time.Hour

// ScheduleChecks are the rows "backups" and "backup_tools".
func ScheduleChecks() []scorecard.Check {
	return []scorecard.Check{
		{
			ID: "backups", Title: "Backups are scheduled and recent",
			Why: "A backup that is not made or not recent is the only protection against losing the data.",
			Fix: scorecard.ScorecardFix{Section: "backups", Setting: "DESKDB_BACKUP_SCHEDULE"}, Run: checkBackups,

			TitleDE: "Backups sind geplant und aktuell",
			WhyDE:   "Ein fehlendes oder veraltetes Backup ist der einzige Schutz gegen Datenverlust.",
			FindingsDE: map[string]scorecard.Finding{
				"none":            scorecard.Plain("Geplante Backups sind ausgeschaltet."),
				"none_yet":        scorecard.Format("Backups sind geplant (%v), aber noch keines ist gelaufen."),
				"never_succeeded": scorecard.Plain("Backups sind geplant, aber keines war erfolgreich."),
				"stale":           scorecard.Format("Das letzte erfolgreiche Backup war am %v, vor mehr als 2 Tagen."),
				"ok":              scorecard.Format("Das letzte erfolgreiche Backup war am %v."),
			},
		}, {
			ID: "backup_tools", Title: "Backup tools",
			Why: "Backups and snapshots run pg_dump and pg_restore. Without them, or with a version older than the database, no backup can be made or restored.",
			Fix: scorecard.ScorecardFix{Setting: "DESKDB_PG_DUMP"}, Run: checkBackupTools,

			TitleDE: "Backup-Werkzeuge",
			WhyDE:   "Backups und Snapshots nutzen pg_dump und pg_restore. Fehlen sie oder sind sie älter als die Datenbank, lässt sich kein Backup erstellen oder einspielen.",
			FindingsDE: map[string]scorecard.Finding{
				"missing": scorecard.Plain("pg_dump oder pg_restore wurde nicht gefunden. Installieren Sie den PostgreSQL-Client (postgresql-client-19) oder setzen Sie DESKDB_PG_DUMP und DESKDB_PG_RESTORE (siehe INSTALL.md)."),
				"too_old": scorecard.Format("pg_dump ist Version %v, der PostgreSQL-Server aber Version %v. Installieren Sie einen mindestens ebenso neuen Client oder verweisen Sie DESKDB_PG_DUMP und DESKDB_PG_RESTORE darauf."),
				"error":   scorecard.Format("Die Backup-Werkzeuge lassen sich nicht ausführen: %v"),
				"ok":      scorecard.Format("pg_dump %v passt zu PostgreSQL %v."),
			},
		},
	}
}

func checkBackups(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	// M5-S04: a schedule that was never set is the default (daily); only an
	// explicit "off" (an empty schedule that was saved or set by the
	// environment) fails here.
	schedule, _, err := destinations.New(destinations.Options{Pool: env.Pool, Settings: env.Settings, Now: env.At}).EffectiveSchedule(ctx)
	if err != nil {
		return scorecard.Result{}, err
	}
	if schedule == "" {
		return scorecard.Found(scorecard.StatusFailing, "none", "Scheduled backups are switched off.")
	}
	var finished *time.Time
	var anyRun bool
	err = env.Pool.QueryRow(ctx, `
		SELECT max(finished_at) FILTER (WHERE status = 'succeeded'), count(*) > 0 FROM deskdb.backup_runs`).Scan(&finished, &anyRun)
	if err != nil {
		return scorecard.Result{}, fmt.Errorf("read backup runs: %w", err)
	}
	switch {
	case finished == nil && !anyRun:
		return scorecard.Found(scorecard.StatusWarning, "none_yet", "Backups are scheduled ("+schedule+") but none has run yet.", schedule)
	case finished == nil:
		return scorecard.Found(scorecard.StatusFailing, "never_succeeded", "Backups are scheduled but none has succeeded.")
	case env.At().Sub(*finished) > backupMaxAge:
		return scorecard.Found(scorecard.StatusFailing, "stale", "The last successful backup was on "+finished.UTC().Format("2006-01-02 15:04 UTC")+", more than 2 days ago.", finished.UTC().Format("2006-01-02 15:04 UTC"))
	}
	return scorecard.Pass("ok", "The last successful backup was on "+finished.UTC().Format("2006-01-02 15:04 UTC")+".", finished.UTC().Format("2006-01-02 15:04 UTC"))
}

func checkBackupTools(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	var num int
	if err := env.Pool.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&num); err != nil {
		return scorecard.Result{}, fmt.Errorf("read the server version: %w", err)
	}
	info, err := pgtools.FromConfig(env.Cfg).CheckAgainst(ctx, num/10000)
	switch {
	case errors.Is(err, pgtools.ErrNotFound):
		return scorecard.Found(scorecard.StatusFailing, "missing", err.Error())
	case errors.Is(err, pgtools.ErrTooOld):
		return scorecard.Found(scorecard.StatusFailing, "too_old", err.Error(), info.ClientMajor, info.ServerMajor)
	case err != nil:
		return scorecard.Found(scorecard.StatusFailing, "error", "The backup tools cannot be run: "+err.Error(), err.Error())
	}
	return scorecard.Pass("ok", fmt.Sprintf("pg_dump %d works with PostgreSQL %d.", info.ClientMajor, info.ServerMajor), info.ClientMajor, info.ServerMajor)
}
