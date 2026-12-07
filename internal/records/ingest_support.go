package records

// M7-D13: what batch ingest (internal/timeseries/ingest) needs of the records
// package: the validation of one reading, the ids and partitions of a batch,
// the write with COPY, its change row and undo, and its one event.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/tables"
)

// IngestUndoLimit is the most readings of a batch whose ids are kept so that
// the change can be undone, and the most readings of a request on a table
// with per-record history.
const IngestUndoLimit = 1000

// Why a batch cannot be undone (deskdb.ingest_batches.note).
const (
	IngestNoteTooLarge  = "too_large"
	IngestNoteOverwrote = "overwrote"
)

// IngestRow is one validated reading.
type IngestRow struct{ p prepared }

// IngestShape describes the fields of a table as a batch is validated
// against them; a write refuses a table that changed since.
func IngestShape(t tables.Table) string {
	var sb strings.Builder
	for _, f := range t.Unrestricted().Fields {
		fmt.Fprintf(&sb, "%s|%s|%s|%s|%t;", f.ID, f.PhysicalName, f.Type, f.Options, f.Required)
	}
	// The fields the requester may use: a field hidden since the batch was
	// read makes the write refuse it.
	for _, f := range t.Fields {
		fmt.Fprintf(&sb, "v%s;", f.ID)
	}
	return sb.String()
}

// IngestPrepare validates the values of one reading, keyed by field id (each
// value raw JSON), with every rule of a record write: hidden fields,
// personal fields, required fields, defaults.
func (s *Service) IngestPrepare(t tables.Table, values map[string]any) (IngestRow, error) {
	// The values in canonical JSON serve the history of each reading and the
	// ids of a Dedupe table; without per-record history only the series
	// fields' are kept, so a batch does not hold every value twice.
	var canonical map[uuid.UUID]json.RawMessage
	if t.Storage.HistoryPerRecord || t.Storage.Dedupe {
		canonical = make(map[uuid.UUID]json.RawMessage, len(values))
	}
	v, links, _, err := s.prepareCreate(t, values, canonical)
	if canonical != nil && !t.Storage.HistoryPerRecord {
		for id := range canonical {
			if !slices.Contains(t.Storage.SeriesFieldIDs, id) {
				delete(canonical, id)
			}
		}
	}
	if err != nil {
		var inv *kernel.InvalidError
		if errors.As(err, &inv) && inv.Field == "" {
			// Name the field whose value is not valid.
			for key, raw := range values {
				id, perr := uuid.Parse(key)
				f, ok := t.Field(id)
				if perr != nil || !ok {
					continue
				}
				b, _ := json.Marshal(raw)
				if _, verr := s.mustType(f.Type).ValidateValue(f.Options, b); verr != nil {
					return IngestRow{}, kernel.InvalidWithCode(inv.Code, f.Name, inv.Reason)
				}
			}
		}
		return IngestRow{}, err
	}
	return IngestRow{p: prepared{values: v, links: links, canonical: canonical}}, nil
}

// IngestTime is the time a prepared reading carries.
func IngestTime(t tables.Table, r IngestRow) (time.Time, bool) { return timeOf(t, r.p) }

// IngestReference lists the ids a prepared reading holds in a field.
func (r IngestRow) Value(fieldID uuid.UUID) any { return r.p.values[fieldID] }

// IngestResult is what a batch did.
type IngestResult struct {
	Written  int
	Updated  int
	From, To time.Time
	ChangeID uuid.UUID
	// Undo is "" when the change can be undone, else IngestNote*.
	Note string
	// Warning is a warning for the client.
	Warning string
}

// IngestOptions are the hooks of the idempotency keys, run in the write's
// transaction.
type IngestOptions struct {
	// Claim runs first. It returns the result of an earlier request with the
	// same key, when there is one: then nothing is written.
	Claim func(ctx context.Context, tx pgx.Tx) (*IngestResult, error)
	// Done runs when the batch is written, to remember its result.
	Done func(ctx context.Context, tx pgx.Tx, r IngestResult) error
}

var errIngestReplay = errors.New("records: ingest replay")

// IngestCommit writes a batch of validated readings in one transaction. shape
// is IngestShape of the table the readings were validated against. It
// answers with the first result when Claim finds one.
func (s *Service) IngestCommit(ctx context.Context, actor auth.Actor, tableID uuid.UUID, shape string, rows []IngestRow, opt IngestOptions) (IngestResult, bool, error) {
	if s.series == nil {
		return IngestResult{}, false, kernel.Invalid("Time series tables are not available on this server.")
	}
	ctx, change := history.EnsureChange(ctx, history.KindCreate, tableID)
	prep := make([]prepared, len(rows))
	for i := range rows {
		prep[i] = rows[i].p
	}
	var result IngestResult
	var replay *IngestResult
	var preErr error
	// The ids and the range are made once the table is known (below); the
	// safety hook runs before the transaction.
	var pre tables.Table
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		pre, err = s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRecordWrite)
		return err
	}); err != nil {
		return result, false, err
	}
	if !pre.IsTimeSeries() {
		return result, false, kernel.Invalid("Batch ingest is for time series tables.")
	}
	if IngestShape(pre) != shape {
		return result, false, kernel.Conflict("The table was changed while the batch was read. Send it again.")
	}
	// Appending never destroys data, so only a table that replaces readings
	// counts a large batch as a large change for the safety snapshot.
	n := len(rows)
	if !pre.Storage.Dedupe {
		n = min(n, IngestUndoLimit)
	}
	if err := s.safeguard(ctx, actor, tableID, authz.ActionRecordWrite, n); err != nil {
		return result, false, err
	}
	prep, from, to, preErr := s.seriesIDs(ctx, pre, prep)
	if preErr != nil {
		return result, false, preErr
	}
	if moments := momentsOf(pre, prep); !s.series.CoversAt(pre.ID, moments) {
		if err := s.series.EnsureAt(ctx, pre, moments); err != nil {
			return result, false, err
		}
	}
	err := s.inSeriesTx(ctx, func(tx pgx.Tx) error {
		t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRecordWrite)
		if err != nil {
			return err
		}
		if IngestShape(t) != shape {
			return kernel.Conflict("The table was changed while the batch was read. Send it again.")
		}
		if opt.Claim != nil {
			if replay, err = opt.Claim(ctx, tx); err != nil {
				return err
			}
			if replay != nil {
				return errIngestReplay
			}
		}
		if err := s.checkReferences(ctx, tx, actor, t, prep); err != nil {
			return err
		}
		if err := s.seriesReady(t, prep); err != nil {
			return err
		}
		result = IngestResult{From: from, To: to, ChangeID: change.ID}
		if result.Written, result.Updated, err = s.copyReadings(ctx, tx, actor, t, prep); err != nil {
			return err
		}
		if err := s.ingestHistory(ctx, tx, actor, t, prep, &result); err != nil {
			return err
		}
		if err := announceIngestBatch(ctx, tx, actor, t, result); err != nil {
			return err
		}
		if opt.Done != nil {
			return opt.Done(ctx, tx, result)
		}
		return nil
	})
	if errors.Is(err, errIngestReplay) {
		return *replay, true, nil
	}
	if err != nil {
		return IngestResult{}, false, err
	}
	result.Warning = change.Warning()
	return result, false, nil
}

// copyReadings writes the readings with COPY through the partitioned parent.
// With Dedupe they go through a staging table and INSERT ... ON CONFLICT, so
// that the same reading sent twice stays one.
func (s *Service) copyReadings(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, rows []prepared) (written, updated int, err error) {
	fields := setFields(t, rows)
	cols := []string{colID, colCreatedBy, colUpdatedBy}
	empties := make([]any, len(fields))
	for i, f := range fields {
		cols = append(cols, f.PhysicalName)
		// A reading that does not set the column gets what an empty value is
		// stored as: NULL, or the column's own empty value. COPY has no
		// per-row DEFAULT, which insertStatement uses; the two agree because
		// a column with a default (a checkbox, a multi-select) has its empty
		// value as the default, and a field with a default of its own is
		// filled in by prepareCreate. TestEmptyParamIsTheColumnDefault
		// holds the types to it.
		empties[i], err = s.mustType(f.Type).Param(f.Options, json.RawMessage("null"))
		if err != nil {
			return 0, 0, fmt.Errorf("records: ingest: empty value of %s: %w", f.Name, err)
		}
	}
	var by any
	if actor.UserID != uuid.Nil {
		by = [16]byte(actor.UserID)
	}
	source := pgx.CopyFromSlice(len(rows), func(i int) ([]any, error) {
		r := rows[i]
		out := make([]any, 0, len(cols))
		out = append(out, [16]byte(r.id), by, by)
		for j, f := range fields {
			if v, ok := r.values[f.ID]; ok {
				out = append(out, v)
			} else {
				out = append(out, empties[j])
			}
		}
		return out, nil
	})
	target := pgx.Identifier{t.SchemaName, t.PhysicalName}
	if !t.Storage.Dedupe {
		n, err := tx.CopyFrom(ctx, target, cols, source)
		if err != nil {
			if need := insertFailed(t, err, rows); need != nil {
				return 0, 0, need
			}
			return 0, 0, fmt.Errorf("records: ingest: copy: %w", err)
		}
		return int(n), 0, nil
	}
	stage := "ingest_stage"
	if _, err := tx.Exec(ctx, "CREATE TEMP TABLE "+stage+" (LIKE "+target.Sanitize()+" INCLUDING DEFAULTS) ON COMMIT DROP"); err != nil {
		return 0, 0, fmt.Errorf("records: ingest: staging table: %w", err)
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{stage}, cols, source); err != nil {
		return 0, 0, fmt.Errorf("records: ingest: copy: %w", err)
	}
	// How many of the readings exist already: they are replaced. (RETURNING
	// cannot tell on a partitioned table.) Two batches that replace the same
	// readings take turns, or both would count them as new.
	if err := lockDedupe(ctx, tx, t); err != nil {
		return 0, 0, err
	}
	lo, hi := rows[0].id, rows[0].id
	for _, r := range rows[1:] {
		if bytes.Compare(r.id[:], lo[:]) < 0 {
			lo = r.id
		}
		if bytes.Compare(r.id[:], hi[:]) > 0 {
			hi = r.id
		}
	}
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+stage+" s WHERE EXISTS (SELECT 1 FROM "+target.Sanitize()+
		" t WHERE t.id = s.id AND t.id BETWEEN $1 AND $2)", lo, hi).Scan(&updated); err != nil {
		if need := insertFailed(t, err, rows); need != nil {
			return 0, 0, need
		}
		return 0, 0, fmt.Errorf("records: ingest: count replaced: %w", err)
	}
	b := sqlbuilder.New().SQL("INSERT INTO ").QualIdent(t.SchemaName, t.PhysicalName).SQL(" (")
	for i, c := range cols {
		if i > 0 {
			b.SQL(", ")
		}
		b.Ident(c)
	}
	b.SQL(") SELECT ")
	for i, c := range cols {
		if i > 0 {
			b.SQL(", ")
		}
		b.Ident(c)
	}
	b.SQL(" FROM ").Ident(stage)
	onConflict(b, t, fields)
	sql, args := b.Build()
	if _, err := tx.Exec(ctx, sql, args...); err != nil {
		if need := insertFailed(t, err, rows); need != nil {
			return 0, 0, need
		}
		return 0, 0, fmt.Errorf("records: ingest: upsert: %w", err)
	}
	written = len(rows) - updated
	return written, updated, nil
}

// ingestHistory writes what the batch keeps for undo and the change view:
// the history of each reading on a table with per-record history, else one
// change row (and the ids, for a small batch).
func (s *Service) ingestHistory(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, rows []prepared, r *IngestResult) error {
	source := history.SourceFrom(ctx)
	var ids []uuid.UUID
	note := ""
	if r.Updated > 0 {
		// Readings that existed were replaced: undoing the batch would
		// delete them, with or without per-record history.
		note = IngestNoteOverwrote
	}
	if t.Storage.HistoryPerRecord {
		if err := s.recordCreated(ctx, tx, actor, source, t.Unrestricted(), rows); err != nil {
			return err
		}
	} else {
		c := history.CurrentChange(ctx)
		var actorID, tokenID any
		if actor.UserID != uuid.Nil {
			actorID = actor.UserID
		}
		if actor.TokenID != uuid.Nil {
			tokenID = actor.TokenID
		}
		c.Fill(history.KindCreate, t.ID)
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.changes (id, workspace_id, base_id, table_id, actor_id, token_id, source, kind, record_count, state)
			VALUES ($1, $2, $3, $4, $5, $6, $7, 'create', $8, 'done')`,
			c.ID, t.WorkspaceID, t.BaseID, t.ID, actorID, tokenID, sourceOf(ctx), len(rows)); err != nil {
			return fmt.Errorf("records: ingest: change: %w", err)
		}
		switch {
		case note != "":
		case len(rows) > IngestUndoLimit:
			note = IngestNoteTooLarge
		default:
			ids = make([]uuid.UUID, len(rows))
			for i := range rows {
				ids[i] = rows[i].id
			}
		}
	}
	r.Note = note
	_, err := tx.Exec(ctx, `
		INSERT INTO deskdb.ingest_batches (change_id, base_id, table_id, records, updated, time_from, time_to, ids, note)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		r.ChangeID, t.BaseID, t.ID, len(rows), r.Updated, r.From, r.To, ids, note)
	if err != nil {
		return fmt.Errorf("records: ingest: batch: %w", err)
	}
	return nil
}

// announceIngestBatch writes the audit entry and the one records.ingested
// event of a batch.
func announceIngestBatch(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, r IngestResult) error {
	var actorID *uuid.UUID
	if actor.UserID != uuid.Nil {
		actorID = &actor.UserID
	}
	if err := audit.Add(ctx, tx, audit.Entry{
		WorkspaceID: &t.WorkspaceID, ActorID: actorID, Action: audit.RecordsCreate,
		ObjectType: "table", ObjectID: t.ID.String(),
		IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
		Details: map[string]any{"count": r.Written + r.Updated, "ingest": true},
	}); err != nil {
		return err
	}
	payload := map[string]any{
		"tableId": t.ID, "count": r.Written + r.Updated, "from": r.From, "to": r.To, "changeId": r.ChangeID,
		"kind": "upsert", "change": outbox.ChangeCreate,
	}
	if err := outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: t.WorkspaceID, Topic: outbox.TopicRecords, Key: t.ID, Name: outbox.EventRecordsIngested, Payload: payload,
	}); err != nil {
		return err
	}
	return outbox.InvalidateTableData(ctx, tx, t.WorkspaceID, t.BaseID, t.ID)
}

// ingestNets gives the nets of a batch that kept only its ids: each reading
// was created, nothing more is known. ok is false for any other change.
func (s *Service) ingestNets(ctx context.Context, tx pgx.Tx, changeID uuid.UUID) ([]*recNet, bool, error) {
	var table uuid.UUID
	var ids []uuid.UUID
	err := tx.QueryRow(ctx, `SELECT table_id, ids FROM deskdb.ingest_batches WHERE change_id = $1 AND ids IS NOT NULL`, changeID).Scan(&table, &ids)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("records: undo: ingest batch: %w", err)
	}
	out := make([]*recNet, len(ids))
	for i, id := range ids {
		out[i] = &recNet{key: recKey{table: table, record: id}, firstAction: historyCreate, lastAction: historyCreate, fields: map[uuid.UUID]*fieldNet{}}
	}
	return out, true, nil
}

// ingestVerdict says whether a change without history entries is a batch
// that can be undone from its ids, and when it is a batch that cannot, why.
func (s *Service) ingestVerdict(ctx context.Context, q db.Querier, c *changeRow) (undoable bool, why string) {
	var has bool
	var note string
	err := q.QueryRow(ctx, `SELECT ids IS NOT NULL, note FROM deskdb.ingest_batches WHERE change_id = $1`, c.ID).Scan(&has, &note)
	if err != nil {
		return false, ""
	}
	switch {
	case has:
		return true, ""
	case note == IngestNoteTooLarge:
		return false, fmt.Sprintf("This batch of %d readings is too large to undo: only batches of up to %d readings keep what undo needs. Delete the readings by their time range instead.", c.RecordCount, IngestUndoLimit)
	case note == IngestNoteOverwrote:
		return false, "This batch replaced readings that already existed, so it cannot be undone."
	}
	return false, ""
}

// countExistingReadings counts how many of the readings already exist: a
// write to a table with Dedupe replaces them.
func countExistingReadings(ctx context.Context, tx pgx.Tx, t tables.Table, ids []uuid.UUID) (int, error) {
	var n int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+pgx.Identifier{t.SchemaName, t.PhysicalName}.Sanitize()+" WHERE id = ANY($1)", ids).Scan(&n); err != nil {
		return 0, fmt.Errorf("records: count existing readings: %w", err)
	}
	return n, nil
}

// markOverwrote remembers that the change replaced readings that existed, so
// that the change view refuses to undo it (an undo would delete them).
func markOverwrote(ctx context.Context, tx pgx.Tx, t tables.Table, replaced, records int) error {
	c := history.CurrentChange(ctx)
	if c == nil || replaced == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO deskdb.ingest_batches (change_id, base_id, table_id, records, updated, note)
		VALUES ($1, $2, $3, $4, $5, 'overwrote')
		ON CONFLICT (change_id) DO UPDATE SET records = ingest_batches.records + EXCLUDED.records,
			updated = ingest_batches.updated + EXCLUDED.updated, note = 'overwrote'`,
		c.ID, t.BaseID, t.ID, records, replaced); err != nil {
		return fmt.Errorf("records: mark overwrote: %w", err)
	}
	return nil
}

// overwroteWhy says why a change that replaced readings cannot be undone, or
// "" for any other change.
func overwroteWhy(ctx context.Context, q db.Querier, changeID uuid.UUID) string {
	var note string
	if err := q.QueryRow(ctx, `SELECT note FROM deskdb.ingest_batches WHERE change_id = $1`, changeID).Scan(&note); err != nil || note != IngestNoteOverwrote {
		return ""
	}
	return "This change replaced readings that already existed, so it cannot be undone."
}

// lockDedupe serialises the writers of one table with Dedupe until the end of
// the transaction, so that the count of replaced readings is exact under READ
// COMMITTED.
func lockDedupe(ctx context.Context, tx pgx.Tx, t tables.Table) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('deskdb.dedupe:' || $1::text, 0))`, t.ID.String()); err != nil {
		return fmt.Errorf("records: dedupe lock: %w", err)
	}
	return nil
}
