package embeddings

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/kernel"
)

// checkArgs narrows a check to a table or a base; empty checks every field.
type checkArgs struct {
	TableID *uuid.UUID `json:"tableId,omitempty"`
	BaseID  *uuid.UUID `json:"baseId,omitempty"`
}

// runCheck looks at embedding fields and settles what no event settles:
//
//   - a field that was deleted, converted to another type, or is personal
//     data while its workspace does not let personal values go to the AI
//     provider loses its vectors;
//   - a field whose side table or pgvector is gone pauses (reason
//     extension), and goes on by itself when both are back;
//   - a field paused by the budget goes on when a new month began;
//   - a backfill that lost its job (a crash, a restored base) is queued again;
//   - a ready field with more vectors than embeddings.exact_rows gets its
//     HNSW index;
//   - a side table that no field owns any more (its table was purged) is
//     dropped.
func (s *Service) runCheck(ctx context.Context, a checkArgs) error {
	q := `SELECT ` + rowColumns + ` FROM deskdb.embedding_fields`
	var args []any
	switch {
	case a.TableID != nil:
		q += ` WHERE table_id = $1`
		args = append(args, *a.TableID)
	case a.BaseID != nil:
		q += ` WHERE base_id = $1`
		args = append(args, *a.BaseID)
	}
	rows, err := collectRows(s.pool.Query(ctx, q+` ORDER BY table_id, field_id, generation`, args...))
	if err != nil {
		return err
	}
	var first error
	for _, r := range rows {
		if err := s.checkRow(ctx, r); err != nil && !errors.Is(err, errStop) && first == nil {
			first = err
		}
	}
	if a.TableID == nil && a.BaseID == nil {
		if err := s.dropOrphans(ctx); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (s *Service) checkRow(ctx context.Context, r row) error {
	t, err := s.tables.Load(ctx, r.TableID)
	if kernel.AsNotFound(err) || errors.Is(err, pgx.ErrNoRows) {
		return nil // trashed: kept until the table is purged or restored
	}
	if err != nil {
		return err
	}
	f, ok := t.Field(r.FieldID)
	if !ok || !Embeddable(f) {
		reason := "field deleted"
		if ok {
			reason = "field type changed"
		}
		return s.drop(ctx, r, nil, reason)
	}
	personal, allowed, err := s.personalState(ctx, t, f)
	if err != nil {
		return err
	}
	if personal && !allowed {
		return s.drop(ctx, r, nil, "personal data")
	}
	exists, err := sideExists(ctx, s.pool, t.SchemaName, r.SideTable)
	if err != nil {
		return err
	}
	if !s.ready() || !exists {
		if r.PausedReason != ReasonExtension && r.State != StateFailed {
			return s.pause(ctx, r, ReasonExtension, "pgvector or the vectors of this field are missing.")
		}
		return nil
	}
	paused := r.State == StatePaused || (r.State == StateReplacing && r.PausedReason != "")
	switch {
	case paused && r.PausedReason == ReasonExtension:
		return s.resume(ctx, r)
	case paused && r.PausedReason == ReasonBudget && r.PausedAt != nil && monthOf(*r.PausedAt) != monthOf(s.now()):
		return s.resume(ctx, r)
	case active(r) && !s.backfillWaiting(ctx, r.ID):
		_, err := s.backfill.Enqueue(ctx, s.pool, backfillArgs{RowID: r.ID})
		return err
	case r.State == StateReady:
		var vectors float64
		if err := s.pool.QueryRow(ctx, `SELECT greatest(reltuples, 0) FROM pg_class WHERE oid = to_regclass($1)`,
			qualified(t.SchemaName, r.SideTable)).Scan(&vectors); err != nil {
			return err
		}
		s.ensureIndex(ctx, r, t, int64(vectors))
	}
	return nil
}

func monthOf(t time.Time) int {
	u := t.UTC()
	return u.Year()*12 + int(u.Month())
}

// backfillWaiting: a backfill job of the row is queued, running or will be retried.
func (s *Service) backfillWaiting(ctx context.Context, rowID uuid.UUID) bool {
	var ok bool
	_ = s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.jobs WHERE kind = $1 AND state IN ('queued', 'running', 'failed') AND payload->>'rowId' = $2)`,
		KindBackfill, rowID.String()).Scan(&ok)
	return ok
}

// dropOrphans drops side tables in base schemas that no embedding field owns:
// what is left when a trashed table with embedding fields is purged (its
// fields, and with them their rows here, are deleted with it).
func (s *Service) dropOrphans(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `
		SELECT n.nspname, c.relname FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		JOIN deskdb.bases b ON b.schema_name = n.nspname
		WHERE c.relkind = 'r' AND c.relname ~ '__emb_[0-9]+$'
		  AND NOT EXISTS (SELECT 1 FROM deskdb.embedding_fields e WHERE e.base_id = b.id AND e.side_table = c.relname)`)
	if err != nil {
		return err
	}
	type orphan struct{ schema, name string }
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (orphan, error) {
		var o orphan
		err := r.Scan(&o.schema, &o.name)
		return o, err
	})
	if err != nil {
		return err
	}
	for _, o := range list {
		s.log.Info("embeddings: drop a side table no field owns", "schema", o.schema, "table", o.name)
		if err := dropSideTable(ctx, s.pool, o.schema, o.name); err != nil {
			return err
		}
	}
	return nil
}
