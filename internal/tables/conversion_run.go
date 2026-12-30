package tables

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// run is a conversion with what it works on.
type run struct {
	conv  conversionRow
	table Table
	field Field
	plan  conversion
	// lastAnnounce throttles progress events.
	lastAnnounce time.Time
	// relation is set for a conversion into a link (M8-P17).
	relation *relationResolver
}

func (s *Service) prepareRun(ctx context.Context, id uuid.UUID) (*run, error) {
	conv, err := loadConversion(ctx, s.pool, id, "")
	if kernel.AsNotFound(err) {
		return nil, errConversionStopped
	}
	if err != nil {
		return nil, err
	}
	if conv.State != conversionRunning {
		return nil, errConversionStopped
	}
	t, err := s.Load(ctx, conv.TableID)
	if kernel.AsNotFound(err) {
		return nil, conversionRefused{"The table was moved to the trash during the conversion."}
	}
	if err != nil {
		return nil, err
	}
	field, ok := t.Field(conv.FieldID)
	if !ok {
		return nil, conversionRefused{"The field was removed during the conversion."}
	}
	if fieldtypes.ID(conv.TargetType) == fieldtypes.Link { // M8-P17
		relation, err := s.relationResolverFor(ctx, s.pool, t, field, conv.TargetOptions)
		if kernel.AsNotFound(err) {
			return nil, conversionRefused{"The linked table or its key field was removed during the conversion."}
		}
		if err != nil {
			return nil, err
		}
		plan := conversion{field: field, from: s.mustType(field.Type), to: s.mustType(fieldtypes.Link), options: conv.TargetOptions}
		return &run{conv: conv, table: t, field: field, plan: plan, relation: relation}, nil
	}
	plan, err := s.newConversion(field, fieldtypes.ID(conv.TargetType), conv.TargetOptions)
	if err != nil {
		return nil, conversionRefused{err.Error()}
	}
	return &run{conv: conv, table: t, field: field, plan: plan}, nil
}

func (s *Service) advanceConversion(ctx context.Context, id uuid.UUID) error {
	r, err := s.prepareRun(ctx, id)
	if err != nil {
		return err
	}
	if r.conv.RowsTotal == nil {
		var total int64
		err := s.pool.QueryRow(ctx, `SELECT count(*) FROM `+sqlbuilder.New().QualIdent(r.table.SchemaName, r.table.PhysicalName).Text()).Scan(&total)
		if err != nil {
			return fmt.Errorf("tables: count records: %w", err)
		}
		if _, err := s.pool.Exec(ctx, `UPDATE deskdb.field_conversions SET rows_total = $2 WHERE id = $1`, id, total); err != nil {
			return fmt.Errorf("tables: save field conversion: %w", err)
		}
		r.conv.RowsTotal = &total
	}
	for r.conv.Phase == phaseBackfill {
		if err := s.runHook(ctx, phaseBackfill, r.conv.RowsDone); err != nil {
			return err
		}
		finished, err := s.backfillBatch(ctx, r)
		if err != nil {
			return err
		}
		if finished {
			r.conv.Phase = phaseSync
		}
	}
	for {
		if err := s.runHook(ctx, phaseSync, r.conv.RowsDone); err != nil {
			return err
		}
		n, err := s.syncBatch(ctx, r)
		if err != nil {
			return err
		}
		if n < conversionBatch {
			break
		}
	}
	return s.swapConversion(ctx, r)
}

func (s *Service) runHook(ctx context.Context, phase string, done int64) error {
	if h := s.background.hook.Load(); h != nil {
		return (*h)(ctx, phase, done)
	}
	return nil
}

// batchTx runs one batch: it takes the state row FOR SHARE, so that a cancel
// or a failure, which update it, wait for the batch and are seen by the next
// one, and does not touch "last modified".
func (s *Service) batchTx(ctx context.Context, r *run, fn func(tx pgx.Tx, conv conversionRow) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		conv, err := loadConversion(ctx, tx, r.conv.ID, " FOR SHARE")
		if kernel.AsNotFound(err) {
			return errConversionStopped
		}
		if err != nil {
			return err
		}
		if conv.State != conversionRunning {
			return errConversionStopped
		}
		if _, err := tx.Exec(ctx, `SELECT set_config('deskdb.skip_touch', 'on', true)`); err != nil {
			return fmt.Errorf("tables: backfill: %w", err)
		}
		return fn(tx, conv)
	})
}

type convertedValue struct {
	id    uuid.UUID
	param any
}

// relationParam is the records a value names (M8-P17).
func (r *run) relationParam(stored any) (any, error) {
	before, err := r.plan.from.Decode(r.field.Options, stored)
	if err != nil || fieldtypes.IsNull(before) {
		return []string(nil), err
	}
	var text string
	if json.Unmarshal(before, &text) != nil {
		text = string(before)
	}
	ids, _ := r.relation.resolve(text)
	return ids, nil
}

// convertRows converts the rows of a query that selects id and the old column.
func (r *run) convertRows(rows pgx.Rows) ([]convertedValue, error) {
	defer rows.Close()
	var out []convertedValue
	for rows.Next() {
		var id uuid.UUID
		var stored any
		if err := rows.Scan(&id, &stored); err != nil {
			return nil, fmt.Errorf("tables: scan record for conversion: %w", err)
		}
		if r.relation != nil { // M8-P17
			param, err := r.relationParam(stored)
			if err != nil {
				return nil, fmt.Errorf("tables: decode value for conversion: %w", err)
			}
			out = append(out, convertedValue{id, param})
			continue
		}
		before, err := r.plan.from.Decode(r.field.Options, stored)
		if err != nil {
			return nil, fmt.Errorf("tables: decode value for conversion: %w", err)
		}
		var param any
		if !fieldtypes.IsNull(before) {
			after, err := r.plan.convert(before)
			if err != nil {
				return nil, fmt.Errorf("tables: convert record value: %w", err)
			}
			if !fieldtypes.IsNull(after) {
				if param, err = r.plan.to.Param(r.plan.options, after); err != nil {
					return nil, fmt.Errorf("tables: prepare converted value: %w", err)
				}
			}
		}
		out = append(out, convertedValue{id, param})
	}
	return out, rows.Err()
}

// write stores converted values in the new column.
func (r *run) write(ctx context.Context, tx pgx.Tx, values []convertedValue) error {
	if len(values) == 0 {
		return nil
	}
	if r.relation != nil { // M8-P17
		links := make([]relationValue, len(values))
		for i, v := range values {
			ids, _ := v.param.([]string)
			links[i] = relationValue{v.id, ids}
		}
		return relationWriteLinks(ctx, tx, r.field.ID, links)
	}
	prefix := "UPDATE " + sqlbuilder.New().QualIdent(r.table.SchemaName, r.table.PhysicalName).Text() +
		" SET " + sqlbuilder.New().Ident(r.conv.NewColumn).Text() + " = "
	var batch pgx.Batch
	for _, v := range values {
		if v.param == nil {
			// An empty value is the column's default: NULL, or the empty
			// array of a multi-select, which cannot be NULL.
			batch.Queue(prefix+"DEFAULT WHERE id = $1", v.id)
			continue
		}
		batch.Queue(prefix+"$1 WHERE id = $2", v.param, v.id)
	}
	results := tx.SendBatch(ctx, &batch)
	for range values {
		if _, err := results.Exec(); err != nil {
			_ = results.Close()
			return fmt.Errorf("tables: backfill: %w", err)
		}
	}
	return results.Close()
}

func (r *run) selectOld() string {
	return "SELECT id, " + sqlbuilder.New().Ident(r.field.PhysicalName).Text() + " FROM " +
		sqlbuilder.New().QualIdent(r.table.SchemaName, r.table.PhysicalName).Text()
}

// backfillBatch converts the next batch of records by id and reports whether
// the cursor has passed the last one.
func (s *Service) backfillBatch(ctx context.Context, r *run) (bool, error) {
	finished := false
	err := s.batchTx(ctx, r, func(tx pgx.Tx, conv conversionRow) error {
		query, args := r.selectOld()+fmt.Sprintf(" ORDER BY id LIMIT %d", conversionBatch), []any{pgx.QueryExecModeDescribeExec}
		if conv.Cursor != nil {
			query, args = r.selectOld()+fmt.Sprintf(" WHERE id > $1 ORDER BY id LIMIT %d", conversionBatch), append(args, *conv.Cursor)
		}
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("tables: read values for conversion: %w", err)
		}
		values, err := r.convertRows(rows)
		if err != nil {
			return err
		}
		if err := r.write(ctx, tx, values); err != nil {
			return err
		}
		if len(values) == 0 {
			finished = true
			conv.Phase = phaseSync
			_, err := tx.Exec(ctx, `UPDATE deskdb.field_conversions SET phase = 'sync', error = NULL, updated_at = now() WHERE id = $1`, conv.ID)
			if err != nil {
				return fmt.Errorf("tables: save field conversion: %w", err)
			}
			return announceConversion(ctx, tx, conv)
		}
		last := values[len(values)-1].id
		conv.Cursor, conv.RowsDone = &last, conv.RowsDone+int64(len(values))
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.field_conversions SET cursor = $2, rows_done = $3, error = NULL, updated_at = now() WHERE id = $1`,
			conv.ID, last, conv.RowsDone); err != nil {
			return fmt.Errorf("tables: save field conversion: %w", err)
		}
		r.conv = conv
		if time.Since(r.lastAnnounce) >= progressEvery {
			r.lastAnnounce = time.Now()
			return announceConversion(ctx, tx, conv)
		}
		return nil
	})
	if errors.Is(err, errConversionStopped) {
		return false, err
	}
	return finished, err
}

// takeDirty removes up to limit entries from the log of writes and returns
// their records, once each.
func takeDirty(ctx context.Context, tx pgx.Tx, conversionID uuid.UUID, limit int) ([]uuid.UUID, int, error) {
	rows, err := tx.Query(ctx, `
		WITH taken AS (
			DELETE FROM deskdb.field_conversion_dirty
			WHERE seq IN (SELECT seq FROM deskdb.field_conversion_dirty WHERE conversion_id = $1 ORDER BY seq LIMIT $2)
			RETURNING record_id)
		SELECT record_id FROM taken`, conversionID, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("tables: read the writes made during the conversion: %w", err)
	}
	all, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, 0, fmt.Errorf("tables: read the writes made during the conversion: %w", err)
	}
	seen := make(map[uuid.UUID]bool, len(all))
	unique := all[:0:0]
	for _, id := range all {
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	return unique, len(all), nil
}

// resync converts again the records written since they were last converted.
// It returns how many log entries it took.
func (r *run) resync(ctx context.Context, tx pgx.Tx, conv conversionRow) (int, error) {
	found, taken, err := takeDirty(ctx, tx, conv.ID, conversionBatch)
	if err != nil || taken == 0 {
		return taken, err
	}
	ids := make([]string, len(found))
	for i, id := range found {
		ids[i] = id.String()
	}
	if r.relation != nil { // M8-P17: new values, and records added to the target
		if err := r.relation.load(ctx, tx); err != nil {
			return 0, err
		}
	}
	// A record deleted since has no row and nothing to convert; one that is
	// written again after this read has a new entry.
	rows, err := tx.Query(ctx, r.selectOld()+" WHERE id = ANY($1::uuid[]) ORDER BY id", pgx.QueryExecModeDescribeExec, ids)
	if err != nil {
		return 0, fmt.Errorf("tables: read values for conversion: %w", err)
	}
	values, err := r.convertRows(rows)
	if err != nil {
		return 0, err
	}
	return taken, r.write(ctx, tx, values)
}

func (s *Service) syncBatch(ctx context.Context, r *run) (int, error) {
	var taken int
	err := s.batchTx(ctx, r, func(tx pgx.Tx, conv conversionRow) error {
		var err error
		if taken, err = r.resync(ctx, tx, conv); err != nil {
			return err
		}
		if conv.Phase != phaseSync {
			_, err = tx.Exec(ctx, `UPDATE deskdb.field_conversions SET phase = 'sync', updated_at = now() WHERE id = $1`, conv.ID)
		}
		return err
	})
	return taken, err
}

// swapConversion makes the new column the field's column. Under the table
// lock it drains the last writes, checks the readers and the field's rules,
// moves the old column to a field in the trash and drops the trigger.
func (s *Service) swapConversion(ctx context.Context, r *run) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, r.conv.TableID)
		if kernel.AsNotFound(err) {
			return conversionRefused{"The table was moved to the trash during the conversion."}
		}
		if err != nil {
			return err
		}
		conv, err := loadConversion(ctx, tx, r.conv.ID, " FOR UPDATE")
		if err != nil {
			return errConversionStopped
		}
		if conv.State != conversionRunning {
			return errConversionStopped
		}
		field, ok := t.Field(conv.FieldID)
		if !ok {
			return conversionRefused{"The field was removed during the conversion."}
		}
		if _, err := tx.Exec(ctx, `SELECT set_config('deskdb.skip_touch', 'on', true)`); err != nil {
			return fmt.Errorf("tables: swap: %w", err)
		}
		r.table, r.field = t, field
		// Writes are blocked now, so this drain is the last one.
		for {
			n, err := r.resync(ctx, tx, conv)
			if err != nil {
				return err
			}
			if n == 0 {
				break
			}
		}
		plan := r.plan
		// What reads this field must still compute with the new type: a reader
		// may have been added since the preview.
		g, err := s.loadGraph(ctx, tx, t.BaseID)
		if err != nil {
			return err
		}
		if err := s.checkReaders(g, field, plan.to.ID(), plan.options); err != nil {
			return conversionRefused{err.Error()}
		}
		table := sqlbuilder.New().QualIdent(t.SchemaName, t.PhysicalName).Text()
		newColumn := sqlbuilder.New().Ident(conv.NewColumn).Text()
		if field.Unique && !supportsUnique(plan.to) {
			return conversionRefused{"Turn off the unique rule before converting this field."}
		}
		if field.Required && !plan.to.Virtual() {
			var empty bool
			// A multiple select is never NULL: nothing chosen is an empty list.
			missing := newColumn + " IS NULL"
			if plan.to.ID() == fieldtypes.MultiSelect {
				missing = "cardinality(" + newColumn + ") = 0"
			}
			err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+table+" WHERE "+missing+")").Scan(&empty)
			if err != nil {
				return fmt.Errorf("tables: check required rule: %w", err)
			}
			if empty {
				return conversionRefused{"Turn off the required rule before converting this field: some values cannot be converted."}
			}
		}
		if field.Unique {
			if err := s.dropUniqueIndex(ctx, tx, t, field.ID); err != nil {
				return err
			}
			if err := createUniqueIndex(ctx, tx, t, field.ID, conv.NewColumn); err != nil {
				var conflict *kernel.ConflictError
				if errors.As(err, &conflict) {
					return conversionRefused{"Turn off the unique rule or resolve the duplicates before converting this field."}
				}
				return err
			}
		}
		if err := s.lockTableOf(ctx, tx, t); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DROP TRIGGER IF EXISTS "+triggerName(conv.ID)+" ON "+table); err != nil {
			return fmt.Errorf("tables: swap: %w", err)
		}
		if err := s.dropFieldIndexes(ctx, tx, t, field.ID); err != nil { // M7-D02
			return err
		}

		starter := auth.Actor{}
		if conv.StartedBy != nil {
			starter.UserID = *conv.StartedBy
		}
		options, newColumnName := plan.options, conv.NewColumn
		if r.relation != nil { // M8-P17
			if options, err = s.relationLinkOptions(plan.options); err != nil {
				return err
			}
			plan.options, newColumnName = options, ""
		}
		// The old column stays, as a field in the trash.
		if err := s.relationMoveColumn(ctx, tx, t, field, plan.to.ID(), options, conv.TargetDefault, newColumnName, starter); err != nil {
			return err
		}
		if r.relation != nil { // records deleted during the conversion
			linked := field
			linked.Type, linked.Options = fieldtypes.Link, options
			if err := clearOrphanedLinks(ctx, tx, t, linked); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.field_conversion_dirty WHERE conversion_id = $1`, conv.ID); err != nil {
			return fmt.Errorf("tables: swap: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.field_conversions SET state = 'done', phase = 'swap', error = NULL, finished_at = now(), updated_at = now()
			WHERE id = $1`, conv.ID); err != nil {
			return fmt.Errorf("tables: swap: %w", err)
		}
		conv.State, conv.Phase, conv.Error = conversionDone, phaseSwap, ""
		now := time.Now()
		conv.FinishedAt = &now
		field.Type, field.Options, field.DefaultValue = plan.to.ID(), plan.options, conv.TargetDefault
		if err := s.fieldChanged(ctx, tx, starter, t, audit.FieldConvert, field); err != nil {
			return err
		}
		if err := announceConversion(ctx, tx, conv); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: t.WorkspaceID, Topic: outbox.TopicRecords, Key: t.ID, Name: outbox.EventRecordsChanged,
			Payload: map[string]any{"tableId": t.ID, "kind": "upsert"},
		})
	})
}
