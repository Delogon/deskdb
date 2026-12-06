package advisor

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/kernel"
)

// shapeKeep is how long a shape that nobody used again stays.
const shapeKeep = 90 * 24 * time.Hour

// Maintain is the hourly job: it finishes what a crash left, looks at which
// indexes are used, drops the system-made ones that nobody used for 30 days,
// forgets old shapes and, when automatic indexes are on, builds one proposed
// index.
func (s *Service) Maintain(ctx context.Context) error {
	if err := s.Flush(ctx); err != nil {
		s.log.Warn("advisor: flush shapes", "err", err)
	}
	if err := s.Recover(ctx); err != nil {
		s.log.Warn("advisor: recover", "err", err)
	}
	if err := s.RefreshUsage(ctx); err != nil {
		s.log.Warn("advisor: usage", "err", err)
	}
	if _, err := s.DropUnused(ctx); err != nil {
		s.log.Warn("advisor: drop unused", "err", err)
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM deskdb.query_shapes WHERE last_seen < now() - $1::interval`, shapeKeep.String()); err != nil {
		s.log.Warn("advisor: forget old shapes", "err", err)
	}
	_, err := s.RunAuto(ctx)
	return err
}

// RefreshUsage reads PostgreSQL's scan counters of the managed indexes: an
// index whose counter grew was used now; the size is refreshed too.
func (s *Service) RefreshUsage(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE deskdb.managed_indexes m SET
		  last_used_at = CASE WHEN st.idx_scan > m.scans THEN now() ELSE m.last_used_at END,
		  scans = st.idx_scan,
		  bytes = pg_relation_size(st.indexrelid)
		FROM pg_stat_user_indexes st
		WHERE m.state = 'ready' AND st.schemaname = m.schema_name AND st.indexrelname = m.index_name`)
	return err
}

// DropUnused drops the B-tree indexes DeskDB made by itself that nobody used
// for UnusedAfter. It reports how many.
func (s *Service) DropUnused(ctx context.Context) (int, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+indexColumns+` FROM deskdb.managed_indexes
		WHERE state = 'ready' AND kind = 'btree' AND created_by IS NULL
		  AND coalesce(last_used_at, ready_at, created_at) < $1`, s.now().Add(-UnusedAfter))
	if err != nil {
		return 0, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Index, error) { return scanIndex(r) })
	if err != nil {
		return 0, err
	}
	n := 0
	for _, x := range list {
		if err := s.DropBy(ctx, x.ID, nil, "unused for 30 days"); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// RunAuto builds one proposed index when automatic indexes are on and nothing
// else heavy runs: the quiet moment. It reports whether it queued a build.
func (s *Service) RunAuto(ctx context.Context) (bool, error) {
	if s.heavy != nil {
		open, err := s.heavy.Open(ctx, nil)
		if err != nil || len(open) > 0 {
			return false, err
		}
	}
	var building bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.managed_indexes WHERE state IN ('building', 'dropping'))`).Scan(&building); err != nil || building {
		return false, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT table_id FROM deskdb.query_shapes GROUP BY table_id ORDER BY max(last_seen) DESC LIMIT 100`)
	if err != nil {
		return false, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return false, err
	}
	for _, id := range ids {
		t, err := s.tables.Load(ctx, id)
		if err != nil {
			if kernel.AsNotFound(err) {
				continue
			}
			return false, err
		}
		on, err := s.autoIndexOn(ctx, t.BaseID)
		if err != nil {
			return false, err
		}
		if !on {
			continue
		}
		snap, err := s.snapshot(ctx, t)
		if err != nil {
			continue
		}
		snap.Table = t
		fs, err := s.findings(ctx, snap)
		if err != nil {
			continue
		}
		for _, f := range fs {
			if f.Kind != FindingMissing || f.Action == nil || !f.Action.Auto {
				continue
			}
			c, ok := s.pick(ctx, t, f.FieldIDs)
			if !ok {
				continue
			}
			if _, err := s.Ensure(ctx, c.spec(t, reasonFor(c, t), nil)); err != nil {
				s.log.Info("advisor: automatic index not built", "table", t.ID, "err", err)
				continue
			}
			return true, nil
		}
	}
	return false, nil
}
