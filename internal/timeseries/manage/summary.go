package manage

// M7-D14: summary tables. A summary keeps, per time bucket and series of a
// time series, the number of readings and chosen aggregates of its number
// fields, in a table of kind "summary" of the same base. DeskDB keeps it
// current (summary_refresh.go) and the aggregate API answers from it when it
// can do so exactly (internal/records, SummaryLookup).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/partition"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/timeseries"
)

// Aggregates a summary can keep of a number field.
const (
	AggMin   = "min"
	AggMax   = "max"
	AggAvg   = "avg"
	AggSum   = "sum"
	AggCount = "count"
	AggFirst = "first"
	AggLast  = "last"
)

var allAggregates = []string{AggMin, AggMax, AggAvg, AggSum, AggCount, AggFirst, AggLast}

// Buckets of a summary, finest first.
var summaryBuckets = []string{"minute", "hour", "day", "week", "month"}

// SeriesCol says which summary field holds a series field of the source.
type SeriesCol struct {
	Source uuid.UUID `json:"source"`
	Field  uuid.UUID `json:"field"`
}

// ValueCol says which summary fields hold the aggregates of a number field
// of the source, by aggregate name.
type ValueCol struct {
	Source uuid.UUID            `json:"source"`
	Cols   map[string]uuid.UUID `json:"cols"`
}

// Definition is what deskdb.summaries.definition holds: which field of the
// summary table stands for what.
type Definition struct {
	TimeField uuid.UUID   `json:"timeField"`
	Records   uuid.UUID   `json:"records"`
	Series    []SeriesCol `json:"series"`
	Values    []ValueCol  `json:"values"`
}

// Summary is a stored summary: its table, its source and its state.
type Summary struct {
	TableID, SourceID uuid.UUID
	Bucket            string
	Def               Definition
	CurrentUpTo       *time.Time
	RefreshedAt       *time.Time
	FrozenBefore      *time.Time
	State, Error      string
	Pending           int
}

// Options are what the summary and retention services need.
type Options struct {
	Pool   *pgxpool.Pool
	Tables *tables.Service
	Engine *partition.Engine
	Heavy  *jobs.Runner
	Queue  *jobs.Queue
	Now    func() time.Time
	Log    *slog.Logger
}

// Summaries defines, refreshes and deletes summary tables.
type Summaries struct {
	o       Options
	refresh jobs.Kind[refreshArgs]
	sweep   jobs.Kind[struct{}]
}

func (s *Summaries) now() time.Time {
	if s.o.Now != nil {
		return s.o.Now()
	}
	return time.Now()
}

// SummaryInput is what a person chooses for a new summary.
type SummaryInput struct {
	Name   string        `json:"name,omitempty" maxLength:"120" doc:"The summary table's name; '<source> by <bucket>' when empty."`
	Bucket string        `json:"bucket" enum:"minute,hour,day,week,month"`
	Series []uuid.UUID   `json:"seriesFieldIds,omitempty" maxItems:"8" doc:"Series fields of the source to keep as columns."`
	Values []SummaryPick `json:"values,omitempty" maxItems:"20"`
}

// SummaryPick names a number field and the aggregates to keep of it.
type SummaryPick struct {
	FieldID    uuid.UUID `json:"fieldId"`
	Aggregates []string  `json:"aggregates" enum:"min,max,avg,sum,count,first,last" minItems:"1"`
}

func floorBucket(bucket string, t time.Time) time.Time { return timeseries.FloorBucket(bucket, t) }

func addBuckets(bucket string, t time.Time, n int) time.Time {
	return timeseries.AddBuckets(bucket, t, n)
}

// ceilBucket is the start of the first bucket at or after t.
func ceilBucket(bucket string, t time.Time) time.Time {
	f := floorBucket(bucket, t)
	if f.Equal(t.UTC()) {
		return f
	}
	return addBuckets(bucket, f, 1)
}

func isNumberSource(f tables.Field) bool { return f.Type == fieldtypes.Number }

// numberOptions builds the options of a summary column that holds a value of
// a number field: the source's own for min, max, first and last, and a
// decimal one for sums, averages and counts.
func columnOptions(f tables.Field, agg string) json.RawMessage {
	switch agg {
	case AggMin, AggMax, AggFirst, AggLast:
		return f.Options
	case AggCount:
		return json.RawMessage(`{"format":"integer"}`)
	}
	var o struct {
		Precision int `json:"precision"`
	}
	_ = json.Unmarshal(f.Options, &o)
	p := o.Precision
	if agg == AggAvg {
		p = min(p+2, 10)
	}
	if agg == AggSum && fieldtypesInteger(f) {
		p = 0
	}
	return json.RawMessage(fmt.Sprintf(`{"format":"decimal","precision":%d}`, p))
}

func fieldtypesInteger(f tables.Field) bool {
	var o struct {
		Format string `json:"format"`
	}
	_ = json.Unmarshal(f.Options, &o)
	return o.Format == "" || o.Format == fieldtypes.FormatInteger
}

// Create defines a summary of a time series and makes its table. The first
// fill is queued.
func (s *Summaries) Create(ctx context.Context, actor auth.Actor, sourceID uuid.UUID, in SummaryInput) (tables.Table, error) {
	src, err := s.o.Tables.Get(ctx, actor, sourceID, authz.ActionSchemaEdit)
	if err != nil {
		return tables.Table{}, err
	}
	if !src.IsTimeSeries() {
		return tables.Table{}, kernel.Invalid("A summary is made from a time-series table.")
	}
	if !slices.Contains(summaryBuckets, in.Bucket) {
		return tables.Table{}, kernel.Invalid("Choose a bucket: minute, hour, day, week or month.")
	}
	tf, ok := src.TimeField()
	if !ok {
		return tables.Table{}, kernel.Invalid("The time series has no time field.")
	}
	taken := map[string]bool{}
	name := func(base string) string {
		n := base
		for i := 2; taken[strings.ToLower(n)]; i++ {
			n = fmt.Sprintf("%s %d", base, i)
		}
		taken[strings.ToLower(n)] = true
		return n
	}
	def := Definition{TimeField: kernel.NewID(), Records: kernel.NewID()}
	fields := []tables.NewField{{ID: def.TimeField, Name: name("Time"), Type: fieldtypes.DateTime, IsPrimary: true, Required: true}}
	var seriesIDs []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for _, id := range in.Series {
		f, ok := src.Field(id)
		if !ok || seen[id] || !slices.Contains(src.Storage.SeriesFieldIDs, id) {
			return tables.Table{}, kernel.Invalid("Choose series fields of the time series, each once.")
		}
		seen[id] = true
		nf := tables.NewField{ID: kernel.NewID(), Name: name(f.Name), Type: f.Type, Options: f.Options, PersonalData: f.PersonalData}
		fields = append(fields, nf)
		def.Series = append(def.Series, SeriesCol{Source: id, Field: nf.ID})
		seriesIDs = append(seriesIDs, nf.ID)
	}
	fields = append(fields, tables.NewField{ID: def.Records, Name: name("Records"), Type: fieldtypes.Number, Options: json.RawMessage(`{"format":"integer"}`)})
	seenValue := map[uuid.UUID]bool{}
	for _, pick := range in.Values {
		f, ok := src.Field(pick.FieldID)
		if !ok || !isNumberSource(f) || seenValue[f.ID] {
			return tables.Table{}, kernel.Invalid("Choose number fields of the time series, each once.")
		}
		seenValue[f.ID] = true
		want := map[string]bool{}
		for _, a := range pick.Aggregates {
			if !slices.Contains(allAggregates, a) {
				return tables.Table{}, kernel.Invalid("Choose from minimum, maximum, average, sum, count, first and last.")
			}
			want[a] = true
		}
		if want[AggAvg] { // an average is combined from its sum and count
			want[AggSum], want[AggCount] = true, true
		}
		vc := ValueCol{Source: f.ID, Cols: map[string]uuid.UUID{}}
		for _, a := range allAggregates {
			if !want[a] {
				continue
			}
			nf := tables.NewField{ID: kernel.NewID(), Name: name(f.Name + " (" + a + ")"), Type: fieldtypes.Number,
				Options: columnOptions(f, a), PersonalData: f.PersonalData}
			fields = append(fields, nf)
			vc.Cols[a] = nf.ID
		}
		def.Values = append(def.Values, vc)
	}
	label := strings.TrimSpace(in.Name)
	if label == "" {
		label = src.Name + " by " + in.Bucket
	}
	raw, err := json.Marshal(def)
	if err != nil {
		return tables.Table{}, err
	}
	storage := tables.Storage{Kind: tables.StorageSummary, TimeFieldID: &def.TimeField, SeriesFieldIDs: seriesIDs, SummaryOf: &sourceID}
	_ = tf
	created, err := s.o.Tables.CreateSummaryTable(ctx, actor, src.BaseID, label, storage, fields,
		func(ctx context.Context, tx pgx.Tx, t tables.Table) error {
			if _, err := tx.Exec(ctx, `
				INSERT INTO deskdb.summaries (table_id, source_id, bucket, definition, created_by)
				VALUES ($1, $2, $3, $4, $5)`, t.ID, sourceID, in.Bucket, raw, actor.UserID); err != nil {
				return fmt.Errorf("summary: store definition: %w", err)
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO deskdb.summary_dirty (summary_id, from_ts, to_ts) VALUES ($1, 'epoch', '9999-01-01')`, t.ID); err != nil {
				return err
			}
			if err := syncFlagsTx(ctx, tx, t.ID); err != nil {
				return err
			}
			vals := make([]map[string]any, 0, len(def.Values))
			for _, v := range def.Values {
				aggs := []string{}
				for _, a := range allAggregates {
					if _, ok := v.Cols[a]; ok {
						aggs = append(aggs, a)
					}
				}
				vals = append(vals, map[string]any{"fieldId": v.Source, "aggregates": aggs})
			}
			series := []uuid.UUID{}
			for _, c := range def.Series {
				series = append(series, c.Source)
			}
			if err := audit.Add(ctx, tx, audit.Entry{
				WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: audit.TableSummaryCreated,
				ObjectType: "table", ObjectID: t.ID.String(),
				Details: map[string]any{"baseId": t.BaseID, "sourceId": sourceID, "bucket": in.Bucket, "series": series, "values": vals},
			}); err != nil {
				return err
			}
			_, err := s.refresh.Enqueue(ctx, tx, refreshArgs{SummaryID: t.ID})
			return err
		})
	return created, err
}

// Delete moves a summary table to the trash. The source and its records are
// not touched.
func (s *Summaries) Delete(ctx context.Context, actor auth.Actor, tableID uuid.UUID) error {
	ctx = tables.WithSummaryWriter(ctx) // the right to change it is checked by Get
	t, err := s.o.Tables.Get(ctx, actor, tableID, authz.ActionSchemaEdit)
	if err != nil {
		return err
	}
	if !t.IsSummary() {
		return kernel.Invalid("This table is not a summary.")
	}
	if err := s.o.Tables.TrashSummaryTable(ctx, actor, tableID); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		src := uuid.Nil
		if t.Storage.SummaryOf != nil {
			src = *t.Storage.SummaryOf
		}
		return audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: audit.TableSummaryDeleted,
			ObjectType: "table", ObjectID: t.ID.String(), Details: map[string]any{"baseId": t.BaseID, "sourceId": src},
		})
	})
}

const summaryColumns = `s.table_id, s.source_id, s.bucket, s.definition, s.current_up_to, s.refreshed_at, s.frozen_before,
	s.state, coalesce(s.error, ''), (SELECT count(*) FROM deskdb.summary_dirty d WHERE d.summary_id = s.table_id)`

func scanSummary(r pgx.Row) (Summary, error) {
	var x Summary
	var raw []byte
	if err := r.Scan(&x.TableID, &x.SourceID, &x.Bucket, &raw, &x.CurrentUpTo, &x.RefreshedAt, &x.FrozenBefore, &x.State, &x.Error, &x.Pending); err != nil {
		return x, err
	}
	return x, json.Unmarshal(raw, &x.Def)
}

// Get reads a summary by its table.
func (s *Summaries) Get(ctx context.Context, tableID uuid.UUID) (Summary, error) {
	x, err := scanSummary(s.o.Pool.QueryRow(ctx, `SELECT `+summaryColumns+` FROM deskdb.summaries s WHERE s.table_id = $1`, tableID))
	if errors.Is(err, pgx.ErrNoRows) {
		return x, kernel.NotFound("summary")
	}
	return x, err
}

// Of lists the summaries made from a source table.
func (s *Summaries) Of(ctx context.Context, sourceID uuid.UUID) ([]Summary, error) {
	rows, err := s.o.Pool.Query(ctx, `
		SELECT `+summaryColumns+` FROM deskdb.summaries s JOIN deskdb.tables t ON t.id = s.table_id
		WHERE s.source_id = $1 AND t.deleted_at IS NULL ORDER BY s.created_at`, sourceID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Summary, error) { return scanSummary(r) })
}

// SourceTrashedTx refuses to trash a table that summaries are made from
// (tables.SummaryHook).
func (s *Summaries) SourceTrashedTx(ctx context.Context, tx pgx.Tx, t tables.Table) error {
	rows, err := tx.Query(ctx, `
		SELECT t.name FROM deskdb.summaries s JOIN deskdb.tables t ON t.id = s.table_id
		WHERE s.source_id = $1 AND t.deleted_at IS NULL ORDER BY t.name`, t.ID)
	if err != nil {
		return err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(names) == 0 {
		return err
	}
	return kernel.Conflict(fmt.Sprintf("Summary tables are made from this table: %s. Delete them first, or keep this table.", strings.Join(names, ", ")))
}

// SourceFieldTrashedTx removes the columns of the summaries that were made
// from a field, and what they hold (tables.SummaryHook). A series field of a
// time series cannot be trashed, so only number fields come here.
func (s *Summaries) SourceFieldTrashedTx(ctx context.Context, tx pgx.Tx, t tables.Table, f tables.Field) error {
	rows, err := tx.Query(ctx, `SELECT `+summaryColumns+` FROM deskdb.summaries s WHERE s.source_id = $1 FOR UPDATE OF s`, t.ID)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Summary, error) { return scanSummary(r) })
	if err != nil {
		return err
	}
	for _, sm := range list {
		var drop []uuid.UUID
		keep := sm.Def.Values[:0:0]
		for _, v := range sm.Def.Values {
			if v.Source != f.ID {
				keep = append(keep, v)
				continue
			}
			for _, id := range v.Cols {
				drop = append(drop, id)
			}
		}
		if len(drop) == 0 {
			continue
		}
		st, err := s.o.Tables.Load(ctx, sm.TableID)
		if err != nil {
			continue // a summary in the trash is dropped with its table
		}
		if err := s.o.Tables.RemoveSummaryFieldsTx(tables.WithSummaryWriter(ctx), tx, st, drop); err != nil {
			return err
		}
		sm.Def.Values = keep
		raw, _ := json.Marshal(sm.Def)
		if _, err := tx.Exec(ctx, `UPDATE deskdb.summaries SET definition = $2 WHERE table_id = $1`, sm.TableID, raw); err != nil {
			return err
		}
	}
	return nil
}

// markDirty adds the buckets that hold [from, to] to the summary's list.
func markDirty(ctx context.Context, tx pgx.Tx, summaryID uuid.UUID, bucket string, from, to time.Time) error {
	lo := floorBucket(bucket, from)
	hi := addBuckets(bucket, floorBucket(bucket, to), 1)
	_, err := tx.Exec(ctx, `INSERT INTO deskdb.summary_dirty (summary_id, from_ts, to_ts) VALUES ($1, $2, $3)`, summaryID, lo, hi)
	return err
}

// Collect is the outbox consumer: ingests, edits and deletes of a source mark
// their time ranges dirty and queue a refresh; changes of permissions and
// fields make the summary's flags follow the source's.
func (s *Summaries) Collect(ctx context.Context, events []outbox.Stored) error {
	type span struct {
		from, to time.Time
		all      bool
	}
	changed := map[uuid.UUID]*span{}
	flagTables, flagBases := map[uuid.UUID]bool{}, map[uuid.UUID]bool{}
	for _, ev := range events {
		switch ev.Name {
		case outbox.EventRecordsIngested, outbox.EventRecordsChanged:
			var p struct {
				TableID uuid.UUID   `json:"tableId"`
				IDs     []uuid.UUID `json:"ids"`
				From    time.Time   `json:"from"`
				To      time.Time   `json:"to"`
				Count   int         `json:"count"`
			}
			if err := json.Unmarshal(ev.Payload, &p); err != nil || p.TableID == uuid.Nil {
				p.TableID = ev.Key
			}
			sp := changed[p.TableID]
			if sp == nil {
				sp = &span{}
				changed[p.TableID] = sp
			}
			add := func(a, b time.Time) {
				if sp.from.IsZero() || a.Before(sp.from) {
					sp.from = a
				}
				if b.After(sp.to) {
					sp.to = b
				}
			}
			switch {
			case ev.Name == outbox.EventRecordsIngested && !p.From.IsZero():
				add(p.From, p.To)
			case len(p.IDs) > 0:
				for _, id := range p.IDs {
					add(timeOfID(id), timeOfID(id))
				}
			default:
				sp.all = true
			}
		case outbox.EventSchemaChanged:
			flagTables[ev.Key] = true
		case outbox.EventPermissionsChanged:
			flagBases[ev.Key] = true
		}
	}
	if len(changed) > 0 {
		ids := make([]uuid.UUID, 0, len(changed))
		for id := range changed {
			ids = append(ids, id)
		}
		// A summary in the trash is marked too: restored, it computes what
		// changed meanwhile before it answers again.
		rows, err := s.o.Pool.Query(ctx, `
			SELECT s.table_id, s.source_id, s.bucket, t.deleted_at IS NOT NULL FROM deskdb.summaries s JOIN deskdb.tables t ON t.id = s.table_id
			WHERE s.source_id = ANY($1)`, ids)
		if err != nil {
			return err
		}
		type hit struct {
			summary, source uuid.UUID
			bucket          string
			trashed         bool
		}
		hits, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (hit, error) {
			var h hit
			return h, r.Scan(&h.summary, &h.source, &h.bucket, &h.trashed)
		})
		if err != nil {
			return err
		}
		if len(hits) > 0 {
			err = pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
				for _, h := range hits {
					sp := changed[h.source]
					var err error
					if sp.all || sp.from.IsZero() {
						_, err = tx.Exec(ctx, `INSERT INTO deskdb.summary_dirty (summary_id, from_ts, to_ts) VALUES ($1, 'epoch', '9999-01-01')`, h.summary)
					} else {
						err = markDirty(ctx, tx, h.summary, h.bucket, sp.from, sp.to)
					}
					if err != nil {
						return err
					}
					if h.trashed {
						continue // the sweep queues its refresh once it is back
					}
					if err := s.enqueueRefresh(ctx, tx, h.summary); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
	}
	if len(flagTables) > 0 || len(flagBases) > 0 {
		return s.syncFlags(ctx, flagTables, flagBases)
	}
	return nil
}

// syncFlags makes the summaries of the changed tables and bases carry the
// hidden rules and personal flags of their sources' fields.
func (s *Summaries) syncFlags(ctx context.Context, tableIDs, baseIDs map[uuid.UUID]bool) error {
	var ts, bs []uuid.UUID
	for id := range tableIDs {
		ts = append(ts, id)
	}
	for id := range baseIDs {
		bs = append(bs, id)
	}
	rows, err := s.o.Pool.Query(ctx, `
		SELECT s.table_id FROM deskdb.summaries s JOIN deskdb.tables t ON t.id = s.source_id
		WHERE s.source_id = ANY($1) OR t.base_id = ANY($2)`, ts, bs)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, id := range ids {
		changed := false
		err := pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
			var err error
			changed, err = syncFlagsChangedTx(ctx, tx, id)
			return err
		})
		if err != nil {
			return err
		}
		_ = changed
	}
	return nil
}

// CurrentSummaries lists the summaries of a source that can answer exactly
// now: no range waits to be computed and the last refresh did not fail
// (records.SummaryProvider). It reads in the caller's transaction.
func (s *Summaries) CurrentSummaries(ctx context.Context, tx pgx.Tx, sourceID uuid.UUID) ([]records.SummaryRef, error) {
	rows, err := tx.Query(ctx, `SELECT `+summaryColumns+` FROM deskdb.summaries s JOIN deskdb.tables t ON t.id = s.table_id
		WHERE s.source_id = $1 AND t.deleted_at IS NULL AND s.state = 'current' AND s.current_up_to IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM deskdb.summary_dirty d WHERE d.summary_id = s.table_id)
		ORDER BY s.bucket DESC`, sourceID)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Summary, error) { return scanSummary(r) })
	if err != nil {
		return nil, err
	}
	out := make([]records.SummaryRef, 0, len(list))
	for _, x := range list {
		ref := records.SummaryRef{TableID: x.TableID, Bucket: x.Bucket, Time: x.Def.TimeField, Records: x.Def.Records,
			Series: map[uuid.UUID]uuid.UUID{}, Values: map[uuid.UUID]map[string]uuid.UUID{}}
		for _, c := range x.Def.Series {
			ref.Series[c.Source] = c.Field
		}
		for _, v := range x.Def.Values {
			ref.Values[v.Source] = v.Cols
		}
		out = append(out, ref)
	}
	return out, nil
}

// NewSummaries returns the summary service.
func NewSummaries(o Options) *Summaries { return &Summaries{o: o} }
