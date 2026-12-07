package convert

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/partition"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/timeseries"
	"github.com/Delogon/deskdb/internal/timeseries/manage"
)

// ConversionRequest is what the pre-flight and the start are asked with. A conversion
// to standard needs none of the fields.
type ConversionRequest struct {
	TimeFieldID    *uuid.UUID  `json:"timeFieldId,omitempty" doc:"The date and time field every record's time comes from. Empty: the pre-flight proposes one."`
	Width          string      `json:"width,omitempty" doc:"day, week, month or year. Empty: the pre-flight proposes one from the span and density of the data."`
	SeriesFieldIDs []uuid.UUID `json:"seriesFieldIds,omitempty" maxItems:"8" doc:"What a record is a reading of: text, single select, whole number fields."`
	// HistoryPerRecord keeps the per-record history after the conversion
	// (off by default on a time series).
	HistoryPerRecord bool `json:"historyPerRecord,omitempty"`
}

// ConversionStart is a ConversionRequest confirmed by typing the table's name.
type ConversionStart struct {
	ConversionRequest
	TypedName string `json:"typedName" minLength:"1" maxLength:"200" doc:"The table's name, typed by the person to confirm."`
}

// ConversionBlocker is one thing the person has to change before the conversion.
type ConversionBlocker struct {
	// Kind is a stable name the screen turns into words.
	Kind     string      `json:"kind" enum:"not_convertible,running,no_time_field,time_field,series_field,unique_field,link_field,lookup_field,auto_number_field,reference_field,linked_from,referenced_from,embedding_field,field_conversion,summaries,empty_times,out_of_range_times,trash_times,too_many_partitions"`
	Text     string      `json:"text"`
	FieldIDs []uuid.UUID `json:"fieldIds,omitempty"`
	// Names are the names of the fields or tables concerned. Never a value.
	Names []string `json:"names,omitempty"`
	Count int64    `json:"count,omitempty"`
}

// ConversionNote is one thing that will be different after the conversion.
type ConversionNote struct {
	Kind string `json:"kind" enum:"new_ids,time_fixed,no_links,no_unique,history_off,history_on,counts_estimated,kanban_views,limits_lifted,large_table,beyond_tested"`
	Text string `json:"text"`
	// Names are view names for kanban_views.
	Names []string `json:"names,omitempty"`
}

// ConversionFieldChoice is a field the dialog can offer.
type ConversionFieldChoice struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// ConversionPreflight is what a conversion would do and need.
type ConversionPreflight struct {
	Direction string              `json:"direction" enum:"to_time_series,to_standard"`
	TableID   uuid.UUID           `json:"tableId"`
	TableName string              `json:"tableName"`
	CanStart  bool                `json:"canStart"`
	Blockers  []ConversionBlocker `json:"blockers"`
	Notes     []ConversionNote    `json:"notes"`
	// TimeFields are the date and time fields that can be the time;
	// SeriesFields those that can be series fields.
	TimeFields   []ConversionFieldChoice `json:"timeFields"`
	SeriesFields []ConversionFieldChoice `json:"seriesFields"`
	TimeFieldID  *uuid.UUID              `json:"timeFieldId,omitempty"`
	// Records counts the table's records; Trashed those in its trash.
	Records int64 `json:"records"`
	Trashed int64 `json:"trashed"`
	// From and To are the earliest and latest time of the records.
	From *time.Time `json:"from,omitempty"`
	To   *time.Time `json:"to,omitempty"`
	// Width is the one asked for, else ProposedWidth; Partitions is the
	// number of partitions it gives, MaxPartitions the cap.
	Width         string `json:"width,omitempty"`
	ProposedWidth string `json:"proposedWidth,omitempty"`
	Partitions    int    `json:"partitions,omitempty"`
	MaxPartitions int    `json:"maxPartitions,omitempty"`
	// NeedBytes is the free disk the job needs; FreeBytes what the database
	// volume has above its critical line (-1: unknown).
	NeedBytes int64 `json:"needBytes"`
	FreeBytes int64 `json:"freeBytes"`
	// HistoryEntries and Comments are re-keyed in the swap.
	HistoryEntries   int64 `json:"historyEntries"`
	Comments         int64 `json:"comments"`
	EstimatedSeconds int64 `json:"estimatedSeconds"`
}

// fieldRow is a field of the table, live or in the trash.
type fieldRow struct {
	tables.Field
	trashed bool
}

// plan is what the job needs from the analysis.
type plan struct {
	t          tables.Table
	direction  string
	timeField  tables.Field
	series     []uuid.UUID
	width      string
	from, to   time.Time
	records    int64
	tableBytes int64
	need       int64
}

// ConversionPreflight analyses a table for actor, who needs the rights of a conversion.
func (s *Service) Preflight(ctx context.Context, actor auth.Actor, tableID uuid.UUID, req ConversionRequest) (ConversionPreflight, error) {
	t, err := s.authorize(ctx, actor, tableID, true)
	if err != nil {
		return ConversionPreflight{}, err
	}
	var out ConversionPreflight
	err = pgx.BeginTxFunc(ctx, s.o.Pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = 0`); err != nil {
			return err
		}
		var err error
		out, _, err = s.analyze(ctx, tx, t, req)
		return err
	})
	return out, err
}

// analyze looks at the table as it is in tx: blockers, notes, sizes.
func (s *Service) analyze(ctx context.Context, tx pgx.Tx, t tables.Table, req ConversionRequest) (ConversionPreflight, plan, error) {
	out := ConversionPreflight{
		TableID: t.ID, TableName: t.Name, Blockers: []ConversionBlocker{}, Notes: []ConversionNote{},
		TimeFields: []ConversionFieldChoice{}, SeriesFields: []ConversionFieldChoice{}, FreeBytes: -1,
	}
	p := plan{t: t}
	block := func(b ConversionBlocker) { out.Blockers = append(out.Blockers, b) }
	switch t.Storage.Kind {
	case tables.StorageStandard:
		p.direction = ToTimeSeries
	case tables.StorageTimeSeries:
		p.direction = ToStandard
	default:
		p.direction = ToStandard
		block(ConversionBlocker{Kind: "not_convertible", Text: "A summary table is maintained by DeskDB and cannot be converted."})
	}
	out.Direction = p.direction

	var running bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.table_conversions
		WHERE table_id = $1 AND phase NOT IN ('done', 'cancelled', 'failed'))`, t.ID).Scan(&running); err != nil {
		return out, p, err
	}
	if running {
		block(ConversionBlocker{Kind: "running", Text: "A conversion of this table is already running."})
	}

	fields, err := allFields(ctx, tx, t.ID)
	if err != nil {
		return out, p, err
	}
	if err := s.fieldBlockers(ctx, tx, t, fields, p.direction, block); err != nil {
		return out, p, err
	}
	if t.Storage.Kind == tables.StorageTimeSeries {
		// A summary is made from a time series only: its refresh would fail
		// from then on, and so would one restored from the trash.
		rows, err := tx.Query(ctx, `SELECT st.name || CASE WHEN st.deleted_at IS NOT NULL THEN ' (in the trash)' ELSE '' END
			FROM deskdb.summaries s JOIN deskdb.tables st ON st.id = s.table_id
			WHERE s.source_id = $1 ORDER BY st.name`, t.ID)
		if err != nil {
			return out, p, err
		}
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return out, p, err
		}
		if len(names) > 0 {
			block(ConversionBlocker{Kind: "summaries", Names: names,
				Text: "Summary tables are made from this time series. Delete them (and empty them from the trash) first, or keep the time series."})
		}
	}

	rel := pgx.Identifier{t.SchemaName, t.PhysicalName}.Sanitize()
	if err := tx.QueryRow(ctx, `SELECT coalesce(pg_total_relation_size(to_regclass($1)), 0)
		+ coalesce((SELECT sum(pg_total_relation_size(relid)) FROM pg_partition_tree(to_regclass($1)) WHERE relid <> to_regclass($1)), 0)`,
		rel).Scan(&p.tableBytes); err != nil {
		return out, p, err
	}
	if err := tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM deskdb.record_history WHERE table_id = $1),
		(SELECT count(*) FROM deskdb.record_comments WHERE table_id = $1),
		(SELECT count(*) FROM deskdb.trash WHERE kind = 'record' AND parent_id = $1)`, t.ID).
		Scan(&out.HistoryEntries, &out.Comments, &out.Trashed); err != nil {
		return out, p, err
	}

	if p.direction == ToTimeSeries {
		if err := s.timeSeriesPlan(ctx, tx, t, fields, req, &out, &p, block); err != nil {
			return out, p, err
		}
	} else {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+rel).Scan(&out.Records); err != nil {
			return out, p, err
		}
		p.records = out.Records
		out.Notes = append(out.Notes, ConversionNote{Kind: "limits_lifted",
			Text: "The table becomes a standard table: links, lookups, unique fields and edits of the time become possible again. The records keep their ids."})
		large := s.largeRows(ctx)
		if out.Records >= large {
			out.Notes = append(out.Notes, ConversionNote{Kind: "large_table", Text: fmt.Sprintf(
				"With %d records the standard table runs in large-table mode (from %d records): counts are estimates and lists need indexes.", out.Records, large)})
		}
		if n, ok := beyondTested(out.Records, s.profile()); ok {
			out.Notes = append(out.Notes, n)
		}
		out.Notes = append(out.Notes, ConversionNote{Kind: "history_on", Text: "Every change of a record is kept in its history again."})
	}

	// Disk: the new table and its indexes, a margin, and the history that the
	// re-keying rewrites.
	p.need = p.tableBytes*13/10 + out.HistoryEntries*historyEntryBytes
	out.NeedBytes = p.need
	if s.o.FreeBytes != nil {
		out.FreeBytes = s.o.FreeBytes(ctx)
	}
	out.EstimatedSeconds = s.estimate(p.records, p.tableBytes, out.HistoryEntries+out.Comments+out.Trashed)
	out.CanStart = len(out.Blockers) == 0
	return out, p, nil
}

// beyondTested is the note for a standard table larger than standard tables
// are verified on the profile (M7 review S10: 1 million on pi, not 10).
func beyondTested(records int64, p kernel.Profile) (ConversionNote, bool) {
	tested := kernel.TestedStandardRows(p)
	if records <= tested {
		return ConversionNote{}, false
	}
	return ConversionNote{Kind: "beyond_tested", Text: fmt.Sprintf(
		"Standard tables are tested up to %d records on this server's profile; above that, sorted lists and searches get slower.", tested)}, true
}

// profile is the server's profile; standard when none is set.
func (s *Service) profile() kernel.Profile {
	if s.o.Profile == "" {
		return kernel.ProfileStandard
	}
	return s.o.Profile
}

// historyEntryBytes is about what one history entry takes, row and index.
const historyEntryBytes = 300

// allFields reads every field of a table, the ones in the trash too: a field
// in the trash keeps its column and can come back.
func allFields(ctx context.Context, q db.Querier, tableID uuid.UUID) ([]fieldRow, error) {
	rows, err := q.Query(ctx, `
		SELECT id, name, type, coalesce(physical_name, ''), options, is_unique, is_required, deleted_at IS NOT NULL
		FROM deskdb.fields WHERE table_id = $1 ORDER BY ordinal, id`, tableID)
	if err != nil {
		return nil, fmt.Errorf("convert: read fields: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (fieldRow, error) {
		var f fieldRow
		var typ string
		err := r.Scan(&f.ID, &f.Name, &typ, &f.PhysicalName, &f.Options, &f.Unique, &f.Required, &f.trashed)
		f.Type = fieldtypes.ID(typ)
		f.TableID = tableID
		return f, err
	})
}

// fieldBlockers lists what the fields of the table, and fields elsewhere that
// point at its records, do not allow.
func (s *Service) fieldBlockers(ctx context.Context, tx pgx.Tx, t tables.Table, fields []fieldRow, direction string, block func(ConversionBlocker)) error {
	group := map[string]*ConversionBlocker{}
	var order []string
	add := func(kind, text string, f fieldRow) {
		b, ok := group[kind]
		if !ok {
			b = &ConversionBlocker{Kind: kind, Text: text}
			group[kind] = b
			order = append(order, kind)
		}
		b.FieldIDs = append(b.FieldIDs, f.ID)
		name := f.Name
		if f.trashed {
			name += " (in the trash)"
		}
		b.Names = append(b.Names, name)
	}
	for _, f := range fields {
		if direction == ToTimeSeries {
			switch f.Type {
			case fieldtypes.Link:
				add("link_field", "A time series has no link fields. Delete the link fields (and empty them from the trash), or keep the table standard.", f)
			case fieldtypes.Lookup, fieldtypes.Rollup:
				add("lookup_field", "A time series has no lookup or rollup fields. Delete them first.", f)
			case fieldtypes.AutoNumber:
				add("auto_number_field", "A time series has no auto number field: its records are numbered by their time. Delete it first.", f)
			}
			if f.Unique {
				add("unique_field", "A field of a time series cannot require unique values. Turn the option off first.", f)
			}
		} else if f.Type == fieldtypes.Reference {
			add("reference_field", "A standard table has no reference fields. Delete them first.", f)
		}
	}
	for _, k := range order {
		block(*group[k])
	}
	if direction != ToTimeSeries {
		return nil
	}

	// Links of other tables that point here, and reference fields of time
	// series that point at these records: their values are record ids.
	rows, err := tx.Query(ctx, `
		SELECT f.type, f.name || CASE WHEN f.deleted_at IS NOT NULL THEN ' (in the trash)' ELSE '' END, t.name
		FROM deskdb.fields f JOIN deskdb.tables t ON t.id = f.table_id
		WHERE f.table_id <> $1
		  AND ((f.type = 'link' AND f.options->>'targetTableId' = $1::text)
		    OR (f.type = 'reference' AND f.options->>'tableId' = $1::text))
		ORDER BY t.name, f.name`, t.ID)
	if err != nil {
		return fmt.Errorf("convert: read links: %w", err)
	}
	var linked, referenced ConversionBlocker
	linked = ConversionBlocker{Kind: "linked_from", Text: "Link fields of other tables point at this table's records. Records of a time series cannot be linked to: delete those link fields first."}
	referenced = ConversionBlocker{Kind: "referenced_from", Text: "Reference fields of time series point at this table's records. The records would get new ids: delete those reference fields first."}
	for rows.Next() {
		var typ, field, table string
		if err := rows.Scan(&typ, &field, &table); err != nil {
			rows.Close()
			return err
		}
		if typ == "link" {
			linked.Names = append(linked.Names, table+": "+field)
		} else {
			referenced.Names = append(referenced.Names, table+": "+field)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(linked.Names) > 0 {
		block(linked)
	}
	if len(referenced.Names) > 0 {
		block(referenced)
	}

	var embeddings, conversions int64
	if err := tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM deskdb.embedding_fields WHERE table_id = $1),
		(SELECT count(*) FROM deskdb.field_conversions WHERE table_id = $1 AND state = 'running')`, t.ID).
		Scan(&embeddings, &conversions); err != nil {
		return err
	}
	if embeddings > 0 {
		block(ConversionBlocker{Kind: "embedding_field", Count: embeddings,
			Text: "Search by meaning is on for a field of this table. A time series has no search by meaning: switch it off first."})
	}
	if conversions > 0 {
		block(ConversionBlocker{Kind: "field_conversion", Count: conversions,
			Text: "A field of this table is still changing its type. Wait until that ends."})
	}
	return nil
}

// timeSeriesPlan chooses the time and series fields and the width, and
// checks the times of the records.
func (s *Service) timeSeriesPlan(ctx context.Context, tx pgx.Tx, t tables.Table, fields []fieldRow, req ConversionRequest, out *ConversionPreflight, p *plan, block func(ConversionBlocker)) error {
	out.Notes = append(out.Notes,
		ConversionNote{Kind: "new_ids", Text: "Every record gets a new id made from its time. Links to single records kept outside DeskDB (bookmarks, ids in other systems, API scripts) stop working. Comments, files, history, the trash and undo move with the records."},
		ConversionNote{Kind: "time_fixed", Text: "The time of a record can no longer be changed, and the time field is required on every record."},
		ConversionNote{Kind: "no_links", Text: "The table cannot get link, lookup, rollup or auto number fields, and its records cannot be linked to."},
		ConversionNote{Kind: "no_unique", Text: "No field can require unique values."},
		ConversionNote{Kind: "counts_estimated", Text: "Counts are estimated as in a large table; sorting by the time is fast, other sorts follow large-table mode."},
	)
	if req.HistoryPerRecord {
		out.Notes = append(out.Notes, ConversionNote{Kind: "history_on", Text: "Every change of a record is still kept in its history."})
	} else {
		out.Notes = append(out.Notes, ConversionNote{Kind: "history_off", Text: "From now on, changes of single records are not kept in their history (a table setting turns it on). The history so far stays."})
	}

	var chosen *fieldRow
	for i := range fields {
		f := &fields[i]
		if f.trashed {
			continue
		}
		if f.Type == fieldtypes.DateTime {
			out.TimeFields = append(out.TimeFields, ConversionFieldChoice{ID: f.ID, Name: f.Name})
			if req.TimeFieldID != nil && *req.TimeFieldID == f.ID {
				chosen = f
			}
		}
	}
	if req.TimeFieldID == nil && len(out.TimeFields) > 0 {
		chosen = s.bestTimeField(ctx, tx, t, fields)
	}
	switch {
	case len(out.TimeFields) == 0:
		block(ConversionBlocker{Kind: "no_time_field", Text: "A time series needs a date and time field that every record fills. Add one first."})
	case chosen == nil:
		block(ConversionBlocker{Kind: "time_field", Text: "The time field must be a date and time field of this table."})
	}
	for i := range fields {
		f := fields[i]
		if f.trashed || (chosen != nil && f.ID == chosen.ID) {
			continue
		}
		if tables.IsSeriesType(f.Field) {
			out.SeriesFields = append(out.SeriesFields, ConversionFieldChoice{ID: f.ID, Name: f.Name})
		}
	}
	seen := map[uuid.UUID]bool{}
	for _, id := range req.SeriesFieldIDs {
		ok := false
		for _, c := range out.SeriesFields {
			ok = ok || c.ID == id
		}
		if !ok || seen[id] {
			block(ConversionBlocker{Kind: "series_field", FieldIDs: []uuid.UUID{id},
				Text: "A series field is a text, single select or whole number field of the table, other than the time field, named once."})
			continue
		}
		seen[id] = true
		p.series = append(p.series, id)
	}
	if len(req.SeriesFieldIDs) > 8 {
		block(ConversionBlocker{Kind: "series_field", Text: "A time series has at most 8 series fields."})
	}

	rel := pgx.Identifier{t.SchemaName, t.PhysicalName}.Sanitize()
	if chosen == nil {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+rel).Scan(&out.Records); err != nil {
			return err
		}
		p.records = out.Records
		return nil
	}
	id := chosen.ID
	out.TimeFieldID = &id
	p.timeField = chosen.Field

	latest := timeseries.Latest(s.now(), s.futureWindow(ctx))
	col := pgx.Identifier{chosen.PhysicalName}.Sanitize()
	var empty, outside int64
	var from, to *time.Time
	if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE `+col+` IS NULL),
			count(*) FILTER (WHERE `+col+` < $1 OR `+col+` > $2), min(`+col+`), max(`+col+`)
		FROM `+rel, timeseries.Earliest, latest).Scan(&out.Records, &empty, &outside, &from, &to); err != nil {
		return fmt.Errorf("convert: read the times: %w", err)
	}
	p.records = out.Records
	if empty > 0 {
		block(ConversionBlocker{Kind: "empty_times", Count: empty, FieldIDs: []uuid.UUID{id}, Names: []string{chosen.Name},
			Text: fmt.Sprintf("%d records have no time. Fill it in or delete them first (a filter \"is empty\" on the field finds them).", empty)})
	}
	if outside > 0 {
		block(ConversionBlocker{Kind: "out_of_range_times", Count: outside, FieldIDs: []uuid.UUID{id}, Names: []string{chosen.Name},
			Text: fmt.Sprintf("%d records have a time before 1970 or after %s. A time series does not accept them: correct or delete them first.",
				outside, latest.Format("2006-01-02"))})
	}
	// Records in the trash come back into the time series, so they need a
	// time in range too.
	var badTrash int64
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM deskdb.trash
		WHERE kind = 'record' AND parent_id = $1
		  AND CASE WHEN snapshot->'values'->>$2::text ~ '^\d{4}-\d\d-\d\d[T ]'
		           THEN (snapshot->'values'->>$2::text)::timestamptz NOT BETWEEN $3 AND $4
		           ELSE true END`,
		t.ID, id, timeseries.Earliest, latest).Scan(&badTrash); err != nil {
		return fmt.Errorf("convert: read the trash: %w", err)
	}
	if badTrash > 0 {
		block(ConversionBlocker{Kind: "trash_times", Count: badTrash, FieldIDs: []uuid.UUID{id}, Names: []string{chosen.Name},
			Text: fmt.Sprintf("%d records in the trash have no time, or one out of range. Restore and correct them, or delete them from the trash first.", badTrash)})
	}

	if from != nil && to != nil {
		f, l := from.UTC(), to.UTC()
		out.From, out.To = &f, &l
		p.from, p.to = f, l
	} else {
		now := s.now().UTC()
		p.from, p.to = now, now
	}
	out.MaxPartitions = s.maxPartitions(ctx)
	out.ProposedWidth = proposeWidth(p.from, p.to, out.Records, out.MaxPartitions)
	p.width = out.ProposedWidth
	if req.Width != "" {
		if !validWidth(req.Width) {
			return kernel.Invalid("A partition covers a day, a week, a month or a year.")
		}
		p.width = req.Width
	}
	out.Width = p.width
	out.Partitions = partitionCount(p.from, p.to, s.now().UTC(), p.width)
	if out.Partitions > out.MaxPartitions {
		block(ConversionBlocker{Kind: "too_many_partitions", Count: int64(out.Partitions),
			Text: fmt.Sprintf("With partitions of a %s the table would have %d partitions; at most %d are allowed (storage.max_partitions). Choose a wider partition.",
				p.width, out.Partitions, out.MaxPartitions)})
	}
	return nil
}

// bestTimeField proposes the date and time field with the fewest empty
// values, by the catalogue's statistics (no values are read); the first one
// on a tie.
func (s *Service) bestTimeField(ctx context.Context, tx pgx.Tx, t tables.Table, fields []fieldRow) *fieldRow {
	var best *fieldRow
	bestNull := 2.0
	for i := range fields {
		f := &fields[i]
		if f.trashed || f.Type != fieldtypes.DateTime {
			continue
		}
		null := 0.0
		_ = tx.QueryRow(ctx, `SELECT coalesce((SELECT null_frac FROM pg_stats WHERE schemaname = $1 AND tablename = $2 AND attname = $3 LIMIT 1), 0)`,
			t.SchemaName, t.PhysicalName, f.PhysicalName).Scan(&null)
		if float64(null) < bestNull {
			best, bestNull = f, null
		}
	}
	return best
}

func validWidth(w string) bool {
	for _, x := range partition.Widths {
		if x == w {
			return true
		}
	}
	return false
}

// widthDays is about how many days a partition of the width covers.
func widthDays(w string) float64 {
	switch w {
	case partition.WidthDay:
		return 1
	case partition.WidthWeek:
		return 7
	case partition.WidthYear:
		return 365.25
	}
	return 30.44
}

// targetRowsPerPartition is what the proposal aims at: partitions large
// enough that there are not too many, small enough that one is quick to scan
// and to drop by retention.
const targetRowsPerPartition = 5_000_000

// proposeWidth picks the widest width whose partitions hold at most
// targetRowsPerPartition records at the data's density, and which keeps the
// partition count within half the cap; sparse data gets wide partitions.
func proposeWidth(from, to time.Time, rows int64, maxParts int) string {
	days := to.Sub(from).Hours() / 24
	if days < 1 {
		days = 1
	}
	density := float64(rows) / days
	widths := []string{partition.WidthYear, partition.WidthMonth, partition.WidthWeek, partition.WidthDay}
	choice := partition.WidthYear
	for _, w := range widths {
		if int(days/widthDays(w))+1+manage.Premake > maxParts/2 {
			break
		}
		choice = w
		if density*widthDays(w) <= targetRowsPerPartition {
			break
		}
	}
	return choice
}

// partitionCount is how many partitions the span needs, with the ones made
// ahead of now.
func partitionCount(from, to, now time.Time, width string) int {
	if now.After(to) {
		to = now
	}
	days := to.Sub(from).Hours() / 24
	return int(days/widthDays(width)) + 2 + manage.Premake
}

func (s *Service) futureWindow(ctx context.Context) int {
	if s.o.Series != nil {
		return s.o.Series.FutureWindowDays(ctx)
	}
	return timeseries.DefaultFutureWindowDays
}

func (s *Service) maxPartitions(ctx context.Context) int {
	if s.o.Settings != nil {
		if n, err := s.o.Settings.Int(ctx, partition.KeyMaxPartitions); err == nil && n > 0 {
			return int(n)
		}
	}
	return partition.DefaultMaxPartitions
}

func (s *Service) largeRows(ctx context.Context) int64 {
	if s.o.Settings != nil {
		if n, err := s.o.Settings.Int(ctx, tablehealth.KeyLargeRows); err == nil && n > 0 {
			return n
		}
	}
	return kernel.LargeRows(s.profile())
}

// Copy speeds behind the estimate, from M7-D04's baseline on a busy
// four-core machine (the COPY of the generator, INSERT … SELECT inside the
// database is of the same order, snapshots at about 18 MB/s): records per
// second copied and verified, entries per second re-keyed, bytes per second
// of the safety snapshot. The pi profile is about four times slower.
func (s *Service) estimate(records, tableBytes, rekeyed int64) int64 {
	copyRate, rekeyRate, snapRate := int64(40_000), int64(100_000), int64(15<<20)
	if s.o.Profile == kernel.ProfilePi {
		copyRate, rekeyRate, snapRate = 10_000, 25_000, 4<<20
	}
	// The copy, and the verification reads both tables once more.
	secs := records*3/2/copyRate + rekeyed/rekeyRate + tableBytes/snapRate
	return max(secs, 5)
}

// errorText is the text of an error a person may read: the reason of a
// refusal, or a generic text for anything else (a database error says too
// much); the caller logs the error itself.
func errorText(err error) string {
	var inv *kernel.InvalidError
	var con *kernel.ConflictError
	var perm permanentError
	switch {
	case errors.As(err, &inv):
		return inv.Reason
	case errors.As(err, &con):
		return con.Reason
	case errors.As(err, &perm):
		return strings.TrimSpace(perm.msg)
	}
	return "an unexpected error (the server log has the details)"
}
