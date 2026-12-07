package convert

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/partition"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/timeseries/manage"
)

const heavyKind = jobs.HeavyTableConvert

// permanentError ends a conversion: it is cancelled and says why.
type permanentError struct{ msg string }

func (e permanentError) Error() string { return e.msg }

func permanent(format string, args ...any) error { return permanentError{fmt.Sprintf(format, args...)} }

// runJob is the queue job of a conversion: one attempt in the heavy lane.
func (s *Service) runJob(ctx context.Context, id uuid.UUID, attempt int) error {
	err := s.Run(ctx, id)
	var perm permanentError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, jobs.ErrCancelled):
		return nil // Run ended it
	case errors.Is(err, jobs.ErrDiskGuard):
		// The conversion waits: the queue tries again later and the copy goes
		// on from its last checkpoint.
		s.o.Log.Warn("convert: paused by the disk guard", "conversion", id, "err", err)
		return err
	case ctx.Err() != nil:
		return err // a shutdown: the job is claimed again and resumes
	case errors.As(err, &perm):
		return jobs.Permanent(err)
	case attempt >= 19:
		s.o.Log.Error("convert: the conversion failed", "conversion", id, "err", err)
		if aerr := s.abort(context.WithoutCancel(ctx), id, PhaseFailed, "The conversion failed: "+errorText(err), true); aerr != nil {
			return aerr
		}
		return jobs.Permanent(err)
	}
	return err
}

// Run takes the conversion as far as it can go in the heavy lane: from the
// phase it is in to the end, or until it is cancelled, the disk guard trips,
// ctx ends or a step fails. It is safe to call again after any of those.
func (s *Service) Run(ctx context.Context, id uuid.UUID) error {
	c, err := s.load(ctx, s.o.Pool, id, false)
	if err != nil {
		return jobs.Permanent(err)
	}
	if !c.Live() {
		return nil
	}
	if c.Phase == PhaseSwapped {
		// Only the old table is left to drop; no heavy work.
		return s.cleanup(ctx, c)
	}
	if c.CancelRequested {
		return s.abort(ctx, id, PhaseCancelled, "Cancelled.", false)
	}
	tableID, baseID := c.TableID, c.baseID
	need := s.remainingNeed(ctx, c)
	err = s.o.Heavy.Heavy(ctx, jobs.HeavyJob{
		Kind: heavyKind, BaseID: &baseID, TableID: &tableID, Need: need,
		Run: func(ctx context.Context, p jobs.Progress) error { return s.phases(ctx, p, id) },
	})
	var perm permanentError
	switch {
	case err == nil:
		c, lerr := s.load(context.WithoutCancel(ctx), s.o.Pool, id, false)
		if lerr == nil && c.Phase == PhaseSwapped {
			return s.cleanup(ctx, c)
		}
		return lerr
	case errors.Is(err, jobs.ErrCancelled):
		if aerr := s.abort(context.WithoutCancel(ctx), id, PhaseCancelled, "Cancelled.", false); aerr != nil {
			return aerr
		}
		return err
	case errors.As(err, &perm):
		if aerr := s.abort(context.WithoutCancel(ctx), id, PhaseFailed, perm.msg, true); aerr != nil {
			return aerr
		}
		return err
	}
	return err
}

// remainingNeed is the disk the rest of the copy needs.
func (s *Service) remainingNeed(ctx context.Context, c Conversion) int64 {
	var bytes, history int64
	_ = s.o.Pool.QueryRow(ctx, `SELECT coalesce(pg_total_relation_size(to_regclass($1)), 0)
		+ coalesce((SELECT sum(pg_total_relation_size(relid)) FROM pg_partition_tree(to_regclass($1)) WHERE relid <> to_regclass($1)), 0)`,
		pgx.Identifier{s.schemaOf(ctx, c), c.oldPhysical}.Sanitize()).Scan(&bytes)
	_ = s.o.Pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.record_history WHERE table_id = $1`, c.TableID).Scan(&history)
	if c.Total > 0 {
		bytes = bytes * max(c.Total-c.Copied, 0) / c.Total
	}
	return bytes*13/10 + history*historyEntryBytes
}

func (s *Service) schemaOf(ctx context.Context, c Conversion) string {
	var schema string
	_ = s.o.Pool.QueryRow(ctx, `SELECT schema_name FROM deskdb.bases WHERE id = $1`, c.baseID).Scan(&schema)
	return schema
}

// phases runs the phases from the stored one on. Each phase is stored when it
// begins; a run that stops picks up there.
func (s *Service) phases(ctx context.Context, p jobs.Progress, id uuid.UUID) error {
	for {
		if err := p.Checkpoint(ctx); err != nil {
			return err
		}
		c, err := s.load(ctx, s.o.Pool, id, false)
		if err != nil {
			return err
		}
		if c.CancelRequested {
			return jobs.ErrCancelled
		}
		switch c.Phase {
		case PhaseQueued:
			err = s.setPhase(ctx, id, PhaseSnapshot)
		case PhaseSnapshot:
			p.Set(0, c.Total, "snapshot")
			err = s.snapshot(ctx, c)
		case PhaseBlock:
			p.Set(0, c.Total, "block")
			err = s.block(ctx, c)
		case PhaseCopy:
			err = s.copyAll(ctx, p, c)
		case PhaseVerify:
			p.Set(c.Total, c.Total, "verify")
			err = s.verify(ctx, c)
			if err == nil {
				if err = p.Checkpoint(ctx); err == nil {
					p.Set(c.Total, c.Total, "swap")
					err = s.swapWithRetry(ctx, c)
				}
			}
		default:
			return nil // swapped or ended
		}
		if err != nil {
			return err
		}
		if s.hooks.afterPhase != nil {
			c, _ := s.load(ctx, s.o.Pool, id, false)
			if err := s.hooks.afterPhase(c.Phase); err != nil {
				return err
			}
		}
	}
}

// setPhase stores the next phase, unless the conversion ended meanwhile.
func (s *Service) setPhase(ctx context.Context, id uuid.UUID, phase string) error {
	tag, err := s.o.Pool.Exec(ctx, `UPDATE deskdb.table_conversions SET phase = $2, updated_at = now()
		WHERE id = $1 AND phase NOT IN ('done', 'cancelled', 'failed')`, id, phase)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return jobs.ErrCancelled
	}
	return nil
}

// snapshot takes the safety snapshot of the base: its read point is fixed
// before the table is blocked, so it holds the table as it was.
func (s *Service) snapshot(ctx context.Context, c Conversion) error {
	if s.o.Safeguard != nil {
		if err := s.o.Safeguard(ctx, c.baseID); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.o.Log.Error("convert: the safety snapshot failed", "conversion", c.ID, "err", err)
			return permanent("The safety snapshot of the base could not be taken, so nothing was converted: %s", errorText(err))
		}
	}
	return s.setPhase(ctx, c.ID, PhaseBlock)
}

// block blocks writes to the table in a short transaction of its own: the
// update of the table's row waits for the writers that read it before, and
// stalls the reads (which take a share lock on the row) only that long. A
// second transaction, under the shared schema lock only, checks the blockers
// once more and creates the new physical table (and, for a time series, the
// mapping of old to new ids). A stop in between leaves the block, which the
// next run of this phase or the abort finds.
func (s *Service) block(ctx context.Context, c Conversion) error {
	err := pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '30s'`); err != nil {
			return err
		}
		cur, err := s.load(ctx, tx, c.ID, true)
		if err != nil {
			return err
		}
		if cur.Phase != PhaseBlock || cur.CancelRequested {
			return nil // ended or cancelled meanwhile: no block for it
		}
		t, err := s.o.Tables.LoadWithSchemaLock(ctx, tx, c.TableID)
		if err != nil {
			return permanent("The table is gone or in the trash.")
		}
		if t.PhysicalName != c.oldPhysical {
			return permanent("The table changed since the conversion was started.")
		}
		// A writer that read the table before the block holds a share lock on
		// its row; this waits for it, and every later writer sees the block.
		return s.o.Tables.SetWriteBlock(ctx, tx, t.ID, &tables.WriteBlock{Reason: tables.WriteBlockConvert, JobID: c.ID})
	})
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = 0; SET LOCAL lock_timeout = '30s'`); err != nil {
			return err
		}
		cur, err := s.load(ctx, tx, c.ID, true)
		if err != nil {
			return err
		}
		if cur.Phase != PhaseBlock || cur.CancelRequested {
			return nil // cancelled meanwhile: the next round of the phases sees it
		}
		t, err := s.o.Tables.LoadWithSchemaLock(ctx, tx, c.TableID)
		if err != nil {
			return permanent("The table is gone or in the trash.")
		}
		if t.PhysicalName != c.oldPhysical || t.WriteBlock == nil || t.WriteBlock.JobID != c.ID {
			return permanent("The table changed since the conversion was started.")
		}
		pre, _, err := s.analyze(ctx, tx, t, s.requestOf(c))
		if err != nil {
			return err
		}
		for _, b := range pre.Blockers {
			if b.Kind != "running" {
				return permanent("The conversion cannot go on: %s", b.Text)
			}
		}
		old := pgx.Identifier{t.SchemaName, t.PhysicalName}.Sanitize()
		// Writes that slipped in before the block are committed before this.
		if _, err := tx.Exec(ctx, `LOCK TABLE `+old+` IN SHARE MODE`); err != nil {
			return err
		}
		var total int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+old).Scan(&total); err != nil {
			return err
		}
		columns, err := columnsDDL(ctx, tx, t.SchemaName, t.PhysicalName)
		if err != nil {
			return err
		}
		newT := t
		newT.PhysicalName = c.newPhysical
		if c.Direction == ToTimeSeries {
			newT.Storage = tables.Storage{Kind: tables.StorageTimeSeries, PartitionWidth: c.Width}
			ddl := timeSeriesSystemDDL
			if columns != "" {
				ddl += ",\n\t" + columns
			}
			if err := s.o.Series.Engine().CreateParent(ctx, tx, manage.SpecOf(newT), ddl); err != nil {
				return err
			}
			mapping := pgx.Identifier{t.SchemaName, mapName(c.newPhysical)}.Sanitize()
			if err := db.ExecAsBases(ctx, tx,
				`CREATE TABLE IF NOT EXISTS `+mapping+` (old uuid PRIMARY KEY, new uuid NOT NULL UNIQUE)`,
				// The restore of a backup taken now drops both tables by this note.
				`COMMENT ON TABLE `+mapping+` IS `+quoteLiteral("deskdb conversion; old table "+t.PhysicalName)); err != nil {
				return fmt.Errorf("convert: create the mapping: %w", err)
			}
		} else {
			ddl := standardSystemDDL
			if columns != "" {
				ddl += ",\n\t" + columns
			}
			if err := db.ExecAsBases(ctx, tx, `CREATE TABLE `+pgx.Identifier{t.SchemaName, c.newPhysical}.Sanitize()+` (`+ddl+`)`,
				`COMMENT ON TABLE `+pgx.Identifier{t.SchemaName, c.newPhysical}.Sanitize()+` IS `+
					quoteLiteral("deskdb conversion; old table "+t.PhysicalName)); err != nil {
				return fmt.Errorf("convert: create the new table: %w", err)
			}
		}
		_, err = tx.Exec(ctx, `UPDATE deskdb.table_conversions SET phase = 'copy', total = $2, copied = 0, last_id = NULL, updated_at = now()
			WHERE id = $1`, c.ID, total)
		return err
	})
}

// requestOf is the request a stored conversion was started with.
func (s *Service) requestOf(c Conversion) ConversionRequest {
	return ConversionRequest{TimeFieldID: c.TimeFieldID, Width: c.Width, SeriesFieldIDs: c.series, HistoryPerRecord: c.historyPerRecord}
}

// The system columns of the new table: those of tables.systemColumnsDDL and
// of a time series (no default id: the copy brings every id).
const (
	timeSeriesSystemDDL = `"id" uuid PRIMARY KEY,
	"created_at" timestamptz NOT NULL DEFAULT now(),
	"created_by" uuid,
	"updated_at" timestamptz NOT NULL DEFAULT now(),
	"updated_by" uuid`
	standardSystemDDL = `"id" uuid PRIMARY KEY DEFAULT uuidv7(),
	"created_at" timestamptz NOT NULL DEFAULT now(),
	"created_by" uuid,
	"updated_at" timestamptz NOT NULL DEFAULT now(),
	"updated_by" uuid`
)

var systemColumns = []string{"id", "created_at", "created_by", "updated_at", "updated_by"}

// columnsDDL is the definition of the table's other columns, as the
// catalogue has them: the same names, types, collations, defaults and NOT
// NULL. Identity columns (auto numbers) are blockers and never reach here.
func columnsDDL(ctx context.Context, tx pgx.Tx, schema, table string) (string, error) {
	rows, err := tx.Query(ctx, `
		SELECT a.attname, format_type(a.atttypid, a.atttypmod),
		       CASE WHEN a.attcollation <> 0 AND a.attcollation <> t.typcollation
		            THEN (SELECT quote_ident(n.nspname) || '.' || quote_ident(co.collname)
		                  FROM pg_collation co JOIN pg_namespace n ON n.oid = co.collnamespace WHERE co.oid = a.attcollation)
		       END,
		       a.attnotnull, pg_get_expr(d.adbin, d.adrelid), a.attidentity::text, a.attgenerated::text
		FROM pg_attribute a
		JOIN pg_type t ON t.oid = a.atttypid
		LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		WHERE a.attrelid = to_regclass($1) AND a.attnum > 0 AND NOT a.attisdropped
		ORDER BY a.attnum`, pgx.Identifier{schema, table}.Sanitize())
	if err != nil {
		return "", fmt.Errorf("convert: read the columns: %w", err)
	}
	defer rows.Close()
	var parts []string
	for rows.Next() {
		var name, typ, identity, generated string
		var collation, def *string
		var notNull bool
		if err := rows.Scan(&name, &typ, &collation, &notNull, &def, &identity, &generated); err != nil {
			return "", err
		}
		if isSystemColumn(name) {
			continue
		}
		if identity != "" || generated != "" {
			return "", permanent("The column of an auto number or a generated column cannot be converted.")
		}
		col := pgx.Identifier{name}.Sanitize() + " " + typ
		if collation != nil {
			col += " COLLATE " + *collation
		}
		if notNull {
			col += " NOT NULL"
		}
		if def != nil {
			col += " DEFAULT " + *def
		}
		parts = append(parts, col)
	}
	return strings.Join(parts, ",\n\t"), rows.Err()
}

func isSystemColumn(name string) bool {
	for _, c := range systemColumns {
		if c == name {
			return true
		}
	}
	return false
}

// copyColumns lists the columns the copy moves, without the id.
func copyColumns(ctx context.Context, q interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}, schema, table string) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT attname FROM pg_attribute
		WHERE attrelid = to_regclass($1) AND attnum > 0 AND NOT attisdropped AND attname <> 'id' ORDER BY attnum`,
		pgx.Identifier{schema, table}.Sanitize())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// mapName is the mapping table of a conversion to a time series: named after
// the new physical table only (never a label).
func mapName(newPhysical string) string { return newPhysical + "__conv_map" }

func quoteLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// copyAll copies the records chunk by chunk in the order of their old ids.
// Each chunk is one transaction that also stores the checkpoint, so a stop
// at any moment leaves a consistent copy to go on from.
func (s *Service) copyAll(ctx context.Context, p jobs.Progress, c Conversion) error {
	schema := s.schemaOf(ctx, c)
	old := pgx.Identifier{schema, c.oldPhysical}.Sanitize()
	nw := pgx.Identifier{schema, c.newPhysical}.Sanitize()
	cols, err := copyColumns(ctx, s.o.Pool, schema, c.oldPhysical)
	if err != nil {
		return err
	}
	list := make([]string, len(cols))
	for i, col := range cols {
		list[i] = pgx.Identifier{col}.Sanitize()
	}
	colList := strings.Join(list, ", ")
	oCols := "o." + strings.Join(list, ", o.")

	var timeCol string
	if c.Direction == ToTimeSeries {
		if c.TimeFieldID == nil {
			return permanent("The conversion names no time field.")
		}
		if err := s.o.Pool.QueryRow(ctx, `SELECT physical_name FROM deskdb.fields WHERE id = $1`, *c.TimeFieldID).Scan(&timeCol); err != nil {
			return permanent("The time field is gone.")
		}
		timeCol = pgx.Identifier{timeCol}.Sanitize()
		// The partitions of the whole span, outside the copy transactions
		// (creating one locks the parent).
		var from, to *time.Time
		if err := s.o.Pool.QueryRow(ctx, `SELECT min(`+timeCol+`), max(`+timeCol+`) FROM `+old).Scan(&from, &to); err != nil {
			return err
		}
		if from != nil && to != nil {
			spec := partition.Spec{Schema: schema, Table: c.newPhysical, Key: "id", Kind: partition.KeyUUIDv7, Width: c.Width, Premake: manage.Premake}
			if err := s.o.Series.Engine().Ensure(ctx, spec, from.UTC(), to.UTC().Add(time.Millisecond)); err != nil {
				if errors.Is(err, partition.ErrTooManyPartitions) {
					return permanent("%s", err.Error())
				}
				return err
			}
		}
	}
	mapping := pgx.Identifier{schema, mapName(c.newPhysical)}.Sanitize()

	last := c.lastID
	copied := c.Copied
	for {
		if err := p.Checkpoint(ctx); err != nil {
			return err
		}
		var n int64
		var end *uuid.UUID
		err := pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = 0`); err != nil {
				return err
			}
			// The chunk is (last, end] in the order of the old ids.
			after := `TRUE`
			args := []any{}
			if last != nil {
				after = `id > $1`
				args = append(args, *last)
			}
			if err := tx.QueryRow(ctx, `SELECT (SELECT id FROM (SELECT id FROM `+old+` WHERE `+after+
				` ORDER BY id LIMIT `+fmt.Sprint(chunkSize)+`) c ORDER BY id DESC LIMIT 1)`, args...).Scan(&end); err != nil {
				return err
			}
			if end == nil {
				return nil
			}
			args = append(args, *end)
			endArg := fmt.Sprintf("$%d", len(args))
			chunk := `o.id <= ` + endArg
			if last != nil {
				chunk = `o.id > $1 AND ` + chunk
			}
			var tag pgconn.CommandTag
			var err error
			if c.Direction == ToTimeSeries {
				// The mapping first: a new id that another old id already has
				// is a collision, refused by the unique key (never a silent
				// drop of a record).
				if _, err := tx.Exec(ctx, `INSERT INTO `+mapping+` (old, new)
					SELECT o.id, deskdb.convert_ts_id(o.`+timeCol+`, o.id) FROM `+old+` o WHERE `+chunk+`
					ON CONFLICT (old) DO NOTHING`, args...); err != nil {
					if isUnique(err) {
						return permanent("Two records would get the same new id (the same millisecond and the same random part). Nothing was converted; change the time of one of them by a millisecond and convert again.")
					}
					return err
				}
				// In time order within the chunk.
				tag, err = tx.Exec(ctx, `INSERT INTO `+nw+` (id, `+colList+`)
					SELECT m.new, `+oCols+` FROM `+old+` o JOIN `+mapping+` m ON m.old = o.id WHERE `+chunk+`
					ORDER BY m.new ON CONFLICT (id) DO NOTHING`, args...)
			} else {
				tag, err = tx.Exec(ctx, `INSERT INTO `+nw+` (id, `+colList+`)
					SELECT o.id, `+oCols+` FROM `+old+` o WHERE `+chunk+` ORDER BY o.id ON CONFLICT (id) DO NOTHING`, args...)
			}
			if err != nil {
				return err
			}
			n = tag.RowsAffected()
			_, err = tx.Exec(ctx, `UPDATE deskdb.table_conversions SET last_id = $2, copied = copied + $3, updated_at = now()
				WHERE id = $1 AND phase = 'copy'`, c.ID, *end, n)
			return err
		})
		if err != nil {
			return err
		}
		if end == nil {
			break
		}
		last = end
		copied += n
		p.Set(copied, c.Total, "copy")
		if s.hooks.afterChunk != nil {
			if err := s.hooks.afterChunk(copied); err != nil {
				return err
			}
		}
	}

	if c.Direction == ToTimeSeries {
		// The records in the trash come back into the time series: their new
		// ids are made from the time in their snapshot.
		if _, err := s.o.Pool.Exec(ctx, `INSERT INTO `+mapping+` (old, new)
			SELECT object_id, deskdb.convert_ts_id((snapshot->'values'->>$2::text)::timestamptz, object_id)
			FROM deskdb.trash WHERE kind = 'record' AND parent_id = $1
			  AND snapshot->'values'->>$2::text ~ '^\d{4}-\d\d-\d\d[T ]'
			ON CONFLICT (old) DO NOTHING`, c.TableID, *c.TimeFieldID); err != nil {
			if isUnique(err) {
				return permanent("A record in the trash would get the same new id as another record. Nothing was converted; delete it from the trash and convert again.")
			}
			return err
		}
	}
	return s.setPhase(ctx, c.ID, PhaseVerify)
}

func isUnique(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// verify compares the old table with the new: the count, and a checksum
// over every value of every column but the id, which does not depend on the
// order. For a time series every old id must also reach its new record
// through the mapping. Any difference ends the conversion with the first
// differing old id; nothing is swapped.
func (s *Service) verify(ctx context.Context, c Conversion) error {
	schema := s.schemaOf(ctx, c)
	old := pgx.Identifier{schema, c.oldPhysical}.Sanitize()
	nw := pgx.Identifier{schema, c.newPhysical}.Sanitize()
	cols, err := copyColumns(ctx, s.o.Pool, schema, c.oldPhysical)
	if err != nil {
		return err
	}
	row := func(alias string) string {
		parts := make([]string, len(cols))
		for i, col := range cols {
			parts[i] = alias + "." + pgx.Identifier{col}.Sanitize()
		}
		return "ROW(" + strings.Join(parts, ", ") + ")::text"
	}
	return pgx.BeginTxFunc(ctx, s.o.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = 0`); err != nil {
			return err
		}
		var oldN, newN int64
		var oldSum, newSum string
		sum := func(rel, alias string) string {
			return `SELECT count(*), coalesce(sum(hashtextextended(` + row(alias) + `, 0)), 0)::text FROM ` + rel + ` ` + alias
		}
		if err := tx.QueryRow(ctx, sum(old, "o")).Scan(&oldN, &oldSum); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, sum(nw, "o")).Scan(&newN, &newSum); err != nil {
			return err
		}
		mapped := oldN
		mapping := pgx.Identifier{schema, mapName(c.newPhysical)}.Sanitize()
		if c.Direction == ToTimeSeries {
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+old+` o JOIN `+mapping+` m ON m.old = o.id JOIN `+nw+` n ON n.id = m.new`).
				Scan(&mapped); err != nil {
				return err
			}
		}
		if oldN == newN && oldSum == newSum && mapped == oldN {
			return nil
		}
		// The first old record that differs, for the error.
		join := `LEFT JOIN ` + nw + ` n ON n.id = o.id`
		if c.Direction == ToTimeSeries {
			join = `LEFT JOIN ` + mapping + ` m ON m.old = o.id LEFT JOIN ` + nw + ` n ON n.id = m.new`
		}
		var first *uuid.UUID
		_ = tx.QueryRow(ctx, `SELECT o.id FROM `+old+` o `+join+`
			WHERE n.id IS NULL OR `+row("o")+` IS DISTINCT FROM `+row("n")+` ORDER BY o.id LIMIT 1`).Scan(&first)
		where := ""
		if first != nil {
			where = fmt.Sprintf(" The first record that differs is %s.", first)
		}
		return permanent("The copy does not match the table (%d records against %d).%s Nothing was converted.", newN, oldN, where)
	})
}

// abort ends a conversion before its swap: the new table and the mapping are
// dropped and the block lifted. Nothing else had changed. It is idempotent,
// and does nothing to a conversion that swapped already.
func (s *Service) abort(ctx context.Context, id uuid.UUID, phase, why string, audited bool) error {
	var notice *Notice
	err := pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '60s'`); err != nil {
			return err
		}
		c, err := s.load(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if !c.Live() || c.Phase == PhaseSwapped {
			return nil
		}
		schema := ""
		if err := tx.QueryRow(ctx, `SELECT schema_name FROM deskdb.bases WHERE id = $1`, c.baseID).Scan(&schema); err != nil {
			return err
		}
		if err := db.ExecAsBases(ctx, tx,
			`DROP TABLE IF EXISTS `+pgx.Identifier{schema, mapName(c.newPhysical)}.Sanitize(),
			`DROP TABLE IF EXISTS `+pgx.Identifier{schema, c.newPhysical}.Sanitize()); err != nil {
			return fmt.Errorf("convert: drop the new table: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.tables SET write_block = NULL
			WHERE id = $1 AND write_block->>'jobId' = $2::text`, c.TableID, c.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.table_conversions SET phase = $2, error = $3, finished_at = now(), updated_at = now()
			WHERE id = $1`, id, phase, why); err != nil {
			return err
		}
		if audited {
			if err := s.auditCancelled(ctx, tx, c, why); err != nil {
				return err
			}
		}
		if err := s.announce(ctx, tx, c); err != nil {
			return err
		}
		if c.StartedBy != nil {
			name := s.tableName(ctx, tx, c.TableID)
			title := "The conversion of " + name + " was cancelled"
			if phase == PhaseFailed {
				title = "The conversion of " + name + " failed"
			}
			notice = &Notice{Recipient: *c.StartedBy, WorkspaceID: c.workspaceID, TableID: c.TableID, Title: title,
				Excerpt: why + " The table is unchanged and can be edited again."}
			return s.notify(ctx, tx, *notice)
		}
		return nil
	})
	if err == nil && s.o.Series != nil {
		if c, lerr := s.load(ctx, s.o.Pool, id, false); lerr == nil {
			s.o.Series.Forget(c.TableID)
		}
	}
	return err
}

func (s *Service) notify(ctx context.Context, tx pgx.Tx, n Notice) error {
	if s.o.Notify == nil {
		return nil
	}
	// A notification that cannot be written must not undo the conversion's end.
	if _, err := tx.Exec(ctx, `SAVEPOINT convert_notify`); err != nil {
		return err
	}
	if err := s.o.Notify(ctx, tx, n); err != nil {
		s.o.Log.Warn("convert: notify the starter", "err", err)
		_, err := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT convert_notify`)
		return err
	}
	_, err := tx.Exec(ctx, `RELEASE SAVEPOINT convert_notify`)
	return err
}

func (s *Service) tableName(ctx context.Context, tx pgx.Tx, id uuid.UUID) string {
	var name string
	if err := tx.QueryRow(ctx, `SELECT name FROM deskdb.tables WHERE id = $1`, id).Scan(&name); err != nil {
		return "a table"
	}
	return "“" + name + "”"
}
