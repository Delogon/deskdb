package pages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/views"
)

// The data of blocks.
//
// A data block gives pages.Define a Data function. It gets a DataRequest and
// returns a struct, which becomes the block's entry in the answer of
// POST /pages/{id}/data, next to "ok". A list looks like this:
//
//	Data: func(ctx context.Context, r pages.DataRequest, p ListProps) (any, error) {
//		t, err := r.Table(ctx, p.TableID)
//		if err != nil {
//			return nil, err
//		}
//		return t.Page(ctx, pages.ListQuery{
//			Fields: p.FieldIDs, Filter: p.Filter, Sort: p.Sort, Limit: p.PageSize, Cursor: r.Cursor,
//		})
//	},
//
// What a Table gives:
//
//	Page       one page of records, by filter, sort and cursor, or of a view
//	Count      how many records match, by the rules for large tables
//	Record     one record by its id; r.RecordID has the one a variable names
//	Aggregate  counts, sums and the like, in groups
//	View       a shared view of the table, for ListQuery.View
//	Field      the name, type and options of a field the viewer sees
//	Primary    the field that names a record
//
// r.Totals adds up the lines of a record across two links (data_totals.go).
//
// The rules, which these helpers keep without the block's help:
//
//   - A block reads through its DataRequest and nothing else. It has no
//     database, no service and no actor, and a test keeps the blocks from
//     importing any. Everything it can reach is what the viewer may see.
//   - Return errors as they come. ErrNotAvailable means that the viewer may not
//     see something or that it is gone; the two are never told apart, not
//     even by how long the answer takes.
//   - Filters are given as they stand in the props, variables included. A
//     condition or an order on a field that the viewer does not see is dropped,
//     as in a view, and List.FilterIncomplete says so. A person who may edit the
//     page is told what was dropped because it is gone; anybody else is not
//     told whether a field is hidden or gone.
//   - A number whose filter lost a condition would be a number about other
//     records, so Count and Aggregate are not available then.
//   - A number over a field that the viewer does not see in clear is not
//     available. It is never computed.
//   - Time is limited (DataLimits). A read past the limit fails, and the block
//     answers "timeout"; the other blocks do not notice.
//   - A block reads one thing after the other. A DataRequest is not for
//     several goroutines.

// ErrNotAvailable is what a block's Data returns when the person may not see
// what the block shows, or when it is gone. Both look the same on purpose.
var ErrNotAvailable = errors.New("pages: not available")

// The bounds of a page of records in a block.
const (
	DefaultPageSize = 50
	MaxPageSize     = 200
)

// DataRequest is what a block's Data gets.
type DataRequest struct {
	Block Block
	// Vars are the values of the page's variables, checked against their
	// types, the built-in ones included. An unset variable is absent.
	Vars Values
	// Cursor continues a list: the Next of the page before.
	Cursor string
	read   *reader
}

// Table opens a table for reading, as the viewer sees it.
func (r DataRequest) Table(ctx context.Context, id uuid.UUID) (*Table, error) {
	return r.read.table(ctx, id)
}

// RecordID is the record that a record variable names. Without one, the
// block has nothing to show yet.
func (r DataRequest) RecordID(variable string) (uuid.UUID, bool) {
	var id uuid.UUID
	raw, set := r.Vars[variable]
	return id, set && json.Unmarshal(raw, &id) == nil && id != uuid.Nil
}

// TimeZone is the time zone of the workspace, in which today is counted.
func (r DataRequest) TimeZone() string { return r.read.snap.zone }

// Table is a table as the viewer sees it. What is hidden is not in it.
type Table struct {
	read *reader
	t    tables.Table
}

// Field is a field that the viewer sees. Reduced says that they get it in a
// reduced form: "masked" or "pseudonym".
type Field struct {
	ID      uuid.UUID
	Name    string
	Type    fieldtypes.ID
	Options json.RawMessage
	Reduced string
}

// View is a shared view as the viewer sees it.
type View struct {
	ID   uuid.UUID
	Name string
	Kind string
	// PersonalNotice says that the view uses personal data that the viewer
	// does not see, as the app tells them for the view itself.
	PersonalNotice bool
	saved          views.Saved
	tableID        uuid.UUID
}

// IsList reports whether the view shows a list of records. A form, a chart, a
// tree and a network read their own data.
func (v *View) IsList() bool {
	switch v.Kind {
	case views.KindForm, views.KindChart, views.KindTree, views.KindNetwork:
		return false
	}
	return true
}

// ListQuery selects records. Filter may use variables.
type ListQuery struct {
	// View starts from a view: its filter and search, its columns when Fields
	// is nil, and its order when Sort is empty. Filter narrows it further.
	View *View
	// Fields are the values to return. Without any, and without a view, the
	// records come without values.
	Fields []uuid.UUID
	Filter *api.Filter
	Sort   []api.Sort
	// Limit is the page size: DefaultPageSize when 0, at most MaxPageSize.
	Limit  int
	Cursor string
	// Count also returns how many records match.
	Count bool
}

// List is a page of records.
type List struct {
	// FieldIDs are the fields asked for that the viewer sees, in order.
	FieldIDs []uuid.UUID  `json:"fieldIds"`
	Records  []api.Record `json:"records"`
	Next     string       `json:"next,omitempty"`
	Total    *int64       `json:"total,omitempty"`
	// CountKind says what Total is, as in api.RecordsPage.
	CountKind string `json:"countKind,omitempty"`
	// FilterIncomplete says that a condition was left out, because its field is
	// hidden from the viewer or gone; the answer never says which.
	FilterIncomplete bool `json:"filterIncomplete,omitempty"`
}

// The aggregations of the records service, for blocks.
type (
	AggregateSpec   = records.AggregateSpec
	AggregateMetric = records.AggregateMetric
	AggregateResult = records.AggregateResult
	GroupBucket     = records.GroupBucket
)

// ID is the table's id.
func (t *Table) ID() uuid.UUID { return t.t.ID }

// Field returns a field that the viewer sees.
func (t *Table) Field(id uuid.UUID) (Field, bool) {
	f, ok := t.t.WithReduced().Field(id)
	if !ok {
		return Field{}, false
	}
	return Field{ID: f.ID, Name: f.Name, Type: f.Type, Options: f.Options, Reduced: t.t.Access.Handling(f.ID)}, true
}

// Primary is the field that names a record, when the viewer sees it.
func (t *Table) Primary() (uuid.UUID, bool) {
	for _, f := range t.t.Fields {
		if f.IsPrimary {
			_, ok := t.Field(f.ID)
			return f.ID, ok
		}
	}
	return uuid.Nil, false
}

// View opens a shared view of the table.
func (t *Table) View(ctx context.Context, id uuid.UUID) (*View, error) {
	if err := t.read.ready(ctx); err != nil {
		return nil, err
	}
	saved, err := views.LoadShared(ctx, t.read.tx, t.t, id)
	if kernel.AsNotFound(err) {
		return nil, ErrNotAvailable
	}
	if err != nil {
		return nil, err
	}
	return &View{ID: id, Name: saved.View.Name, Kind: saved.View.Kind, PersonalNotice: saved.View.PersonalNotice,
		saved: saved, tableID: t.t.ID}, nil
}

// Page reads one page of records.
func (t *Table) Page(ctx context.Context, q ListQuery) (*List, error) {
	query, err := t.query(q)
	if err != nil {
		return nil, err
	}
	if err := t.read.ready(ctx); err != nil {
		return nil, err
	}
	page, err := t.read.data.records.QueryShared(ctx, t.read.tx, t.t, query)
	if err != nil {
		return nil, err
	}
	keepReferences(page.Records, query.FieldIDs)
	out := &List{FieldIDs: query.FieldIDs, Records: page.Records, Next: page.NextCursor, Total: page.Total, CountKind: page.CountKind,
		FilterIncomplete: !records.FilterVisible(t.t, q.Filter) || (q.View != nil && q.View.saved.FilterIncomplete)}
	if out.FieldIDs == nil {
		out.FieldIDs = []uuid.UUID{}
	}
	return out, nil
}

// Count counts the records that match. kind is "exact", "capped" (at least
// that many) or "estimate", as in api.RecordsPage; ok is false when a large
// table could not be counted in time. A filter with a condition that the viewer
// does not get is not available.
func (t *Table) Count(ctx context.Context, q ListQuery) (total int64, kind string, ok bool, err error) {
	q.Fields, q.Sort, q.Cursor, q.Limit, q.Count = []uuid.UUID{}, nil, "", 1, true
	if err := t.wholeFilter(q.View, q.Filter); err != nil {
		return 0, "", false, err
	}
	page, err := t.Page(ctx, q)
	if err != nil || page.Total == nil {
		return 0, "", false, err
	}
	return *page.Total, page.CountKind, true, nil
}

// Record reads one record with the values of the given fields. A record that
// does not exist is not available.
func (t *Table) Record(ctx context.Context, id uuid.UUID, fields []uuid.UUID) (api.Record, error) {
	if err := t.read.ready(ctx); err != nil {
		return api.Record{}, err
	}
	fields = t.visible(fields)
	found, err := t.read.data.records.LoadShared(ctx, t.read.tx, t.t, []uuid.UUID{id}, fields)
	if err != nil {
		return api.Record{}, err
	}
	if len(found) == 0 {
		return api.Record{}, ErrNotAvailable
	}
	keepReferences(found, fields)
	return found[0], nil
}

// Aggregate computes numbers over the matching records, or over those of a
// view when it is not nil. spec.Filter may use variables. Every field of the
// groups and metrics has to be visible to the viewer. One that they get as a
// pseudonym can be grouped by and its distinct values counted, no more.
func (t *Table) Aggregate(ctx context.Context, view *View, spec AggregateSpec) (AggregateResult, error) {
	for _, id := range spec.GroupFields {
		f, ok := t.Field(id)
		if !ok || (f.Reduced != "" && f.Reduced != tables.HandlingPseudonym) {
			return AggregateResult{}, ErrNotAvailable
		}
	}
	for _, m := range spec.Metrics {
		if m.Operator == records.MetricCount && m.FieldID == uuid.Nil {
			continue
		}
		f, ok := t.Field(m.FieldID)
		if !ok || (f.Reduced != "" && (f.Reduced != tables.HandlingPseudonym || m.Operator != records.MetricDistinct)) {
			return AggregateResult{}, ErrNotAvailable
		}
	}
	if err := t.wholeFilter(view, spec.Filter); err != nil {
		return AggregateResult{}, err
	}
	query, err := t.query(ListQuery{View: view, Filter: spec.Filter})
	if err != nil {
		return AggregateResult{}, err
	}
	spec.Filter = query.Filter
	if query.Search != "" {
		// A search looks at every visible field here, as the chart view does.
		spec.Search = query.Search
	}
	if err := t.read.ready(ctx); err != nil {
		return AggregateResult{}, err
	}
	return t.read.data.records.AggregateShared(ctx, t.read.tx, t.t, t.t, spec)
}

// wholeFilter refuses a number whose filter lost a condition.
func (t *Table) wholeFilter(view *View, f *api.Filter) error {
	if records.FilterVisible(t.t, f) && (view == nil || !view.saved.FilterIncomplete) {
		return nil
	}
	t.noteFilter(f) // people who may edit the page are told which
	return ErrNotAvailable
}

// query is q for the records service: without what the viewer does not see,
// and with the values of the variables.
func (t *Table) query(q ListQuery) (records.Query, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultPageSize
	}
	out := records.Query{Limit: min(limit, MaxPageSize), Cursor: q.Cursor, IncludeCount: q.Count}
	if v := q.View; v != nil {
		if v.tableID != t.t.ID {
			return out, fmt.Errorf("pages: a view of another table")
		}
		out.FieldIDs, out.Filter, out.Sorts, out.Search = v.saved.Fields, v.saved.Filter, v.saved.Sorts, v.saved.Search
		out.SearchFieldIDs = v.saved.Fields
	}
	if q.Fields != nil {
		out.FieldIDs = t.visible(q.Fields)
	}
	if len(q.Sort) > 0 {
		for _, s := range q.Sort {
			t.noteMissing("sort", s.FieldID)
		}
		out.Sorts = records.VisibleSorts(t.t, q.Sort)
	}
	out.Filter = both(out.Filter, t.Bound(q.Filter))
	return out, nil
}

// Bound is a block's filter as Page applies it: without the conditions on what
// the viewer does not see, and with the values of the variables, fitted to
// their fields. It is for a block whose component reads its records itself.
func (t *Table) Bound(f *api.Filter) *api.Filter {
	t.noteFilter(f)
	return t.read.snap.binder.bind(t.t, records.VisibleFilter(t.t, f))
}

// both joins two filters without nesting deeper than needed.
func both(a, b *api.Filter) *api.Filter {
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	}
	conditions := func(f *api.Filter) []api.Filter {
		if f.Operator == "and" {
			return f.Args
		}
		return []api.Filter{*f}
	}
	if args := slices.Concat(conditions(a), conditions(b)); len(args) <= maxGroup {
		return group("and", args)
	}
	return group("and", []api.Filter{*a, *b})
}

// maxGroup is how many conditions the records service takes in one group.
const maxGroup = 50

// visible keeps the fields that the viewer sees, each once.
func (t *Table) visible(ids []uuid.UUID) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if _, ok := t.Field(id); !ok {
			t.noteMissing("fields", id)
		} else if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// keepReferences drops the labels of reference fields that were not asked for.
func keepReferences(list []api.Record, fields []uuid.UUID) {
	for i := range list {
		kept := map[string]api.ReferenceTarget{}
		for _, id := range fields {
			if r, ok := list[i].References[id.String()]; ok {
				kept[id.String()] = r
			}
		}
		list[i].References = kept
	}
}

// Dropped is a part of a block that its data leaves out because the field is
// gone, or can no longer be used there. Only somebody who may edit the page
// is told.
type Dropped struct {
	// Part is "filter", "sort" or "fields".
	Part    string    `json:"part"`
	FieldID uuid.UUID `json:"fieldId"`
}

func (t *Table) noteMissing(part string, id uuid.UUID) {
	f, ok := t.t.Field(id)
	if part == "fields" {
		_, ok = t.Field(id)
	} else if ok {
		ok = !f.IsDerived()
	}
	d := Dropped{Part: part, FieldID: id}
	if !ok && !slices.Contains(t.read.dropped, d) {
		t.read.dropped = append(t.read.dropped, d)
	}
}

func (t *Table) noteFilter(f *api.Filter) {
	if f == nil {
		return
	}
	if f.FieldID != nil && len(f.Args) == 0 {
		t.noteMissing("filter", *f.FieldID)
	}
	for i := range f.Args {
		t.noteFilter(&f.Args[i])
	}
}

// reader reads for one block, or for the variables of a page: in one
// transaction, with the rights of the snapshot. A nil reader reads nothing.
type reader struct {
	data *DataService
	snap *snapshot
	// deadline is when the block's time is over.
	deadline time.Time
	tx       pgx.Tx // begun by the first read
	tables   map[uuid.UUID]*Table
	dropped  []Dropped
}

// ready prepares the transaction for the next read, which may take the time
// that is left.
func (r *reader) ready(ctx context.Context) error {
	left := time.Until(r.deadline)
	if left <= 0 {
		return context.DeadlineExceeded
	}
	if r.tx == nil {
		tx, err := r.data.pool.Begin(ctx)
		if err != nil {
			return fmt.Errorf("pages: begin: %w", err)
		}
		r.tx = tx
	}
	if _, err := r.tx.Exec(ctx, `SELECT set_config('statement_timeout', $1, true)`,
		fmt.Sprintf("%dms", max(left.Milliseconds(), 1))); err != nil {
		return fmt.Errorf("pages: limit the time: %w", err)
	}
	return nil
}

// close ends the transaction. It wrote nothing.
func (r *reader) close(ctx context.Context) {
	if r.tx != nil {
		_ = r.tx.Rollback(ctx)
	}
}

func (r *reader) table(ctx context.Context, id uuid.UUID) (*Table, error) {
	// Decided from memory, so that a hidden table answers exactly like one
	// that does not exist or belongs to another base, and as fast.
	if r == nil || !r.snap.tables[id] || !r.snap.access.TableVisible(id) {
		return nil, ErrNotAvailable
	}
	if t, ok := r.tables[id]; ok {
		return t, nil
	}
	if err := r.ready(ctx); err != nil {
		return nil, err
	}
	// The shared lock keeps the schema of the table as it is until the block
	// is done.
	t, err := r.data.pages.tables.LoadWithSchemaLock(ctx, r.tx, id)
	if kernel.AsNotFound(err) {
		return nil, ErrNotAvailable
	}
	if err != nil {
		return nil, err
	}
	access, err := r.snap.accessNow(ctx, r)
	if err != nil {
		return nil, err
	}
	if t.BaseID != r.snap.page.BaseID || !access.TableVisible(id) {
		return nil, ErrNotAvailable
	}
	out := &Table{read: r, t: access.Narrow(t)}
	if r.tables == nil {
		r.tables = map[uuid.UUID]*Table{}
	}
	r.tables[id] = out
	return out, nil
}
