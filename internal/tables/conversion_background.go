package tables

// Background field conversion: expand, backfill, contract (#79,
// ARCHITECTURE.md 5.3, TABLES.md section 6).
//
// A type change that rewrites values holds the table lock for as long as it
// takes to rewrite every row. On a table above the backfill threshold it runs
// in three steps instead:
//
//  1. Expand, in one short transaction: add the new, empty column, a trigger
//     that notes writes to the old column, and a deskdb.field_conversions row,
//     and enqueue the job. The field keeps its type and its old column, so
//     reads and writes carry on as before.
//  2. Backfill, in a job (internal/jobs): walk the records by id in batches of
//     conversionBatch, one short transaction per batch, converting the old
//     value into the new column. No lock is held between batches.
//  3. Contract, in one short transaction under the table lock: drain what is
//     left, check the readers and the required and unique rules again, point
//     the field at the new column and keep the old column as a field in the
//     trash, so that it can be restored until the trash period ends.
//
// How writes during the backfill are kept in step. The trigger fires on every
// INSERT and on every UPDATE that lists the old column, and appends the id of
// the record to field_conversion_dirty in the same transaction as the write.
// The job therefore sees a write exactly when the write is committed:
//
//   - A record the cursor has not reached yet is converted from its current
//     value when the cursor arrives, and its dirty entry makes the job convert
//     it once more later. That is harmless.
//   - A record the cursor has passed is converted again from the dirty log.
//   - A batch may convert a value that a writer replaces a moment later,
//     between the batch's read and its update. The writer's trigger entry is
//     committed after the batch took its snapshot, so the entry survives and
//     the record is converted again from the newer value. The log is only ever
//     emptied by taking entries (DELETE ... RETURNING) in the same
//     transaction that converts them, so an entry that arrives meanwhile is a
//     new row and is never lost.
//   - After the cursor has passed every record the job drains the log until a
//     drain finds fewer entries than a batch. The contract transaction then
//     takes the table's metadata row FOR UPDATE. Record writes hold that row
//     FOR SHARE for their whole transaction, so that wait ends only when every
//     write in flight has committed, and no new one can start. The last drain
//     in that transaction therefore sees all of them, and nothing writes the
//     old column between that drain and the swap.
//
// The log is append-only and has no unique key, so a writer's insert never
// waits on the job's delete. A backfill batch updates rows in id order and
// holds their row locks until its transaction ends; two multi-row writers in
// opposite orders could wait on each other, as they could without a
// conversion, and PostgreSQL then aborts one of them. A failed batch is
// retried by the job queue.
//
// A crash costs at most the batch in progress: the cursor, the counters and
// the log are committed with each batch, and the job queue hands an
// abandoned job to another worker, which continues from the cursor. A batch
// can run twice and gives the same result.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/naming"
	"github.com/Delogon/deskdb/internal/outbox"
)

// DefaultBackfillThreshold is the row count above which a conversion that
// rewrites values runs in the background.
const DefaultBackfillThreshold = 10000

const (
	conversionKind  = "tables.convert_field"
	conversionWatch = "tables.convert_watch"

	conversionRunning   = "running"
	conversionDone      = "done"
	conversionCancelled = "cancelled"
	conversionFailed    = "failed"

	phaseBackfill = "backfill"
	phaseSync     = "sync"
	phaseSwap     = "swap"

	// progressEvery limits how often a backfill announces its progress.
	progressEvery = 750 * time.Millisecond
)

// backgroundConversion is the state the background path needs.
type backgroundConversion struct {
	threshold int64
	kind      jobs.Kind[conversionJobArgs]
	ready     atomic.Bool
	hook      atomic.Pointer[BackfillHook]
}

// BackfillHook is called before each backfill and sync batch with the phase
// and the rows converted so far. An error fails the attempt. It exists for
// tests that inject a failure or hold the job at a known point.
type BackfillHook func(ctx context.Context, phase string, rowsDone int64) error

// SetBackfillHook installs a BackfillHook, or removes it with nil. For tests.
func (s *Service) SetBackfillHook(h BackfillHook) {
	if h == nil {
		s.background.hook.Store(nil)
		return
	}
	s.background.hook.Store(&h)
}

func (s *Service) backfillThreshold() int64 { return s.background.threshold }

type conversionJobArgs struct {
	ConversionID uuid.UUID `json:"conversionId"`
}

// RegisterJobs registers the conversion job and the check that cleans up a
// conversion whose job is gone. Without it every conversion runs in one
// transaction.
func (s *Service) RegisterJobs(q *jobs.Queue) error {
	s.background.kind = jobs.Register(q, conversionKind, jobs.KindOptions{
		MaxAttempts: 10,
		// One attempt walks the whole table; the queue renews the lease.
		Timeout:       24 * time.Hour,
		Backoff:       10 * time.Second,
		MaxConcurrent: jobs.AllButOne,
	}, s.runConversionJob)
	watch := jobs.Register(q, conversionWatch, jobs.KindOptions{MaxAttempts: 3, Priority: 5},
		func(ctx context.Context, _ job[struct{}]) error { return s.failOrphanedConversions(ctx) })
	if err := watch.Every("field-conversion-watch", "@every 1m", struct{}{}); err != nil {
		return err
	}
	s.background.ready.Store(true)
	return nil
}

// job is shorthand for the queue's job type in handlers that take no arguments.
type job[T any] = jobs.Job[T]

// ------------------------------------------------------------------ state

// conversionRow is a row of deskdb.field_conversions.
type conversionRow struct {
	ID, FieldID, TableID, WorkspaceID uuid.UUID
	State, Phase, TargetType          string
	TargetOptions, TargetDefault      []byte
	NewColumn                         string
	RowsTotal                         *int64
	RowsDone                          int64
	Cursor                            *uuid.UUID
	Error                             string
	StartedBy                         *uuid.UUID
	CreatedAt                         time.Time
	FinishedAt                        *time.Time
}

const conversionColumns = `id, field_id, table_id, workspace_id, state, phase, target_type, target_options,
	target_default, new_column, rows_total, rows_done, cursor, coalesce(error, ''), started_by, created_at, finished_at`

func scanConversion(sc pgx.Row) (conversionRow, error) {
	var c conversionRow
	err := sc.Scan(&c.ID, &c.FieldID, &c.TableID, &c.WorkspaceID, &c.State, &c.Phase, &c.TargetType, &c.TargetOptions,
		&c.TargetDefault, &c.NewColumn, &c.RowsTotal, &c.RowsDone, &c.Cursor, &c.Error, &c.StartedBy, &c.CreatedAt, &c.FinishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return conversionRow{}, kernel.NotFound("field conversion")
	}
	if err != nil {
		return conversionRow{}, fmt.Errorf("tables: read field conversion: %w", err)
	}
	return c, nil
}

func (c conversionRow) progress() api.FieldConversionProgress {
	p := api.FieldConversionProgress{
		ID: c.ID, FieldID: c.FieldID, State: c.State, Phase: c.Phase, TargetType: c.TargetType,
		RowsDone: c.RowsDone, RowsTotal: c.RowsTotal, Error: c.Error, StartedAt: c.CreatedAt.UTC(),
	}
	if c.FinishedAt != nil {
		t := c.FinishedAt.UTC()
		p.FinishedAt = &t
	}
	return p
}

func loadConversion(ctx context.Context, q db.Querier, id uuid.UUID, lock string) (conversionRow, error) {
	return scanConversion(q.QueryRow(ctx, `SELECT `+conversionColumns+` FROM deskdb.field_conversions WHERE id = $1`+lock, id))
}

// withConversions marks the fields of the tables that are being converted.
func withConversions(ctx context.Context, q db.Querier, tableIDs []uuid.UUID, fields []Field) ([]Field, error) {
	rows, err := q.Query(ctx, `SELECT `+conversionColumns+` FROM deskdb.field_conversions
		WHERE table_id = ANY($1) AND state = 'running'`, tableIDs)
	if err != nil {
		return nil, fmt.Errorf("tables: read field conversions: %w", err)
	}
	defer rows.Close()
	running := map[uuid.UUID]api.FieldConversionProgress{}
	for rows.Next() {
		c, err := scanConversion(rows)
		if err != nil {
			return nil, err
		}
		running[c.FieldID] = c.progress()
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range fields {
		if p, ok := running[fields[i].ID]; ok {
			fields[i].Conversion = &p
		}
	}
	return fields, nil
}

// refuseConverting refuses a change to a field that is being converted: the
// conversion was planned against its type, options and name.
func refuseConverting(f Field) error {
	if f.Conversion != nil {
		return kernel.Conflict("This field is being converted. Wait for the conversion to finish or cancel it first.")
	}
	return nil
}

func announceConversion(ctx context.Context, tx pgx.Tx, c conversionRow) error {
	return outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: c.WorkspaceID, Topic: outbox.TopicTable, Key: c.TableID, Name: outbox.EventFieldConversion,
		Payload: map[string]any{"progress": c.progress()},
	})
}

// GetFieldConversion returns the most recent conversion of a field: the one
// that runs, or how the last one ended.
func (s *Service) GetFieldConversion(ctx context.Context, actor auth.Actor, fieldID uuid.UUID) (api.FieldConversionProgress, error) {
	var tableID uuid.UUID
	err := s.pool.QueryRow(ctx, `SELECT table_id FROM deskdb.fields WHERE id = $1`, fieldID).Scan(&tableID)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.FieldConversionProgress{}, kernel.NotFound("field")
	}
	if err != nil {
		return api.FieldConversionProgress{}, fmt.Errorf("tables: read field conversion: %w", err)
	}
	if _, err := s.Get(ctx, actor, tableID, authz.ActionRead); err != nil {
		return api.FieldConversionProgress{}, err
	}
	c, err := scanConversion(s.pool.QueryRow(ctx, `SELECT `+conversionColumns+` FROM deskdb.field_conversions
		WHERE field_id = $1 ORDER BY created_at DESC, id DESC LIMIT 1`, fieldID))
	if err != nil {
		return api.FieldConversionProgress{}, kernel.NotFound("field conversion")
	}
	return c.progress(), nil
}

// ----------------------------------------------------------------- expand

// rowCountOver reports whether the table has more than limit rows, without
// counting them all.
func rowCountOver(ctx context.Context, q db.Querier, t Table, limit int64) (bool, error) {
	var over bool
	err := q.QueryRow(ctx, `SELECT count(*) > $1 FROM (SELECT 1 FROM `+
		sqlbuilder.New().QualIdent(t.SchemaName, t.PhysicalName).Text()+` LIMIT $2) AS probe`,
		limit, limit+1).Scan(&over)
	if err != nil {
		return false, fmt.Errorf("tables: count records: %w", err)
	}
	return over, nil
}

// expandConversion starts a background conversion inside the transaction that
// holds the table lock: the new column, the trigger, the state row and the job.
func (s *Service) expandConversion(ctx context.Context, tx pgx.Tx, actor auth.Actor, t Table, field Field, plan conversion, planDefault []byte) (api.Field, error) {
	if err := refuseConverting(field); err != nil {
		return api.Field{}, err
	}
	newColumn := naming.ColumnName()
	id := kernel.NewID()
	table := sqlbuilder.New().QualIdent(t.SchemaName, t.PhysicalName).Text()
	add := "ALTER TABLE " + table + " ADD COLUMN " + sqlbuilder.New().Ident(newColumn).Text() + " " + plan.to.ColumnDefinition(plan.options)
	// The id is our own uuid, so it is safe in the trigger's argument list.
	trigger := "CREATE TRIGGER " + triggerName(id) + " AFTER INSERT OR UPDATE OF " + sqlbuilder.New().Ident(field.PhysicalName).Text() +
		" ON " + table + " FOR EACH ROW EXECUTE FUNCTION deskdb.conversion_note_write('" + id.String() + "')"

	kept, err := plan.withReadAs() // M8-P18
	if err != nil {
		return api.Field{}, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO deskdb.field_conversions
			(id, field_id, table_id, workspace_id, target_type, target_options, target_default, new_column, started_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		id, field.ID, t.ID, t.WorkspaceID, string(plan.to.ID()), kept, nullable(planDefault), newColumn, actor.UserID); err != nil {
		return api.Field{}, fmt.Errorf("tables: start field conversion: %w", err)
	}
	stmts := []string{add, trigger}
	if plan.to.Virtual() { // M8-P17: a link has no column
		stmts = stmts[1:]
	} else if err := s.lockTableOf(ctx, tx, t); err != nil {
		return api.Field{}, err
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return api.Field{}, fmt.Errorf("tables: expand field conversion: %w", err)
		}
	}
	jobID, err := s.background.kind.Enqueue(ctx, tx, conversionJobArgs{ConversionID: id})
	if err != nil {
		return api.Field{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE deskdb.field_conversions SET job_id = $2 WHERE id = $1`, id, jobID); err != nil {
		return api.Field{}, fmt.Errorf("tables: start field conversion: %w", err)
	}
	conv, err := loadConversion(ctx, tx, id, "")
	if err != nil {
		return api.Field{}, err
	}
	if err := s.conversionAudit(ctx, tx, audit.FieldConvertStart, conv, field.Name, &actor.UserID, ""); err != nil {
		return api.Field{}, err
	}
	if err := announceConversion(ctx, tx, conv); err != nil {
		return api.Field{}, err
	}
	// Readers of the table see the field is converting.
	if err := outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: t.WorkspaceID, Topic: outbox.TopicTable, Key: t.ID, Name: outbox.EventSchemaChanged,
	}); err != nil {
		return api.Field{}, err
	}
	p := conv.progress()
	field.Conversion = &p
	return s.fieldsToAPI([]Field{field})[0], nil
}

func triggerName(conversionID uuid.UUID) string {
	return "conv_" + strings.ReplaceAll(conversionID.String(), "-", "")
}

func nullable(raw []byte) any {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return raw
}

func (s *Service) conversionAudit(ctx context.Context, tx pgx.Tx, action audit.Action, c conversionRow, name string, actorID *uuid.UUID, reason string) error {
	details := map[string]any{"name": name, "type": c.TargetType}
	if reason != "" {
		details["reason"] = reason
	}
	return audit.Add(ctx, tx, audit.Entry{
		WorkspaceID: &c.WorkspaceID, ActorID: actorID, Action: action,
		ObjectType: "field", ObjectID: c.FieldID.String(),
		IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx), Details: details,
	})
}

// -------------------------------------------------------------- cancelling

// CancelFieldConversion stops a conversion that has not reached the swap and
// drops its new column. The field is as it was before the conversion.
func (s *Service) CancelFieldConversion(ctx context.Context, actor auth.Actor, fieldID uuid.UUID) (api.FieldConversionProgress, error) {
	var out api.FieldConversionProgress
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, tableOfField(ctx, tx, fieldID))
		if err != nil {
			return err
		}
		if _, err := s.authorize(ctx, tx, actor, t, authz.ActionSchemaEdit); err != nil {
			return err
		}
		field, ok := t.Field(fieldID)
		if !ok {
			return kernel.NotFound("field")
		}
		if field.Conversion == nil {
			return kernel.Conflict("This field is not being converted.")
		}
		conv, err := s.abandonTx(ctx, tx, field.Conversion.ID, conversionCancelled, "", &actor.UserID)
		if errors.Is(err, errConversionEnded) {
			return kernel.Conflict("The conversion already ended.")
		}
		if err != nil {
			return err
		}
		out = conv.progress()
		return nil
	})
	return out, err
}

// abandonTx ends a running conversion without the swap: it drops the trigger
// and the new column and records the end state. The caller holds the base lock.
// A conversion that already ended is left alone.
func (s *Service) abandonTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, state, reason string, actorID *uuid.UUID) (conversionRow, error) {
	// The state row first: a batch holds it FOR SHARE, so this waits for the
	// batch in flight, and a batch that starts later sees the new state.
	conv, err := loadConversion(ctx, tx, id, " FOR UPDATE")
	if err != nil {
		return conversionRow{}, err
	}
	if conv.State != conversionRunning {
		return conv, errConversionEnded
	}
	var baseID uuid.UUID
	var schema, physical, fieldName string
	err = tx.QueryRow(ctx, `
		SELECT b.id, b.schema_name, t.physical_name, coalesce(f.name, '')
		FROM deskdb.tables t JOIN deskdb.bases b ON b.id = t.base_id
		LEFT JOIN deskdb.fields f ON f.id = $2
		WHERE t.id = $1`, conv.TableID, conv.FieldID).Scan(&baseID, &schema, &physical, &fieldName)
	if err != nil {
		return conversionRow{}, fmt.Errorf("tables: end field conversion: %w", err)
	}
	if err := s.lockTable(ctx, tx, baseID, schema, physical); err != nil {
		return conversionRow{}, err
	}
	table := sqlbuilder.New().QualIdent(schema, physical).Text()
	for _, stmt := range []string{
		"DROP TRIGGER IF EXISTS " + triggerName(conv.ID) + " ON " + table,
		"ALTER TABLE " + table + " DROP COLUMN IF EXISTS " + sqlbuilder.New().Ident(conv.NewColumn).Text(),
		"DELETE FROM deskdb.field_conversion_dirty WHERE conversion_id = '" + conv.ID.String() + "'",
	} {
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return conversionRow{}, fmt.Errorf("tables: end field conversion: %w", err)
		}
	}
	if conv.TargetType == string(fieldtypes.Link) { // M8-P17
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.links WHERE field_id = $1`, conv.FieldID); err != nil {
			return conversionRow{}, fmt.Errorf("tables: end field conversion: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE deskdb.field_conversions
		SET state = $2, error = $3, finished_at = now(), updated_at = now()
		WHERE id = $1`, conv.ID, state, nilIfEmpty(reason)); err != nil {
		return conversionRow{}, fmt.Errorf("tables: end field conversion: %w", err)
	}
	conv.State, conv.Error = state, reason
	now := time.Now()
	conv.FinishedAt = &now
	action := audit.FieldConvertCancel
	if state == conversionFailed {
		action = audit.FieldConvertFail
	}
	if err := s.conversionAudit(ctx, tx, action, conv, fieldName, actorID, reason); err != nil {
		return conversionRow{}, err
	}
	if err := announceConversion(ctx, tx, conv); err != nil {
		return conversionRow{}, err
	}
	return conv, outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: conv.WorkspaceID, Topic: outbox.TopicTable, Key: conv.TableID, Name: outbox.EventSchemaChanged,
	})
}

func nilIfEmpty(text string) any {
	if text == "" {
		return nil
	}
	return text
}

// ----------------------------------------------------------------- the job

// errConversionStopped is returned by a job step that finds the conversion
// ended; errConversionEnded by abandonTx for a conversion that was over.
var (
	errConversionStopped = errors.New("tables: the conversion ended")
	errConversionEnded   = errors.New("tables: the conversion already ended")
)

// conversionRefused is a failure that a retry cannot fix: the swap found that
// the new type cannot replace the old one.
type conversionRefused struct{ reason string }

func (e conversionRefused) Error() string { return e.reason }

func (s *Service) runConversionJob(ctx context.Context, j jobs.Job[conversionJobArgs]) error {
	id := j.Args.ConversionID
	err := s.advanceConversion(ctx, id)
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		// The server is stopping; the queue hands the job back uncounted.
		return ctx.Err()
	case errors.Is(err, errConversionStopped):
		return jobs.Skip("The conversion was cancelled or has ended.")
	}
	var refused conversionRefused
	switch {
	case errors.As(err, &refused):
		if ferr := s.failConversion(ctx, id, refused.reason); ferr != nil {
			return ferr
		}
		return jobs.Permanent(err)
	case j.Attempt >= j.MaxAttempts:
		reason := fmt.Sprintf("The conversion gave up after %d attempts: %v", j.Attempt, err)
		if ferr := s.failConversion(ctx, id, reason); ferr != nil {
			return ferr
		}
		return jobs.Permanent(err)
	}
	// The queue retries with its backoff; say why meanwhile.
	_, _ = s.pool.Exec(ctx, `UPDATE deskdb.field_conversions SET error = $2, updated_at = now()
		WHERE id = $1 AND state = 'running'`, id, fmt.Sprintf("Attempt %d failed, retrying: %v", j.Attempt, err))
	return err
}

// failConversion rolls a conversion back and records why.
func (s *Service) failConversion(ctx context.Context, id uuid.UUID, reason string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var tableID uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT table_id FROM deskdb.field_conversions WHERE id = $1`, id).Scan(&tableID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return fmt.Errorf("tables: fail field conversion: %w", err)
		}
		baseID, err := baseOfTable(ctx, tx, tableID)
		if err != nil {
			return nil // the table is gone, and its conversion with it
		}
		if err := lockBase(ctx, tx, baseID); err != nil {
			return err
		}
		// The same table lock order as every schema change, trashed or not.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM deskdb.tables WHERE id = $1 FOR UPDATE`, tableID); err != nil {
			return fmt.Errorf("tables: fail field conversion: %w", err)
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "table:"+tableID.String()); err != nil {
			return fmt.Errorf("tables: lock: %w", err)
		}
		if _, err := s.abandonTx(ctx, tx, id, conversionFailed, reason, nil); err != nil && !errors.Is(err, errConversionEnded) {
			return err
		}
		return nil
	})
}

// failOrphanedConversions fails conversions whose job is gone, for example one
// that was dead-lettered by a worker that kept crashing.
func (s *Service) failOrphanedConversions(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `
		SELECT c.id FROM deskdb.field_conversions c
		WHERE c.state = 'running' AND c.created_at < now() - interval '1 minute'
		  AND NOT EXISTS (SELECT 1 FROM deskdb.jobs j
		                  WHERE j.id = c.job_id AND j.state IN ('queued', 'running', 'failed'))`)
	if err != nil {
		return fmt.Errorf("tables: find orphaned field conversions: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return fmt.Errorf("tables: find orphaned field conversions: %w", err)
	}
	for _, id := range ids {
		if err := s.failConversion(ctx, id, "The conversion job stopped and was not retried."); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------- contract
