package backupops

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/settings"
)

// OffsiteState says whether backups leave this server's disks (M5-S07). The
// scorecard's "Off-site copy" row and the same-disk warning read it.
type OffsiteState struct {
	// Configured is true when the primary target is an S3 bucket or an
	// enabled further target is not a local directory.
	Configured bool
	// Succeeded is true when a copy on such a target succeeded and is still there.
	Succeeded bool
	// LastSuccess is when the latest such copy finished.
	LastSuccess time.Time
	// LastSuccessTarget names where: "S3 (primary)" or the target's name.
	LastSuccessTarget string
	// Protection is the protection the latest successful S3 copy reported
	// ("" when the latest copy is not on S3).
	Protection string
	// LatestFailed is true when the latest finished run's copy to an
	// off-site target failed; LatestError says why.
	LatestFailed bool
	LatestError  string
}

// Offsite reads the state from the settings and the run history.
func Offsite(ctx context.Context, pool *pgxpool.Pool, st *settings.Store) (OffsiteState, error) {
	var o OffsiteState
	primary, err := st.String(ctx, destinations.KeyTarget)
	if err != nil {
		return o, err
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.backup_targets WHERE enabled AND kind <> 'local'`).Scan(&n); err != nil {
		return o, err
	}
	o.Configured = primary == targets.KindS3 || n > 0

	err = pool.QueryRow(ctx, `
		SELECT finished_at, label, protection FROM (
			SELECT finished_at, 'S3 (primary)' AS label, protection FROM deskdb.backup_runs
			WHERE status = 'succeeded' AND target = 's3' AND pruned_at IS NULL AND missing_at IS NULL
			UNION ALL
			SELECT finished_at, label, protection FROM deskdb.backup_run_targets
			WHERE status = 'succeeded' AND kind <> 'local' AND pruned_at IS NULL AND missing_at IS NULL
		) c ORDER BY finished_at DESC LIMIT 1`).Scan(&o.LastSuccess, &o.LastSuccessTarget, &o.Protection)
	switch {
	case err == nil:
		o.Succeeded = true
	case !errors.Is(err, pgx.ErrNoRows):
		return o, err
	}

	var failed int
	var msg string
	err = pool.QueryRow(ctx, `
		SELECT count(*), coalesce(min(label || ': ' || error), '') FROM deskdb.backup_run_targets
		WHERE status = 'failed' AND kind <> 'local' AND run_id = (
			SELECT id FROM deskdb.backup_runs WHERE status = 'succeeded' ORDER BY finished_at DESC, id DESC LIMIT 1)`).Scan(&failed, &msg)
	if err != nil {
		return o, err
	}
	o.LatestFailed, o.LatestError = failed > 0, msg
	return o, nil
}
