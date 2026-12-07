package advisor

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/partition"
	"github.com/Delogon/deskdb/internal/tables"
)

// estimateBytes is a rough size of a B-tree index over the columns, from the
// planner's row count and average widths.
func (s *Service) estimateBytes(ctx context.Context, t tables.Table, columns []string, withID bool) int64 {
	rows, err := partition.RowEstimate(ctx, s.pool, t.SchemaName, t.PhysicalName)
	if err != nil || rows == 0 {
		return 0
	}
	var width int64
	if err := s.pool.QueryRow(ctx, `
		SELECT coalesce(sum(avg_width), 0)::bigint FROM pg_stats WHERE schemaname = $1 AND tablename = $2 AND attname = ANY($3)`,
		t.SchemaName, t.PhysicalName, columns).Scan(&width); err != nil {
		return 0
	}
	width = max(width, int64(4*len(columns)))
	if withID {
		width += 16
	}
	// An index tuple has a header of 8 bytes and an item pointer of 4;
	// pages are filled to 90%.
	return rows * (width + 12) * 10 / 9
}

// runBuild is the queue job of one build: it takes its turn in the heavy lane.
func (s *Service) runBuild(ctx context.Context, id uuid.UUID) error {
	x, err := s.Get(ctx, id)
	if errors.Is(err, errNotFound) || (err == nil && (x.State == StateReady || x.State == StateDropping)) {
		return nil // dropped, or built by an earlier attempt
	}
	if err != nil {
		return err
	}
	if s.heavy == nil {
		return jobs.Permanent(errors.New("advisor: no heavy lane"))
	}
	if _, err := s.pool.Exec(ctx, `UPDATE deskdb.managed_indexes SET state = 'building', error = NULL WHERE id = $1 AND state <> 'dropping'`, id); err != nil {
		return err
	}
	err = s.heavy.Heavy(ctx, jobs.HeavyJob{
		Kind: jobs.HeavyIndexBuild, BaseID: &x.BaseID, TableID: &x.TableID,
		Need: max(2*x.EstimatedBytes, 1<<20),
		Run:  func(ctx context.Context, p jobs.Progress) error { return s.buildIndex(ctx, p, x) },
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, jobs.ErrCancelled):
		s.markFailed(x.ID, "The build was cancelled.")
		return nil
	case errors.Is(err, jobs.ErrDiskGuard):
		// Stays building: the queue tries again later.
		s.noteError(x.ID, err.Error())
		return err
	case ctx.Err() != nil:
		return err // shutdown: the job is claimed again
	default:
		s.markFailed(x.ID, err.Error())
		return err
	}
}

func (s *Service) markFailed(id uuid.UUID, msg string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := s.pool.Exec(ctx, `UPDATE deskdb.managed_indexes SET state = 'failed', error = $2 WHERE id = $1 AND state = 'building'`, id, msg); err != nil {
		s.log.Warn("advisor: record a failed build", "index", id, "err", err)
	}
}

func (s *Service) noteError(id uuid.UUID, msg string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = s.pool.Exec(ctx, `UPDATE deskdb.managed_indexes SET error = $2 WHERE id = $1`, id, msg)
}

// buildIndex runs CREATE INDEX CONCURRENTLY on a dedicated connection that
// acts as the owner of the base tables, and leaves nothing invalid behind.
func (s *Service) buildIndex(ctx context.Context, p jobs.Progress, x Index) error {
	p.Set(0, 1, "building")
	if err := p.Checkpoint(ctx); err != nil {
		return err
	}
	if t, err := s.tables.Load(ctx, x.TableID); err == nil && t.IsTimeSeries() { // M7-D07
		return s.buildPartitioned(ctx, p, x, t)
	}
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer releaseClean(conn)
	if _, err := conn.Exec(ctx, `SELECT set_config('role', CASE WHEN to_regrole($1) IS NOT NULL AND pg_has_role(current_user, $1, 'MEMBER') THEN $1 ELSE current_user END, false)`, db.RoleBases); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, `SELECT set_config('statement_timeout', '0', false), set_config('lock_timeout', '0', false)`); err != nil {
		return err
	}
	if x.Kind == KindVector && s.vecMemMB > 0 {
		// A vector graph build stays within maintenance_work_mem (M7-D12).
		if _, err := conn.Exec(ctx, `SELECT set_config('maintenance_work_mem', $1, false)`, fmt.Sprintf("%dMB", s.vecMemMB)); err != nil {
			return err
		}
	}

	state, err := indexState(ctx, conn, x.schema, x.Name)
	if err != nil {
		return err
	}
	if state == "invalid" {
		if err := dropIndex(ctx, conn, x.schema, x.Name); err != nil {
			return err
		}
		state = ""
	}
	if state == "" {
		if _, err := conn.Exec(ctx, x.definition); err != nil {
			s.dropInvalidLater(x)
			return fmt.Errorf("advisor: build index: %w", err)
		}
		if state, err = indexState(ctx, conn, x.schema, x.Name); err != nil {
			return err
		}
		if state != "valid" {
			s.dropInvalidLater(x)
			return errors.New("advisor: the index is not valid after the build")
		}
	}
	var size int64
	if err := conn.QueryRow(ctx, `SELECT pg_relation_size(to_regclass($1))`, sqlbuilder.New().QualIdent(x.schema, x.Name).Text()).Scan(&size); err != nil {
		return err
	}
	p.Set(1, 1, "done")
	return s.markReady(ctx, x, size)
}

// markReady records a built index and its audit event. It runs even when the
// job's context has ended, so that a finished build is not forgotten.
func (s *Service) markReady(ctx context.Context, x Index, size int64) error {
	ctx = context.WithoutCancel(ctx)
	var keep bool
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE deskdb.managed_indexes SET state = 'ready', bytes = $2, ready_at = now(), last_used_at = now(), scans = 0, error = NULL
			WHERE id = $1 AND state = 'building'`, x.ID, size)
		if err != nil {
			return err
		}
		if keep = tag.RowsAffected() == 1; !keep {
			return nil
		}
		var ws uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT workspace_id FROM deskdb.bases WHERE id = $1`, x.BaseID).Scan(&ws); err != nil {
			return err
		}
		return record(ctx, tx, audit.IndexManagedCreated, ws, x.CreatedBy, "table", x.TableID, map[string]any{
			"index": x.Name, "kind": x.Kind, "fieldIds": x.FieldIDs, "reason": x.Reason, "bytes": size, "by": byWho(x.CreatedBy),
		})
	})
	if err == nil && !keep {
		// Dropped while it was built: nobody lists it, so nobody may keep it.
		err = s.dropNow(ctx, x.schema, x.Name)
	}
	return err
}

// indexState is "" when there is no such index, "valid" or "invalid".
func indexState(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, schema, name string) (string, error) {
	var valid bool
	err := q.QueryRow(ctx, `
		SELECT i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relname = $2`, schema, name).Scan(&valid)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "", nil
	case err != nil:
		return "", err
	case valid:
		return "valid", nil
	}
	return "invalid", nil
}

func dropIndex(ctx context.Context, q interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, schema, name string) error {
	_, err := q.Exec(ctx, "DROP INDEX CONCURRENTLY IF EXISTS "+sqlbuilder.New().QualIdent(schema, name).Text())
	return err
}

// dropNow drops an index on a connection of its own.
func (s *Service) dropNow(ctx context.Context, schema, name string) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	_, err = conn.Exec(ctx, "DROP INDEX CONCURRENTLY IF EXISTS "+sqlbuilder.New().QualIdent(schema, name).Text())
	return err
}

// dropInvalidLater removes the invalid index that a failed or cancelled build
// leaves, once the building connection is free.
func (s *Service) dropInvalidLater(x Index) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		time.Sleep(200 * time.Millisecond)
		conn, err := s.pool.Acquire(ctx)
		if err != nil {
			return
		}
		defer conn.Release()
		if st, err := indexState(ctx, conn, x.schema, x.Name); err == nil && st == "invalid" {
			if err := dropIndex(ctx, conn, x.schema, x.Name); err != nil {
				s.log.Warn("advisor: drop an invalid index", "index", x.Name, "err", err)
			}
		}
	}()
}

// releaseClean gives a connection back after undoing what the build set. A
// connection that cannot be reset is closed rather than pooled.
func releaseClean(conn *pgxpool.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if conn.Conn().IsClosed() {
		conn.Release()
		return
	}
	if _, err := conn.Exec(ctx, `RESET ROLE; RESET statement_timeout; RESET lock_timeout; RESET maintenance_work_mem`); err != nil {
		_ = conn.Hijack().Close(ctx)
		return
	}
	conn.Release()
}

// Recover looks at the indexes that were being built, failed or dropped when
// the process ended: it drops what is invalid, adopts what is valid, finishes
// drops and queues the builds that lost their job. The app calls it at start
// and the hourly job calls it again.
func (s *Service) Recover(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `SELECT `+indexColumns+` FROM deskdb.managed_indexes WHERE state IN ('building', 'failed', 'dropping') ORDER BY created_at`)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Index, error) { return scanIndex(r) })
	if err != nil {
		return err
	}
	var first error
	keep := func(err error) {
		if err != nil && first == nil {
			first = err
		}
	}
	for _, x := range list {
		if x.State == StateDropping {
			keep(s.finishDrop(ctx, x, nil, "finished after a restart"))
			continue
		}
		st, err := indexState(ctx, s.pool, x.schema, x.Name)
		if err != nil {
			keep(err)
			continue
		}
		if st == "invalid" && !s.buildRunning(ctx, x) {
			keep(s.dropNow(ctx, x.schema, x.Name))
			st = ""
		}
		switch {
		case x.State == StateBuilding && st == "valid":
			var size int64
			_ = s.pool.QueryRow(ctx, `SELECT pg_relation_size(to_regclass($1))`, sqlbuilder.New().QualIdent(x.schema, x.Name).Text()).Scan(&size)
			keep(s.markReady(ctx, x, size))
		case x.State == StateBuilding && !s.buildQueued(ctx, x.ID) && !s.buildRunning(ctx, x):
			_, err := s.build.Enqueue(ctx, s.pool, buildArgs{IndexID: x.ID})
			keep(err)
		}
	}
	return first
}

// buildQueued: a queue job for this index waits or will be retried.
func (s *Service) buildQueued(ctx context.Context, id uuid.UUID) bool {
	var ok bool
	_ = s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.jobs WHERE kind = $1 AND state IN ('queued', 'running', 'failed') AND payload->>'indexId' = $2)`,
		KindBuild, id.String()).Scan(&ok)
	return ok
}

// buildRunning: the heavy lane holds a build of this index's table.
func (s *Service) buildRunning(ctx context.Context, x Index) bool {
	var ok bool
	_ = s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.heavy_jobs WHERE kind = 'index.build' AND table_id = $1 AND state IN ('queued', 'running'))`,
		x.TableID).Scan(&ok)
	return ok
}
