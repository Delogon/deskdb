package snapshots

import (
	"context"
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/naming"
	"github.com/Delogon/deskdb/internal/outbox"
)

// Restore starts the restore of a base from a snapshot. It returns the run to
// poll. A snapshot of the current state is taken first, as the first step of
// the job, so that the restore can be undone.
func (s *Service) Restore(ctx context.Context, actor auth.Actor, snapshotID uuid.UUID) (SnapshotRun, error) {
	sn, b, err := s.requireSnapshot(ctx, actor, snapshotID)
	if err != nil {
		return SnapshotRun{}, err
	}
	if sn.State != "ready" {
		return SnapshotRun{}, kernel.Invalid("This snapshot is not ready to be restored.")
	}
	var runID uuid.UUID
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if busy, err := activeRun(ctx, tx, b.ID, "restore", "take"); err != nil {
			return err
		} else if busy {
			return kernel.Conflict("Another snapshot job of this base is still running. Try again when it is done.")
		}
		if runID, err = newRun(ctx, tx, b, "restore", &snapshotID, &actor.UserID); err != nil {
			return err
		}
		return s.enqueue(ctx, tx, s.restoreJob, runID)
	})
	if err != nil {
		return SnapshotRun{}, err
	}
	return scanRun(s.pool.QueryRow(ctx, `SELECT `+runColumns+` FROM deskdb.snapshot_runs WHERE id = $1`, runID))
}

// download copies a stored archive to a temporary file.
func (s *Service) download(ctx context.Context, key string) (*os.File, error) {
	dir, err := s.tempDir()
	if err != nil {
		return nil, err
	}
	r, err := s.files.OpenBlob(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("snapshots: the stored archive cannot be read: %w", err)
	}
	defer func() { _ = r.Close() }()
	f, err := os.CreateTemp(dir, "restore-*.tar.gz")
	if err != nil {
		return nil, err
	}
	if _, err := io.Copy(f, r); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return nil, fmt.Errorf("snapshots: read the stored archive: %w", err)
	}
	return f, nil
}

// throttle reports progress at most once a second.
func (s *Service) throttled(ctx context.Context, runID uuid.UUID, phase string, from, to int) func(done, total int64) {
	var last atomic.Int64
	return func(done, total int64) {
		now := time.Now().UnixMilli()
		if total <= 0 || now-last.Load() < 1000 {
			return
		}
		last.Store(now)
		s.progress(ctx, runID, phase, from+int(int64(to-from)*done/total))
	}
}

func (s *Service) runRestore(ctx context.Context, runID uuid.UUID) (err error) {
	run, ws, _, author, err := s.loadRun(ctx, runID)
	if err != nil {
		return jobs.Permanent(err)
	}
	if run.State == "done" || run.State == "failed" || run.SnapshotID == nil {
		return nil
	}
	defer func() {
		if err != nil {
			s.failRun(runID, err)
			err = jobs.Permanent(err)
		}
	}()
	sn, _, err := s.loadSnapshot(ctx, s.pool, *run.SnapshotID)
	if err != nil {
		return err
	}
	var baseName string
	if err := s.pool.QueryRow(ctx, `SELECT name FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL`, run.BaseID).Scan(&baseName); err != nil {
		return kernel.NotFound("base")
	}
	b := baseInfo{ID: run.BaseID, WorkspaceID: ws, Name: baseName}

	// 1. The safety snapshot, so that the restore can be undone.
	s.progress(ctx, runID, "Saving the current state", 2)
	var safety uuid.UUID
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var e error
		safety, e = s.newSnapshot(ctx, tx, b, "Before restoring “"+sn.Name+"”", KindPreRestore, author)
		return e
	})
	if err != nil {
		return err
	}
	if err := s.writeSnapshot(ctx, safety, author, func(p int) { s.progress(ctx, runID, "Saving the current state", p/6) }); err != nil {
		return fmt.Errorf("the current state could not be saved first, so nothing was restored: %w", err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE deskdb.snapshot_runs SET safety_snapshot_id = $2 WHERE id = $1`, runID, safety); err != nil {
		return err
	}

	f, err := s.download(ctx, storageKey(ws, sn.ID))
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()); _ = f.Close() }()

	e := s.engine()
	opts := backup.RestoreOptions{Replace: true, Actor: author}
	plan, err := e.Preflight(ctx, f, opts)
	if err != nil {
		return err
	}

	// 2. Block edits and restore in one transaction.
	s.progress(ctx, runID, "Restoring", 18)
	if _, err := s.pool.Exec(ctx, `UPDATE deskdb.bases SET restore_started_at = now() WHERE id = $1`, b.ID); err != nil {
		return err
	}
	defer func() {
		_, cerr := s.pool.Exec(context.WithoutCancel(ctx), `UPDATE deskdb.bases SET restore_started_at = NULL WHERE id = $1`, b.ID)
		if cerr != nil {
			s.log.Error("snapshots: could not lift the edit block", "base", b.ID, "err", cerr)
		}
	}()
	opts.Plan = plan
	opts.Progress = s.throttled(ctx, runID, "Restoring", 20, 95)
	opts.PostLoad = func(ctx context.Context, tx pgx.Tx, info backup.LoadInfo) error {
		return s.afterRestore(ctx, tx, b, sn, safety, author, info)
	}
	if _, err := e.Restore(ctx, f, opts); err != nil {
		return err
	}
	s.finishRun(ctx, runID)
	return nil
}

// afterRestore runs in the restore transaction: the history of every record
// notes the restore, the edit block is lifted, clients are told to reload and
// the audit event is written.
//
// M7 review C5: tables that keep no history per record get no entry: a
// summary, and a time series with HistoryPerRecord off. Nor does a large
// table (storage.large_rows records or more), where one entry per record
// would write millions of rows in this transaction; the audit event names
// those tables, and the restore is the base's.
func (s *Service) afterRestore(ctx context.Context, tx pgx.Tx, b baseInfo, sn SnapshotInfo, safety uuid.UUID, author *uuid.UUID, info backup.LoadInfo) error {
	rows, err := tx.Query(ctx, `SELECT id, physical_name, storage_kind, history_per_record FROM deskdb.tables WHERE base_id = $1 AND deleted_at IS NULL`, b.ID)
	if err != nil {
		return err
	}
	type tbl struct {
		id             uuid.UUID
		physical, kind string
		perRecord      bool
	}
	tbls, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (tbl, error) {
		var t tbl
		return t, r.Scan(&t.id, &t.physical, &t.kind, &t.perRecord)
	})
	if err != nil {
		return err
	}
	large := s.largeRowsOf(ctx)
	noted := []uuid.UUID{}
	for _, t := range tbls {
		if !historyNotesRestore(t.kind, t.perRecord) {
			continue
		}
		table := pgx.Identifier{info.Schema, t.physical}.Sanitize()
		var n int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM (SELECT 1 FROM `+table+` LIMIT $1) x`, large).Scan(&n); err != nil {
			return fmt.Errorf("snapshots: count the records of a table: %w", err)
		}
		if n >= large {
			noted = append(noted, t.id)
			continue
		}
		// M7-D03: the entries go into the history's partition of now.
		err := history.For(s.pool).Write(ctx, tx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO deskdb.record_history (workspace_id, table_id, record_id, action, source, actor_id, changes)
				SELECT $1, $2, id, 'restore', 'web', $3, '[]'::jsonb FROM `+table,
				b.WorkspaceID, t.id, author)
			return err
		})
		if err != nil {
			return fmt.Errorf("snapshots: note the restore in the history: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE deskdb.bases SET restore_started_at = NULL, updated_at = now() WHERE id = $1`, b.ID); err != nil {
		return err
	}
	if err := announce(ctx, tx, b.WorkspaceID, b.ID); err != nil {
		return err
	}
	for _, t := range tbls {
		for _, name := range []string{outbox.EventSchemaChanged, outbox.EventViewsChanged} {
			if err := outbox.Add(ctx, tx, outbox.Event{WorkspaceID: b.WorkspaceID, Topic: outbox.TopicTable, Key: t.id, Name: name}); err != nil {
				return err
			}
		}
	}
	return audit.Record(ctx, tx, audit.Entry{
		WorkspaceID: &b.WorkspaceID, ActorID: author, Action: audit.SnapshotRestore, ObjectType: "base", ObjectID: b.ID.String(),
		Details: map[string]any{"snapshotId": sn.ID, "name": sn.Name, "safetySnapshotId": safety,
			"droppedShareLinks":               info.Dropped["view_links"] + info.Dropped["form_links"],
			"largeTablesWithoutRecordHistory": noted},
	})
}

// historyNotesRestore reports whether a table of the given storage kind keeps
// a history per record, and so notes a restore in it.
func historyNotesRestore(kind string, perRecord bool) bool {
	switch kind {
	case "summary":
		return false
	case "time_series":
		return perRecord
	}
	return true
}

// SetLargeRows replaces Options.LargeRows.
func (s *Service) SetLargeRows(f func(ctx context.Context) int64) { s.largeRows = f }

// largeRowsOf is storage.large_rows, or the standard profile's value when the
// service was built without it.
func (s *Service) largeRowsOf(ctx context.Context) int64 {
	if s.largeRows != nil {
		if n := s.largeRows(ctx); n > 0 {
			return n
		}
	}
	return kernel.LargeRowsStandard
}

// ---------------------------------------------------------------------- fork

// Fork starts the creation of a new base from a snapshot, in the same or
// another workspace the actor may create bases in.
func (s *Service) Fork(ctx context.Context, actor auth.Actor, snapshotID, workspaceID uuid.UUID, rawName string) (SnapshotRun, error) {
	sn, b, err := s.requireSnapshot(ctx, actor, snapshotID)
	if err != nil {
		return SnapshotRun{}, err
	}
	if sn.State != "ready" {
		return SnapshotRun{}, kernel.Invalid("This snapshot is not ready to be forked.")
	}
	name := rawName
	if name == "" {
		name = sn.Name
	}
	if name, err = naming.Clean(name); err != nil {
		return SnapshotRun{}, err
	}
	if workspaceID == uuid.Nil {
		workspaceID = b.WorkspaceID
	}
	if err := s.authz.Check(ctx, actor.UserID, workspaceID, authz.ActionSchemaEdit); err != nil {
		return SnapshotRun{}, err
	}
	var runID uuid.UUID
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if runID, err = newRun(ctx, tx, b, "fork", &snapshotID, &actor.UserID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.snapshot_runs SET target_workspace_id = $2, new_name = $3 WHERE id = $1`, runID, workspaceID, name); err != nil {
			return err
		}
		return s.enqueue(ctx, tx, s.forkJob, runID)
	})
	if err != nil {
		return SnapshotRun{}, err
	}
	return scanRun(s.pool.QueryRow(ctx, `SELECT `+runColumns+` FROM deskdb.snapshot_runs WHERE id = $1`, runID))
}
