// Package snapshots keeps point-in-time copies of one base: take, list,
// restore over the base, fork into a new base, delete (#84).
//
// A snapshot is a base-scoped archive of internal/backup, stored in the
// attachment storage (local directory or S3) under snapshots/<workspace>/<id>
// and counted toward the workspace's attachment quota. Taking, restoring and
// forking run as background jobs (internal/jobs); the row of deskdb.snapshot_runs
// is the progress a client polls. docs/SNAPSHOTS.md describes the design.
package snapshots

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/attachments"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/naming"
	"github.com/Delogon/deskdb/internal/outbox"
)

// Kinds of snapshot.
const (
	KindManual     = "manual"
	KindPreRestore = "pre_restore"
	KindDaily      = "daily"
	// KindSafety is taken before a token's large write (M6-A02, safety.go).
	KindSafety = "safety"
)

// DailySchedule is when automatic snapshots are taken.
const DailySchedule = "15 3 * * *"

// Limiter is the workspace quota (internal/quota).
type Limiter interface {
	CheckAttachment(ctx context.Context, workspaceID uuid.UUID, size int64) error
	CheckNewBase(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID) error
}

// Options configures the service.
type Options struct {
	Pool    *pgxpool.Pool
	Authz   *authz.Service
	Files   *attachments.Service
	Quota   Limiter
	Jobs    *jobs.Queue
	DataDir string
	Version string
	Log     *slog.Logger
	// Tools runs pg_dump and pg_restore.
	Tools *pgtools.Tools
	// OnSideTablesSkipped is the backup engine's hook for vector side tables
	// left out of a restore (M7-D12).
	OnSideTablesSkipped func(ctx context.Context, tx pgx.Tx, schema string, tables []string) error
	// SafetySlots is how many safety snapshots may be written at once (0: 2).
	SafetySlots int
	// LargeRows is storage.large_rows: from this many records a restore notes
	// itself in the audit log, not in every record's history (nil: the
	// standard profile's value).
	LargeRows func(ctx context.Context) int64
}

// Service takes, restores and forks snapshots.
type Service struct {
	pool    *pgxpool.Pool
	authz   *authz.Service
	files   *attachments.Service
	limits  Limiter
	dataDir string
	version string
	log     *slog.Logger
	tools   *pgtools.Tools
	// onSideSkipped is the restore hook of vector side tables (M7-D12).
	onSideSkipped func(ctx context.Context, tx pgx.Tx, schema string, tables []string) error
	// safety serialises the safety snapshots of a base (safety.go).
	safety      safetyState
	safetySlots int
	largeRows   func(ctx context.Context) int64
	// safetyWaitFor replaces safetyWait in tests.
	safetyWaitFor time.Duration

	takeJob    jobs.Kind[runArgs]
	restoreJob jobs.Kind[runArgs]
	forkJob    jobs.Kind[runArgs]
}

type runArgs struct {
	RunID uuid.UUID `json:"runId"`
}

// New creates the service and registers its job kinds and the daily schedule.
// Call it before the queue starts.
func New(o Options) (*Service, error) {
	s := &Service{pool: o.Pool, authz: o.Authz, files: o.Files, limits: o.Quota,
		dataDir: o.DataDir, version: o.Version, log: o.Log, tools: o.Tools, onSideSkipped: o.OnSideTablesSkipped, safetySlots: o.SafetySlots, largeRows: o.LargeRows}
	if s.safetySlots <= 0 {
		s.safetySlots = 2
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	opts := jobs.KindOptions{MaxAttempts: 1, Timeout: 4 * time.Hour, MaxConcurrent: 1, PausesHeavy: true}
	s.takeJob = jobs.Register(o.Jobs, "snapshots.take", opts, func(ctx context.Context, j jobs.Job[runArgs]) error {
		return s.runTake(ctx, j.Args.RunID)
	})
	s.restoreJob = jobs.Register(o.Jobs, "snapshots.restore", opts, func(ctx context.Context, j jobs.Job[runArgs]) error {
		return s.runRestore(ctx, j.Args.RunID)
	})
	s.forkJob = jobs.Register(o.Jobs, "snapshots.fork", opts, func(ctx context.Context, j jobs.Job[runArgs]) error {
		return s.runFork(ctx, j.Args.RunID)
	})
	daily := jobs.Register(o.Jobs, "snapshots.daily", jobs.KindOptions{MaxAttempts: 3, Timeout: 4 * time.Hour, PausesHeavy: true},
		func(ctx context.Context, _ jobs.Job[struct{}]) error { return s.RunDaily(ctx) })
	if err := daily.Every("snapshots.daily", DailySchedule, struct{}{}); err != nil {
		return nil, err
	}
	return s, nil
}

// engine builds the backup engine of this instance.
func (s *Service) engine() *backup.Engine {
	backend, bucket, endpoint, region := s.files.Backend()
	return &backup.Engine{Pool: s.pool, DataDir: s.dataDir, Version: s.version, Log: s.log,
		Backend: backend, S3Bucket: bucket, S3Endpoint: endpoint, S3Region: region, Tools: s.tools,
		OnSideTablesSkipped: s.onSideSkipped}
}

func storageKey(workspace, snapshot uuid.UUID) string {
	return "snapshots/" + workspace.String() + "/" + snapshot.String() + ".tar.gz"
}

// ------------------------------------------------------------------ types

// Snapshot is one entry of a base's list.
type SnapshotInfo struct {
	ID         uuid.UUID  `json:"id"`
	BaseID     uuid.UUID  `json:"baseId"`
	Name       string     `json:"name"`
	Kind       string     `json:"kind" enum:"manual,pre_restore,daily,safety"`
	State      string     `json:"state" enum:"pending,ready,failed"`
	SizeBytes  int64      `json:"sizeBytes"`
	Error      string     `json:"error,omitempty"`
	AuthorID   *uuid.UUID `json:"authorId,omitempty"`
	AuthorName string     `json:"authorName,omitempty" doc:"Empty for a snapshot taken by the daily schedule."`
	CreatedAt  time.Time  `json:"createdAt"`
}

// Run is the progress of a background snapshot, restore or fork.
type SnapshotRun struct {
	ID               uuid.UUID  `json:"id"`
	BaseID           uuid.UUID  `json:"baseId"`
	Op               string     `json:"op" enum:"take,restore,fork"`
	SnapshotID       *uuid.UUID `json:"snapshotId,omitempty"`
	State            string     `json:"state" enum:"queued,running,done,failed"`
	Phase            string     `json:"phase"`
	Percent          int        `json:"percent"`
	Error            string     `json:"error,omitempty"`
	SafetySnapshotID *uuid.UUID `json:"safetySnapshotId,omitempty" doc:"The snapshot taken before a restore, to undo it."`
	ResultBaseID     *uuid.UUID `json:"resultBaseId,omitempty" doc:"The new base of a fork."`
	CreatedAt        time.Time  `json:"createdAt"`
	FinishedAt       *time.Time `json:"finishedAt,omitempty"`
}

// Settings are the automatic snapshots of a base.
type SnapshotSettings struct {
	Daily     bool `json:"daily"`
	Retention int  `json:"retention" minimum:"1" maximum:"365" doc:"How many daily snapshots are kept."`
}

const runColumns = `id, base_id, op, snapshot_id, state, phase, percent, coalesce(error, ''),
	safety_snapshot_id, result_base_id, created_at, finished_at`

func scanRun(r pgx.Row) (SnapshotRun, error) {
	var run SnapshotRun
	err := r.Scan(&run.ID, &run.BaseID, &run.Op, &run.SnapshotID, &run.State, &run.Phase, &run.Percent, &run.Error,
		&run.SafetySnapshotID, &run.ResultBaseID, &run.CreatedAt, &run.FinishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return SnapshotRun{}, kernel.NotFound("run")
	}
	return run, err
}

// ------------------------------------------------------------------ access

type baseInfo struct {
	ID          uuid.UUID
	WorkspaceID uuid.UUID
	Name        string
}

// requireBase loads a live base and checks that the actor may manage its
// snapshots: owners and admins of the workspace.
func (s *Service) requireBase(ctx context.Context, actor auth.Actor, baseID uuid.UUID) (baseInfo, error) {
	var b baseInfo
	err := s.pool.QueryRow(ctx, `SELECT id, workspace_id, name FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL`, baseID).
		Scan(&b.ID, &b.WorkspaceID, &b.Name)
	if errors.Is(err, pgx.ErrNoRows) {
		return b, kernel.NotFound("base")
	}
	if err != nil {
		return b, fmt.Errorf("snapshots: read base: %w", err)
	}
	if _, err := s.authz.RequireIn(ctx, actor.UserID, b.WorkspaceID, b.ID, authz.ActionSnapshotsManage); err != nil {
		return b, err
	}
	return b, nil
}

func (s *Service) loadSnapshot(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id uuid.UUID) (SnapshotInfo, uuid.UUID, error) {
	var sn SnapshotInfo
	var ws uuid.UUID
	err := q.QueryRow(ctx, `
		SELECT s.id, s.base_id, s.workspace_id, s.name, s.kind, s.state, s.size_bytes, coalesce(s.error, ''),
		       s.created_by, coalesce(u.name, ''), s.created_at
		FROM deskdb.base_snapshots s LEFT JOIN deskdb.users u ON u.id = s.created_by WHERE s.id = $1`, id).
		Scan(&sn.ID, &sn.BaseID, &ws, &sn.Name, &sn.Kind, &sn.State, &sn.SizeBytes, &sn.Error, &sn.AuthorID, &sn.AuthorName, &sn.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return sn, ws, kernel.NotFound("snapshot")
	}
	return sn, ws, err
}

// requireSnapshot loads a snapshot and checks the actor may manage its base.
func (s *Service) requireSnapshot(ctx context.Context, actor auth.Actor, id uuid.UUID) (SnapshotInfo, baseInfo, error) {
	sn, _, err := s.loadSnapshot(ctx, s.pool, id)
	if err != nil {
		return sn, baseInfo{}, err
	}
	b, err := s.requireBase(ctx, actor, sn.BaseID)
	return sn, b, err
}

// ------------------------------------------------------------------ list

// List returns the snapshots of a base, newest first.
func (s *Service) List(ctx context.Context, actor auth.Actor, baseID uuid.UUID) ([]SnapshotInfo, error) {
	if _, err := s.requireBase(ctx, actor, baseID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT s.id, s.base_id, s.name, s.kind, s.state, s.size_bytes, coalesce(s.error, ''),
		       s.created_by, coalesce(u.name, ''), s.created_at
		FROM deskdb.base_snapshots s LEFT JOIN deskdb.users u ON u.id = s.created_by
		WHERE s.base_id = $1 ORDER BY s.created_at DESC, s.id DESC`, baseID)
	if err != nil {
		return nil, fmt.Errorf("snapshots: list: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (SnapshotInfo, error) {
		var sn SnapshotInfo
		return sn, r.Scan(&sn.ID, &sn.BaseID, &sn.Name, &sn.Kind, &sn.State, &sn.SizeBytes, &sn.Error, &sn.AuthorID, &sn.AuthorName, &sn.CreatedAt)
	})
}

// Runs returns the most recent runs of a base, newest first.
func (s *Service) Runs(ctx context.Context, actor auth.Actor, baseID uuid.UUID) ([]SnapshotRun, error) {
	if _, err := s.requireBase(ctx, actor, baseID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+runColumns+` FROM deskdb.snapshot_runs WHERE base_id = $1
		ORDER BY created_at DESC, id DESC LIMIT 20`, baseID)
	if err != nil {
		return nil, fmt.Errorf("snapshots: list runs: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (SnapshotRun, error) { return scanRun(r) })
}

// GetRun returns one run.
func (s *Service) GetRun(ctx context.Context, actor auth.Actor, id uuid.UUID) (SnapshotRun, error) {
	run, err := scanRun(s.pool.QueryRow(ctx, `SELECT `+runColumns+` FROM deskdb.snapshot_runs WHERE id = $1`, id))
	if err != nil {
		return run, err
	}
	if _, err := s.requireBase(ctx, actor, run.BaseID); err != nil {
		return SnapshotRun{}, err
	}
	return run, nil
}

// ------------------------------------------------------------------ settings

// GetSettings returns the automatic snapshot settings of a base.
func (s *Service) GetSettings(ctx context.Context, actor auth.Actor, baseID uuid.UUID) (SnapshotSettings, error) {
	if _, err := s.requireBase(ctx, actor, baseID); err != nil {
		return SnapshotSettings{}, err
	}
	st := SnapshotSettings{Retention: 7}
	err := s.pool.QueryRow(ctx, `SELECT daily, retention FROM deskdb.snapshot_settings WHERE base_id = $1`, baseID).Scan(&st.Daily, &st.Retention)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return st, err
	}
	return st, nil
}

// PutSettings stores them.
func (s *Service) PutSettings(ctx context.Context, actor auth.Actor, baseID uuid.UUID, st SnapshotSettings) (SnapshotSettings, error) {
	if _, err := s.requireBase(ctx, actor, baseID); err != nil {
		return st, err
	}
	if st.Retention < 1 || st.Retention > 365 {
		return st, kernel.Invalid("Keep between 1 and 365 daily snapshots.")
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO deskdb.snapshot_settings (base_id, daily, retention, updated_by) VALUES ($1, $2, $3, $4)
		ON CONFLICT (base_id) DO UPDATE SET daily = $2, retention = $3, updated_by = $4, updated_at = now()`,
		baseID, st.Daily, st.Retention, actor.UserID)
	return st, err
}

// ------------------------------------------------------------------ take

// activeRun reports whether the base has an unfinished run of the given ops.
func activeRun(ctx context.Context, tx pgx.Tx, baseID uuid.UUID, ops ...string) (bool, error) {
	var busy bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.snapshot_runs
		WHERE base_id = $1 AND op = ANY($2) AND state IN ('queued', 'running')
		  AND created_at > now() - interval '6 hours')`, baseID, ops).Scan(&busy)
	return busy, err
}

func (s *Service) newSnapshot(ctx context.Context, tx pgx.Tx, b baseInfo, name, kind string, author *uuid.UUID) (uuid.UUID, error) {
	id := kernel.NewID()
	_, err := tx.Exec(ctx, `
		INSERT INTO deskdb.base_snapshots (id, base_id, workspace_id, name, kind, storage_key, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, b.ID, b.WorkspaceID, name, kind, storageKey(b.WorkspaceID, id), author)
	return id, err
}

func newRun(ctx context.Context, tx pgx.Tx, b baseInfo, op string, snapshot *uuid.UUID, author *uuid.UUID) (uuid.UUID, error) {
	id := kernel.NewID()
	_, err := tx.Exec(ctx, `
		INSERT INTO deskdb.snapshot_runs (id, base_id, workspace_id, op, snapshot_id, created_by)
		VALUES ($1, $2, $3, $4, $5, $6)`, id, b.ID, b.WorkspaceID, op, snapshot, author)
	return id, err
}

// Take starts a snapshot of a base under a name. It returns the run to poll.
func (s *Service) Take(ctx context.Context, actor auth.Actor, baseID uuid.UUID, rawName string) (SnapshotRun, error) {
	name, err := naming.Clean(rawName)
	if err != nil {
		return SnapshotRun{}, err
	}
	b, err := s.requireBase(ctx, actor, baseID)
	if err != nil {
		return SnapshotRun{}, err
	}
	var runID uuid.UUID
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if busy, err := activeRun(ctx, tx, baseID, "restore"); err != nil {
			return err
		} else if busy {
			return kernel.Conflict("This base is being restored. Take the snapshot when the restore is done.")
		}
		snap, err := s.newSnapshot(ctx, tx, b, name, KindManual, &actor.UserID)
		if err != nil {
			return err
		}
		if runID, err = newRun(ctx, tx, b, "take", &snap, &actor.UserID); err != nil {
			return err
		}
		return s.enqueue(ctx, tx, s.takeJob, runID)
	})
	if err != nil {
		return SnapshotRun{}, err
	}
	return scanRun(s.pool.QueryRow(ctx, `SELECT `+runColumns+` FROM deskdb.snapshot_runs WHERE id = $1`, runID))
}

func (s *Service) enqueue(ctx context.Context, tx pgx.Tx, kind jobs.Kind[runArgs], runID uuid.UUID) error {
	jobID, err := kind.Enqueue(ctx, tx, runArgs{RunID: runID})
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE deskdb.snapshot_runs SET job_id = $2 WHERE id = $1`, runID, jobID)
	return err
}

func (s *Service) progress(ctx context.Context, runID uuid.UUID, phase string, percent int) {
	_, err := s.pool.Exec(ctx, `UPDATE deskdb.snapshot_runs
		SET state = 'running', phase = $2, percent = greatest(percent, $3), updated_at = now() WHERE id = $1`,
		runID, phase, min(percent, 100))
	if err != nil {
		s.log.Warn("snapshots: record progress", "run", runID, "err", err)
	}
}

func (s *Service) failRun(runID uuid.UUID, cause error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	msg := cause.Error()
	_, err := s.pool.Exec(ctx, `UPDATE deskdb.snapshot_runs SET state = 'failed', error = $2, finished_at = now(), updated_at = now() WHERE id = $1`, runID, msg)
	if err != nil {
		s.log.Warn("snapshots: record failure", "run", runID, "err", err)
	}
}

func (s *Service) finishRun(ctx context.Context, runID uuid.UUID) {
	_, err := s.pool.Exec(ctx, `UPDATE deskdb.snapshot_runs SET state = 'done', phase = 'Done', percent = 100,
		finished_at = now(), updated_at = now() WHERE id = $1`, runID)
	if err != nil {
		s.log.Warn("snapshots: finish run", "run", runID, "err", err)
	}
}

func (s *Service) loadRun(ctx context.Context, runID uuid.UUID) (SnapshotRun, uuid.UUID, uuid.UUID, *uuid.UUID, error) {
	var run SnapshotRun
	var ws uuid.UUID
	var author *uuid.UUID
	err := s.pool.QueryRow(ctx, `SELECT `+runColumns+`, workspace_id, created_by FROM deskdb.snapshot_runs WHERE id = $1`, runID).
		Scan(&run.ID, &run.BaseID, &run.Op, &run.SnapshotID, &run.State, &run.Phase, &run.Percent, &run.Error,
			&run.SafetySnapshotID, &run.ResultBaseID, &run.CreatedAt, &run.FinishedAt, &ws, &author)
	return run, ws, uuid.Nil, author, err
}

func (s *Service) tempDir() (string, error) {
	dir := filepath.Join(s.dataDir, "tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// runTake is the job of a manual snapshot.
func (s *Service) runTake(ctx context.Context, runID uuid.UUID) error {
	run, _, _, author, err := s.loadRun(ctx, runID)
	if err != nil {
		return jobs.Permanent(err)
	}
	if run.State == "done" || run.State == "failed" || run.SnapshotID == nil {
		return nil
	}
	s.progress(ctx, runID, "Reading the base", 5)
	if err := s.writeSnapshot(ctx, *run.SnapshotID, author, func(p int) { s.progress(ctx, runID, "Storing the snapshot", p) }); err != nil {
		s.failRun(runID, err)
		return jobs.Permanent(err)
	}
	s.finishRun(ctx, runID)
	return nil
}

// writeSnapshot writes the archive of a pending snapshot row and marks it ready.
func (s *Service) writeSnapshot(ctx context.Context, id uuid.UUID, actor *uuid.UUID, progress func(int)) (err error) {
	return s.writeSnapshotAt(ctx, id, actor, progress, nil)
}

// writeSnapshotAt is writeSnapshot that tells readPoint, when it is not nil,
// as soon as the archive's read point is fixed.
func (s *Service) writeSnapshotAt(ctx context.Context, id uuid.UUID, actor *uuid.UUID, progress func(int), readPoint func()) (err error) {
	sn, ws, err := s.loadSnapshot(ctx, s.pool, id)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			msg := err.Error()
			_, _ = s.pool.Exec(context.WithoutCancel(ctx), `UPDATE deskdb.base_snapshots SET state = 'failed', error = $2, finished_at = now() WHERE id = $1`, id, msg)
		}
	}()
	dir, err := s.tempDir()
	if err != nil {
		return fmt.Errorf("snapshots: temp dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "snapshot-*.tar.gz")
	if err != nil {
		return fmt.Errorf("snapshots: temp file: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	defer func() { _ = tmp.Close() }()

	scope := backup.OneBase(sn.BaseID)
	scope.ReadPoint = readPoint
	if _, err := s.engine().Backup(ctx, tmp, scope); err != nil {
		return fmt.Errorf("snapshots: write archive: %w", err)
	}
	progress(60)
	info, err := tmp.Stat()
	if err != nil {
		return err
	}
	if s.limits != nil {
		if err := s.limits.CheckAttachment(ctx, ws, info.Size()); err != nil {
			return err
		}
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := s.files.PutBlob(ctx, storageKey(ws, id), "application/gzip", tmp, info.Size()); err != nil {
		return fmt.Errorf("snapshots: store archive: %w", err)
	}
	progress(90)
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE deskdb.base_snapshots SET state = 'ready', size_bytes = $2, error = NULL, finished_at = now() WHERE id = $1`,
			id, info.Size()); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &ws, ActorID: actor, Action: audit.SnapshotTake, ObjectType: "base", ObjectID: sn.BaseID.String(),
			Details: map[string]any{"snapshotId": id, "name": sn.Name, "kind": sn.Kind, "bytes": info.Size()},
		})
	})
}

// ------------------------------------------------------------------ delete

// Delete removes a snapshot and its stored archive.
func (s *Service) Delete(ctx context.Context, actor auth.Actor, id uuid.UUID) error {
	sn, b, err := s.requireSnapshot(ctx, actor, id)
	if err != nil {
		return err
	}
	return s.deleteSnapshot(ctx, sn, b.WorkspaceID, &actor.UserID, "requested")
}

func (s *Service) deleteSnapshot(ctx context.Context, sn SnapshotInfo, ws uuid.UUID, actor *uuid.UUID, reason string) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var busy bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM deskdb.snapshot_runs
			WHERE snapshot_id = $1 AND state IN ('queued', 'running') AND created_at > now() - interval '6 hours')`, sn.ID).Scan(&busy); err != nil {
			return err
		}
		if busy {
			return kernel.Conflict("This snapshot is in use right now. Delete it when the job is done.")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.base_snapshots WHERE id = $1`, sn.ID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &ws, ActorID: actor, Action: audit.SnapshotDelete, ObjectType: "base", ObjectID: sn.BaseID.String(),
			Details: map[string]any{"snapshotId": sn.ID, "name": sn.Name, "reason": reason},
		})
	})
	if err != nil {
		return err
	}
	if err := s.files.DeleteBlob(ctx, storageKey(ws, sn.ID)); err != nil {
		s.log.Warn("snapshots: remove stored archive", "snapshot", sn.ID, "err", err)
	}
	return nil
}

// PurgeBase is the bases purge hook: the snapshots of a purged base go with it.
// The archives are removed before the base is; the rows follow with the base.
func (s *Service) PurgeBase(ctx context.Context, tx pgx.Tx, baseID uuid.UUID) error {
	rows, err := tx.Query(ctx, `SELECT storage_key FROM deskdb.base_snapshots WHERE base_id = $1`, baseID)
	if err != nil {
		return fmt.Errorf("snapshots: list for purge: %w", err)
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, k := range keys {
		if err := s.files.DeleteBlob(ctx, k); err != nil {
			s.log.Warn("snapshots: remove stored archive", "key", k, "err", err)
		}
	}
	return nil
}

// ------------------------------------------------------------------ daily

// RunDaily takes the daily snapshots that bases ask for and prunes old ones.
func (s *Service) RunDaily(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `
		SELECT b.id, b.workspace_id, b.name, st.retention
		FROM deskdb.snapshot_settings st JOIN deskdb.bases b ON b.id = st.base_id
		WHERE st.daily AND b.deleted_at IS NULL`)
	if err != nil {
		return err
	}
	type item struct {
		b         baseInfo
		retention int
	}
	items, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (item, error) {
		var it item
		return it, r.Scan(&it.b.ID, &it.b.WorkspaceID, &it.b.Name, &it.retention)
	})
	if err != nil {
		return err
	}
	// One base's failure is that base's: it is logged and audited, and the
	// job still succeeds, so that a retry does not snapshot every other base
	// again. A base that already has today's daily snapshot is skipped, which
	// also makes a retry of the job after a crash harmless.
	for _, it := range items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		id, err := s.dailyOne(ctx, it.b, it.retention)
		if err != nil {
			s.log.Error("snapshots: daily snapshot failed", "base", it.b.ID, "err", err)
			s.dailyFailed(ctx, it.b, id, err)
		}
	}
	return nil
}

// dailyFailed records a failed daily snapshot in the audit log of the base's
// workspace, where its owners and admins see it.
func (s *Service) dailyFailed(ctx context.Context, b baseInfo, id uuid.UUID, cause error) {
	ctx = context.WithoutCancel(ctx)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		details := map[string]any{"error": cause.Error()}
		if id != uuid.Nil {
			details["snapshotId"] = id
		}
		return audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &b.WorkspaceID, Action: audit.SnapshotDailyFailed, ObjectType: "base", ObjectID: b.ID.String(),
			Details: details,
		})
	})
	if err != nil {
		s.log.Error("snapshots: could not record a failed daily snapshot", "base", b.ID, "err", err)
	}
}

// dailyOne takes the daily snapshot of one base, unless it has one from today,
// and applies the retention. It returns the id of the snapshot it started.
func (s *Service) dailyOne(ctx context.Context, b baseInfo, retention int) (uuid.UUID, error) {
	var done bool
	if err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.base_snapshots
		WHERE base_id = $1 AND kind = 'daily' AND state = 'ready'
		  AND created_at >= date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')`,
		b.ID).Scan(&done); err != nil {
		return uuid.Nil, err
	}
	if done {
		return uuid.Nil, nil
	}
	var id uuid.UUID
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		id, err = s.newSnapshot(ctx, tx, b, "Daily "+time.Now().UTC().Format("2006-01-02"), KindDaily, nil)
		return err
	})
	if err != nil {
		return uuid.Nil, err
	}
	// Failed daily snapshots are kept only until the next attempt, so that
	// the latest error stays visible without the list filling up.
	if _, err := s.pool.Exec(ctx, `DELETE FROM deskdb.base_snapshots
		WHERE base_id = $1 AND kind = 'daily' AND state = 'failed' AND id <> $2`, b.ID, id); err != nil {
		s.log.Warn("snapshots: remove failed daily snapshots", "base", b.ID, "err", err)
	}
	if err := s.writeSnapshot(ctx, id, nil, func(int) {}); err != nil {
		return id, err
	}
	// The retention counts ready snapshots only, so failed attempts never
	// push good ones out.
	rows, err := s.pool.Query(ctx, `
		SELECT id FROM deskdb.base_snapshots WHERE base_id = $1 AND kind = 'daily' AND state = 'ready'
		ORDER BY created_at DESC, id DESC OFFSET $2`, b.ID, retention)
	if err != nil {
		s.log.Warn("snapshots: retention", "base", b.ID, "err", err)
		return id, nil
	}
	old, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		s.log.Warn("snapshots: retention", "base", b.ID, "err", err)
		return id, nil
	}
	for _, oid := range old {
		sn, ws, err := s.loadSnapshot(ctx, s.pool, oid)
		if err != nil {
			continue
		}
		if err := s.deleteSnapshot(ctx, sn, ws, nil, "retention"); err != nil {
			s.log.Warn("snapshots: retention", "snapshot", oid, "err", err)
		}
	}
	return id, nil
}

// ------------------------------------------------------------------ events

func announce(ctx context.Context, tx pgx.Tx, ws, base uuid.UUID) error {
	for _, ev := range []outbox.Event{
		{WorkspaceID: ws, Topic: outbox.TopicBase, Key: base, Name: outbox.EventBaseChanged},
		{WorkspaceID: ws, Topic: outbox.TopicBase, Key: base, Name: outbox.EventPermissionsChanged},
		{WorkspaceID: ws, Topic: outbox.TopicWorkspace, Key: ws, Name: outbox.EventWorkspaceChanged},
	} {
		if err := outbox.Add(ctx, tx, ev); err != nil {
			return err
		}
	}
	return nil
}
