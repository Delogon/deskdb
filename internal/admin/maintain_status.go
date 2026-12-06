package admin

// M5 review S1: whether `deskdb maintain` runs. It schedules and claims a
// heartbeat job every few minutes, like every other maintenance job; a
// schedule that nobody moves on, or a heartbeat that waits unclaimed, means no
// process runs the maintenance jobs. The scorecard
// row db_role warns, and the scorecard tick raises an alert.

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/alerts"
)

const (
	// KindMaintainHeartbeat is the job `deskdb maintain` (or a server that
	// runs every job) finishes every few minutes.
	KindMaintainHeartbeat = "maintain.heartbeat"
	// MaintainHeartbeatSchedule names its schedule, MaintainHeartbeatSpec says
	// how often it runs.
	MaintainHeartbeatSchedule = "maintain-heartbeat"
	MaintainHeartbeatSpec     = "@every 5m"
	// maintainGrace is how long a heartbeat may wait before the maintenance
	// process counts as missing: two of its runs, and the poll intervals.
	maintainGrace = 10 * time.Minute
	// KeyMaintainMissing is the alert raised while it is missing.
	KeyMaintainMissing = "maintain.missing"
)

func init() {
	alerts.Define(alerts.Def{
		Key: KeyMaintainMissing, Path: "/admin/scorecard",
		EN: alerts.Text{
			Title: "The maintenance process does not run",
			Body: "No `deskdb maintain` process is running the maintenance jobs (last seen: {since}). The weekly restore drill, audit retention, " +
				"the signed audit anchor and the collation rebuild wait until it runs again. Start it with DESKDB_OWNER_DATABASE_URL (docs/OPERATIONS.md).",
		},
		DE: alerts.Text{
			Title: "Der Wartungsprozess läuft nicht",
			Body: "Kein `deskdb maintain`-Prozess führt die Wartungsaufgaben aus (zuletzt gesehen: {since}). Die wöchentliche Wiederherstellungsprobe, " +
				"die Aufbewahrung des Audit-Protokolls, der signierte Audit-Anker und der Neuaufbau nach einer Collation-Änderung warten, bis er wieder läuft. " +
				"Starten Sie ihn mit DESKDB_OWNER_DATABASE_URL (docs/OPERATIONS.md).",
		},
	})
}

// MaintainStatus is what the job tables say about the maintenance process.
type MaintainStatus struct {
	// Missing is true while no process keeps the heartbeat's schedule (it
	// does not exist, or its next run is overdue: only a process that runs
	// the maintenance jobs enqueues them), or a heartbeat has waited longer
	// than the grace period without being claimed.
	Missing bool
	// LastSeen is when a heartbeat last finished; nil when none ever did (or
	// the finished jobs were removed, after a week).
	LastSeen *time.Time
}

// LastSeenText is LastSeen for a message.
func (m MaintainStatus) LastSeenText() string {
	if m.LastSeen == nil {
		return "it was set up (never seen)"
	}
	return m.LastSeen.UTC().Format(time.RFC3339)
}

// ReadMaintainStatus reads the heartbeats at now.
func ReadMaintainStatus(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, now time.Time) (MaintainStatus, error) {
	var st MaintainStatus
	err := q.QueryRow(ctx, `
		SELECT
			NOT EXISTS (SELECT 1 FROM deskdb.job_schedules WHERE name = $3 AND next_run_at >= $2)
			OR EXISTS (SELECT 1 FROM deskdb.jobs
			           WHERE kind = $1 AND state IN ('queued', 'failed') AND run_at < $2),
			(SELECT max(finished_at) FROM deskdb.jobs WHERE kind = $1 AND state = 'done')`,
		KindMaintainHeartbeat, now.Add(-maintainGrace), MaintainHeartbeatSchedule).Scan(&st.Missing, &st.LastSeen)
	if err != nil {
		return st, fmt.Errorf("read the maintenance heartbeat: %w", err)
	}
	return st, nil
}

// alertMaintain raises the alert while the maintenance process is missing and
// clears it when it is back. The scorecard tick calls it, in a server that
// leaves the owner's jobs to `deskdb maintain`.
func (o *Ops) alertMaintain(ctx context.Context) error {
	if !o.maintainExpected {
		return nil
	}
	st, err := ReadMaintainStatus(ctx, o.pool, time.Now())
	if err != nil {
		return err
	}
	if !st.Missing {
		return o.alerts.Clear(ctx, KeyMaintainMissing)
	}
	since := "-"
	if st.LastSeen != nil {
		since = st.LastSeen.UTC().Format(time.RFC3339)
	}
	return o.alerts.Raise(ctx, KeyMaintainMissing, alerts.SeverityWarning, map[string]any{"since": since})
}
