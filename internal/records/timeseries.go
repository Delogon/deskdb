package records

// M7-D07: what the records of a time series table do differently. Their ids
// are made from their time (never by the client or the column default), the
// partitions a write needs exist before the write transaction starts,
// conditions and sorts on the time field also bound the id so PostgreSQL
// prunes partitions, the default order is newest first, history may be off,
// and a batch announces itself with one records.ingested event.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/timeseries"
)

// TimeSeries is what the write path needs of the time series module
// (internal/timeseries/manage): the accepted range of times and the
// partitions.
type TimeSeries interface {
	// Check refuses a time outside the range a reading may have.
	Check(ctx context.Context, t time.Time) error
	// CoversAt reports whether the known partitions of a table contain
	// every one of moments, without reading anything.
	CoversAt(tableID uuid.UUID, moments []time.Time) bool
	// EnsureAt makes the partitions that contain moments, and no others,
	// outside any transaction.
	EnsureAt(ctx context.Context, t tables.Table, moments []time.Time) error
	// EnsureAtTx makes them inside tx, for writes in a transaction they do
	// not own.
	EnsureAtTx(ctx context.Context, tx pgx.Tx, t tables.Table, moments []time.Time) error
}

// SetTimeSeries wires the time series module.
func (s *Service) SetTimeSeries(ts TimeSeries) { s.series = ts }

// needPartitions is returned from inside a write transaction when the
// partitions of the write's range are not known to exist. The writer rolls
// back, makes them, and runs the transaction once more.
type needPartitions struct {
	t       tables.Table
	moments []time.Time
}

func (e needPartitions) Error() string { return "records: the partitions of the write are missing" }

// inSeriesTx runs fn in a write transaction; when fn finds partitions
// missing, it makes them outside any transaction and runs fn once more.
func (s *Service) inSeriesTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	err := s.inTx(ctx, fn)
	var need needPartitions
	if !errors.As(err, &need) || s.series == nil {
		return err
	}
	if err := s.series.EnsureAt(ctx, need.t, need.moments); err != nil {
		return err
	}
	err = s.inTx(ctx, fn)
	if errors.As(err, &need) {
		return fmt.Errorf("records: the partitions of the write were not ready: %w", err)
	}
	return err
}

// timeOf reads the time a prepared reading carries.
func timeOf(t tables.Table, row prepared) (time.Time, bool) {
	if t.Storage.TimeFieldID == nil {
		return time.Time{}, false
	}
	switch v := row.values[*t.Storage.TimeFieldID].(type) {
	case time.Time:
		return v, true
	case *time.Time:
		if v != nil {
			return *v, true
		}
	}
	return time.Time{}, false
}

// seriesIDs gives each prepared reading its id, made from its time (and, with
// Dedupe, its series values), and returns the time range the rows cover.
// With Dedupe, readings of the same id in one batch become one: the last one
// wins, as a later write would.
func (s *Service) seriesIDs(ctx context.Context, t tables.Table, rows []prepared) ([]prepared, time.Time, time.Time, error) {
	if s.series == nil {
		return nil, time.Time{}, time.Time{}, kernel.Invalid("Time series tables are not available on this server.")
	}
	var from, to time.Time
	index := make(map[uuid.UUID]int, len(rows))
	out := rows[:0:0]
	for i := range rows {
		tm, ok := timeOf(t, rows[i])
		if !ok {
			return nil, from, to, kernel.Invalid("Every reading of a time series needs its time.")
		}
		if err := s.series.Check(ctx, tm); err != nil {
			return nil, from, to, err
		}
		id := timeseries.NewID(tm)
		if t.Storage.Dedupe {
			series := make([]any, len(t.Storage.SeriesFieldIDs))
			for j, fid := range t.Storage.SeriesFieldIDs {
				if raw, ok := rows[i].canonical[fid]; ok {
					series[j] = raw
				}
			}
			id = timeseries.IDForSeries(tm, series)
		}
		rows[i].id = id
		if j, dup := index[id]; dup {
			out[j] = rows[i]
		} else {
			index[id] = len(out)
			out = append(out, rows[i])
		}
		if from.IsZero() || tm.Before(from) {
			from = tm
		}
		if tm.After(to) {
			to = tm
		}
	}
	return out, from, to, nil
}

// momentsOf lists the days the readings fall on (UTC, oldest first, each
// once): the partitions a write needs are the ones that contain these, not
// every one between the first and the last.
func momentsOf(t tables.Table, rows []prepared) []time.Time {
	seen := make(map[time.Time]struct{}, 8)
	var out []time.Time
	for _, row := range rows {
		tm, ok := timeOf(t, row)
		if !ok {
			continue
		}
		day := tm.UTC().Truncate(24 * time.Hour)
		if _, dup := seen[day]; !dup {
			seen[day] = struct{}{}
			out = append(out, day)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out
}

// seriesReady refuses, with needPartitions, a write whose readings the known
// partitions do not cover.
func (s *Service) seriesReady(t tables.Table, rows []prepared) error {
	moments := momentsOf(t, rows)
	if s.series.CoversAt(t.ID, moments) {
		return nil
	}
	return needPartitions{t: t, moments: moments}
}

// insertFailed maps an insert into a partition that does not exist to
// needPartitions.
func insertFailed(t tables.Table, err error, rows []prepared) error {
	if t.IsTimeSeries() && timeseries.IsMissingPartition(err) {
		return needPartitions{t: t, moments: momentsOf(t, rows)}
	}
	return nil
}

// onConflict is the clause that makes a write of a reading that exists
// change it: one record per time and series (Dedupe).
func onConflict(b *sqlbuilder.Builder, t tables.Table, fields []tables.Field) {
	if !t.IsTimeSeries() || !t.Storage.Dedupe {
		return
	}
	b.SQL(" ON CONFLICT (").Ident(colID).SQL(") DO UPDATE SET ").Ident(colUpdatedBy).SQL(" = EXCLUDED.").Ident(colUpdatedBy)
	for _, f := range fields {
		b.SQL(", ").Ident(f.PhysicalName).SQL(" = EXCLUDED.").Ident(f.PhysicalName)
	}
}

// timeDefault fills in the time of a new reading that does not name it:
// now. It reports whether it did.
func timeDefault(t tables.Table, f tables.Field, values map[uuid.UUID]any, canonicals map[uuid.UUID]json.RawMessage) bool {
	if !t.IsTimeField(f.ID) {
		return false
	}
	now := time.Now().UTC()
	values[f.ID] = now
	if canonicals != nil {
		canonicals[f.ID], _ = json.Marshal(now.Format(time.RFC3339Nano))
	}
	return true
}

// refuseTimeChange refuses a patch that changes the time of a reading.
func refuseTimeChange(t tables.Table, values map[string]any) error {
	if !t.IsTimeSeries() || t.Storage.TimeFieldID == nil {
		return nil
	}
	if _, ok := values[t.Storage.TimeFieldID.String()]; ok {
		return kernel.Invalid("The time of a reading cannot be changed. Delete it and add a new one.")
	}
	return nil
}

// keepsHistory reports whether writes to t keep per-record history: always
// on a standard table, by the table's setting on a time series, and always
// for a write through MCP, so that every agent change stays undoable.
func keepsHistory(ctx context.Context, t tables.Table, source history.Source) bool {
	if !t.IsTimeSeries() || t.Storage.HistoryPerRecord {
		return true
	}
	return source == history.SourceMCP || auth.ChannelFrom(ctx) == auth.ChannelMCP
}

type noWriteHookKey struct{}

// withoutWriteHook marks writes whose write hook stays silent: a batch of
// readings, which automations hear of as one records.ingested event.
func withoutWriteHook(ctx context.Context) context.Context {
	return context.WithValue(ctx, noWriteHookKey{}, true)
}

func writeHookOff(ctx context.Context) bool { return ctx.Value(noWriteHookKey{}) != nil }

// isIngest reports a create of more than one reading of a time series: it is
// announced with one records.ingested event, not per record.
func isIngest(t tables.Table, n int) bool { return t.IsTimeSeries() && n > 1 }

// announceIngest writes the one event of a batch of new readings.
func announceIngest(ctx context.Context, tx pgx.Tx, t tables.Table, rows []prepared) error {
	var from, to time.Time
	for _, row := range rows {
		if tm, ok := timeOf(t, row); ok {
			if from.IsZero() || tm.Before(from) {
				from = tm
			}
			if tm.After(to) {
				to = tm
			}
		}
	}
	payload := map[string]any{
		"tableId": t.ID, "count": len(rows), "from": from, "to": to,
		// The fields of records.changed, so a reader of that event reads
		// this one as a change of the table without ids.
		"kind": "upsert", "change": outbox.ChangeCreate,
	}
	if id, ok := history.ChangeFrom(ctx); ok {
		payload["changeId"] = id
	} else if c := history.CurrentChange(ctx); c != nil {
		payload["changeId"] = c.ID
	}
	if err := outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: t.WorkspaceID, Topic: outbox.TopicRecords, Key: t.ID, Name: outbox.EventRecordsIngested, Payload: payload,
	}); err != nil {
		return err
	}
	return outbox.InvalidateTableData(ctx, tx, t.WorkspaceID, t.BaseID, t.ID)
}

// ------------------------------------------------------------- reading

// timeRangeOnID is the id range that a condition on the time field of a time
// series implies, or "" when it implies none. It is added next to the
// condition, never instead of it: the condition stays exact (the time column
// keeps microseconds, the id milliseconds), and the id range lets PostgreSQL
// prune partitions and use the primary key.
func timeRangeOnID(b *sqlbuilder.Builder, t tables.Table, field tables.Field, op fieldtypes.Operator, raw json.RawMessage) string {
	if !t.IsTimeField(field.ID) || fieldtypes.IsNull(raw) {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	at, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return ""
	}
	id := column(t, colID)
	lower := func() string { return id + " >= " + b.Placeholder(timeseries.Floor(at)) }
	// Every reading at or before at has an id below the floor of the next
	// millisecond.
	upper := func() string { return id + " < " + b.Placeholder(timeseries.Floor(at.Add(time.Millisecond))) }
	switch op {
	case fieldtypes.OpGte, fieldtypes.OpGt:
		return lower()
	case fieldtypes.OpLt, fieldtypes.OpLte:
		return upper()
	case fieldtypes.OpEq:
		return "(" + lower() + " AND " + upper() + ")"
	}
	return ""
}

// idRange bounds a list of ids of a time series by its lowest and highest
// id, for a statement that reads them with "= ANY": PostgreSQL does not prune
// partitions by an array parameter, but does by a range. It is "" on a
// standard table.
func idRange(b *sqlbuilder.Builder, t tables.Table, ids []uuid.UUID) string {
	if !t.IsTimeSeries() || len(ids) == 0 {
		return ""
	}
	lo, hi := ids[0], ids[0]
	for _, id := range ids[1:] {
		if bytes.Compare(id[:], lo[:]) < 0 {
			lo = id
		}
		if bytes.Compare(id[:], hi[:]) > 0 {
			hi = id
		}
	}
	return " AND " + column(t, colID) + " BETWEEN " + b.Placeholder(lo) + " AND " + b.Placeholder(hi)
}

// timeSortsOnID reports a sort key that orders by the id: a sort on the time
// field of a time series. Readings of the same millisecond are then in id
// order, not in microsecond order.
func timeSortsOnID(t tables.Table, field tables.Field) bool { return t.IsTimeField(field.ID) }

// defaultSort is the order of a time series without a sort of its own: newest
// first.
func defaultSort(t tables.Table) (sortKey, bool) {
	if !t.IsTimeSeries() {
		return sortKey{}, false
	}
	f, _ := t.TimeField()
	return sortKey{field: f, onID: true}, true
}

// ------------------------------------------------------------- references

// attachReferences names the record each reference field of the records
// points at: its label, "deleted" when it is gone or in the trash, or
// "hidden" when the reader may not read its table. The reader is the actor of
// ctx; without one (a share link) every target is hidden.
func (s *Service) attachReferences(ctx context.Context, q interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, t tables.Table, records []api.Record) error {
	if !t.IsTimeSeries() || len(records) == 0 {
		return nil
	}
	for _, f := range t.Fields {
		if f.Type != fieldtypes.Reference {
			continue
		}
		target, ok := fieldtypes.ReferenceTarget(f.Options)
		if !ok {
			continue
		}
		var ids []uuid.UUID
		seen := map[uuid.UUID]bool{}
		for _, r := range records {
			if v, ok := r.Values[f.ID.String()].(string); ok {
				if id, err := uuid.Parse(v); err == nil && !seen[id] {
					seen[id] = true
					ids = append(ids, id)
				}
			}
		}
		if len(ids) == 0 {
			continue
		}
		labels, readable, err := s.referenceLabels(ctx, q, target, ids)
		if err != nil {
			return err
		}
		for i := range records {
			v, ok := records[i].Values[f.ID.String()].(string)
			if !ok {
				continue
			}
			id, err := uuid.Parse(v)
			if err != nil {
				continue
			}
			ref := api.ReferenceTarget{ID: id, State: "hidden"}
			if readable {
				if label, ok := labels[id]; ok {
					ref.State, ref.Label = "ok", label
				} else {
					ref.State = "deleted"
				}
			}
			if records[i].References == nil {
				records[i].References = map[string]api.ReferenceTarget{}
			}
			records[i].References[f.ID.String()] = ref
		}
	}
	return nil
}

// referenceLabels reads the labels of records of the target table, when the
// actor of ctx may read it.
func (s *Service) referenceLabels(ctx context.Context, q interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, targetID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]string, bool, error) {
	actor, ok := auth.ActorFrom(ctx)
	if !ok || actor.UserID == uuid.Nil {
		return nil, false, nil
	}
	target, err := s.tables.Get(ctx, actor, targetID, authz.ActionRead)
	if err != nil {
		// Gone, in the trash, or not readable: nothing is told.
		return nil, false, nil
	}
	labels, err := s.Labels(ctx, q, target, ids)
	if err != nil {
		return nil, false, err
	}
	return labels, true, nil
}

// checkReferences refuses reference values that name no live record of the
// target table, or a table the actor may not read.
func (s *Service) checkReferences(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, rows []prepared) error {
	if !t.IsTimeSeries() {
		return nil
	}
	for _, f := range t.Unrestricted().Fields {
		if f.Type != fieldtypes.Reference {
			continue
		}
		var ids []uuid.UUID
		seen := map[uuid.UUID]bool{}
		for _, row := range rows {
			if id, ok := row.values[f.ID].(uuid.UUID); ok && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			continue
		}
		targetID, _ := fieldtypes.ReferenceTarget(f.Options)
		var target tables.Table
		var err error
		if actor.UserID == uuid.Nil {
			target, err = s.tables.LoadWithSchemaLock(ctx, tx, targetID)
		} else {
			target, err = s.tables.Get(ctx, actor, targetID, authz.ActionRead)
		}
		if err != nil {
			return kernel.Invalid(fmt.Sprintf("The field \"%s\" points at a table you cannot read.", f.Name))
		}
		b := sqlbuilder.New().SQL("SELECT count(*) FROM ").QualIdent(target.SchemaName, target.PhysicalName).
			SQL(" WHERE ").SQL(column(target, colID)).SQL(" = ANY(").Param(ids).SQL(")")
		sql, args := b.Build()
		var n int
		if err := tx.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			return fmt.Errorf("records: check references: %w", err)
		}
		if n != len(ids) {
			return kernel.Invalid(fmt.Sprintf("The field \"%s\" names a record that does not exist.", f.Name))
		}
	}
	return nil
}

// checkUpdatedReferences is checkReferences for grouped updates.
func (s *Service) checkUpdatedReferences(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, groups []*updateGroup) error {
	if !t.IsTimeSeries() {
		return nil
	}
	var rows []prepared
	for _, g := range groups {
		rows = append(rows, g.rows...)
	}
	return s.checkReferences(ctx, tx, actor, t, rows)
}

// announceCreated records the audit event of new records and tells the
// listeners: one records.ingested event for a batch of readings, the usual
// records.changed otherwise.
func (s *Service) announceCreated(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, rows []prepared, ids []uuid.UUID) error {
	if !isIngest(t, len(rows)) {
		return s.announce(ctx, tx, actor, t, audit.RecordsCreate, "upsert", ids)
	}
	var actorID *uuid.UUID
	if actor.UserID != uuid.Nil {
		actorID = &actor.UserID
	}
	if err := audit.Add(ctx, tx, audit.Entry{
		WorkspaceID: &t.WorkspaceID, ActorID: actorID, Action: audit.RecordsCreate,
		ObjectType: "table", ObjectID: t.ID.String(),
		IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
		Details: map[string]any{"count": len(ids)},
	}); err != nil {
		return err
	}
	return announceIngest(ctx, tx, t, rows)
}

// Explain is PostgreSQL's plan, run with EXPLAIN (ANALYZE), of the first page
// of q on a table, or with byID of reading those records by id: what a person
// can check partition pruning and index use with. The caller needs read
// access.
func (s *Service) Explain(ctx context.Context, actor auth.Actor, tableID uuid.UUID, q Query, byID []uuid.UUID) (string, error) {
	var plan strings.Builder
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRead)
		if err != nil {
			return err
		}
		if q.collation, err = s.collationFor(ctx, t); err != nil {
			return err
		}
		var sql string
		var args []any
		if byID != nil {
			sql, args, _, err = loadStatement(t, dataFields(t.Fields), byID, q.collation)
		} else {
			var c compiled
			limit := q.Limit
			if limit <= 0 {
				limit = defaultPage
			}
			c, err = s.compile(t, q, limit, nil)
			sql, args = c.sql, c.args
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF, SUMMARY OFF) "+sql, args...)
		if err != nil {
			return err
		}
		lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		plan.WriteString(strings.Join(lines, "\n"))
		return nil
	})
	return plan.String(), err
}
