// Package records stores and queries the rows of a table.
//
// A query is compiled into one SQL statement over the table's real rows:
// filters become the WHERE clause, sorts the ORDER BY, and a page is selected
// by continuing from the last row of the page before it. PostgreSQL does the
// work, so a page costs about the same however large the table is.
package records

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/formulas"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// Bounds of what one request may do.
const (
	defaultPage    = 200
	maxPage        = 500
	maxFilterDepth = 8
	maxFilterArgs  = 50
)

// The system columns of every table.
const (
	colID        = "id"
	colCreatedAt = "created_at"
	colCreatedBy = "created_by"
	colUpdatedAt = "updated_at"
	colUpdatedBy = "updated_by"
)

// Service stores and queries records.
type Service struct {
	pool   *pgxpool.Pool
	tables *tables.Service
	forms  FormValidator
	hook   WriteHook
	watch  WriteWatch
	// words chooses the word search of large tables (SetWordSearch, M7-D09).
	words WordSearch
	// safety takes a safety snapshot before a token's write (SetSafety).
	safety SafetyHook
	// retention is how long record history is kept (SetHistoryRetention).
	retention time.Duration
	// jobs runs the undo of a change too large for a request (SetUndoJobs).
	undoJob    jobs.Kind[undoArgs]
	undoJobSet bool
	// collations chooses the collation text is ordered with; nil sorts text
	// in the database's default order.
	collations Collations
	// purged run when a record's trash entry is purged; see OnPurge.
	purged []PurgeHook
	// shapes learns which sorts and filters the list path serves (M7-D02).
	shapes ShapeRecorder
	// large makes lists, counts and groups behave differently on large
	// tables (M7-D08); nil: every table is small.
	large LargeMode
	// bulkJob runs edits and deletes over a filter (RegisterBulkJob).
	bulkJob    jobs.Kind[bulkArgs]
	bulkJobSet bool
	bulkLimit  int64
	// tableKeep is a table's own history retention in days (SetTableHistoryKeep).
	tableKeep func(ctx context.Context, tableID uuid.UUID) (int, bool)
	// series makes the partitions of time series and checks their times
	// (M7-D07, SetTimeSeries).
	series TimeSeries
	// summaryTables lists the current summary tables of a source (M7-D14).
	summaryTables SummaryProvider
}

// FormValidator checks one submission against a saved form and returns the
// values the record may store: a form drops what it hides.
type FormValidator interface {
	ValidateForm(context.Context, pgx.Tx, auth.Actor, tables.Table, uuid.UUID, map[string]any) (map[string]any, error)
}

func (s *Service) SetFormValidator(validator FormValidator) {
	s.forms = validator
}

// Collations names the collation to order a workspace's text with
// (internal/collation). The name is one the database's catalogue holds.
type Collations interface {
	ForWorkspace(ctx context.Context, workspaceID uuid.UUID) (string, error)
}

// SetCollations wires the choice of collation for text sorts and comparisons.
func (s *Service) SetCollations(c Collations) { s.collations = c }

// collationFor returns the collation of a table's workspace, or "" for the
// database default.
func (s *Service) collationFor(ctx context.Context, t tables.Table) (string, error) {
	if s.collations == nil {
		return "", nil
	}
	return s.collations.ForWorkspace(ctx, t.WorkspaceID)
}

// New creates the service. Access is checked through the tables service, which
// knows the workspace a table belongs to.
func New(pool *pgxpool.Pool, tablesSvc *tables.Service) *Service {
	return &Service{pool: pool, tables: tablesSvc}
}

// Query selects a page of records.
type Query struct {
	// FieldIds limits the values returned to these fields.
	FieldIDs       []uuid.UUID
	Sorts          []api.Sort
	Filter         *api.Filter
	Search         string
	SearchFieldIDs []uuid.UUID
	ColorByField   *uuid.UUID
	ColorRules     []api.GridColorRule
	CalendarWindow *api.CalendarWindow
	// Limit is the page size, up to maxPage. Zero selects the default.
	Limit int
	// Cursor continues after the page it came from.
	Cursor       string
	IncludeCount bool

	// collation is the collation text is ordered with, set by the service from
	// the table's workspace; empty is the database default.
	collation string
	// searchWords is set by the service when the search compares words
	// through the full-text indexes of the table (M7-D09).
	searchWords bool
	wordsQuery  string
	// wordsIDs are the records the words match, when wordsFew says there
	// are few of them.
	wordsIDs []uuid.UUID
	wordsFew bool
}

// pageCursor holds the sort key of the row a page continues after.
type pageCursor struct {
	// K holds one value per sort, in canonical JSON.
	K  []json.RawMessage
	ID uuid.UUID
}

type sortKey struct {
	field tables.Field
	typ   fieldtypes.Type
	asc   bool
	// cast turns a text parameter back into the column's type, where the
	// driver sends text: decimal numbers.
	cast string
	// text marks a field whose values are text that people read in order: it
	// is sorted with the workspace's collation.
	text bool
	// onID orders by the record id: the time field of a time series, whose
	// ids are made from the time (M7-D07).
	onID bool
}

// compiled is a prepared page query.
type compiled struct {
	sql  string
	args []any
	// fields are the fields with a column of their own, in SELECT order.
	fields []tables.Field
	// failures are the computed fields, in SELECT order before the colour
	// matches, whose evaluation error the statement selects next to their
	// value, in a column that is NULL when the value did not fail.
	failures   []tables.Field
	sorts      []sortKey
	colors     *selectColors
	colorRules []api.GridColorRule
}

// column is the fully qualified name of one of the table's columns.
func column(t tables.Table, name string) string {
	return sqlbuilder.New().QualIdent(t.SchemaName, t.PhysicalName, name).Text()
}

// dataFields returns the fields that own a column and hold a value of the
// record's own row. A system field shows a column every table already has, and
// a link keeps its values in the links table, so neither one is selected here.
func dataFields(fields []tables.Field) []tables.Field {
	out := make([]tables.Field, 0, len(fields))
	for _, f := range fields {
		if !isSystem(f.Type) && !isLink(f.Type) && f.Type != fieldtypes.Lookup && f.Type != fieldtypes.Rollup {
			out = append(out, f)
		}
	}
	return out
}

func isSystem(id fieldtypes.ID) bool {
	switch id {
	case fieldtypes.CreatedTime, fieldtypes.LastModifiedTime,
		fieldtypes.CreatedBy, fieldtypes.LastModifiedBy:
		return true
	default:
		return false
	}
}

func (s *Service) mustType(id fieldtypes.ID) fieldtypes.Type {
	t, ok := s.tables.FieldType(id)
	if !ok {
		panic("records: field type is not registered: " + id)
	}
	return t
}

// ---------------------------------------------------------------- compiling

// compile turns a query into SQL. cur is nil for a first page.
func (s *Service) compile(t tables.Table, q Query, limit int, cur *pageCursor) (compiled, error) {
	sorts, err := s.sortKeys(t, q.Sorts)
	if err != nil {
		return compiled{}, err
	}

	fields := dataFields(t.Fields)
	b := sqlbuilder.New().WithCollation(q.collation)
	failures, err := selectColumns(b, t, fields)
	if err != nil {
		return compiled{}, err
	}
	colors, err := s.compileColors(b, t, q.ColorByField, q.ColorRules)
	if err != nil {
		return compiled{}, err
	}
	b.SQL(" FROM ").QualIdent(t.SchemaName, t.PhysicalName)

	predicates, err := s.viewPredicates(b, t, q)
	if err != nil {
		return compiled{}, err
	}
	if cur != nil {
		predicate, err := s.afterCursor(b, t, sorts, cur)
		if err != nil {
			return compiled{}, err
		}
		predicates = append(predicates, predicate)
	}
	if len(predicates) > 0 {
		b.SQL(" WHERE ").SQL(sqlbuilder.And(predicates))
	}

	// Empty values sort last in both directions, which is what the paging
	// below relies on.
	b.SQL(" ORDER BY ")
	for i, key := range sorts {
		if i > 0 {
			b.SQL(", ")
		}
		expr, err := s.sortExpression(b, t, key)
		if err != nil {
			return compiled{}, err
		}
		b.SQL("(").SQL(expr).SQL(")")
		if key.asc {
			b.SQL(" ASC")
		} else {
			b.SQL(" DESC")
		}
		if !key.onID {
			// The id is never empty; without the clause a descending order
			// is the primary key read backwards.
			b.SQL(" NULLS LAST")
		}
	}
	if len(sorts) > 0 {
		b.SQL(", ")
	}
	// The id breaks ties, so no row appears on two pages or on none.
	b.SQL(column(t, colID)).SQL(" ASC")

	// One row more than asked for tells whether a next page exists.
	b.SQL(" LIMIT ").Param(int32(limit + 1))

	sql, args := b.Build()
	return compiled{sql: sql, args: args, fields: fields, failures: failures, sorts: sorts, colors: colors, colorRules: q.ColorRules}, nil
}

func (s *Service) sortKeys(t tables.Table, sorts []api.Sort) ([]sortKey, error) {
	if len(sorts) == 0 {
		// A time series is newest first unless asked otherwise (M7-D07).
		if key, ok := defaultSort(t); ok {
			return []sortKey{key}, nil
		}
	}
	keys := make([]sortKey, 0, len(sorts)+1)
	seen := make(map[uuid.UUID]bool, len(sorts))
	for _, sort := range sorts {
		field, ok := t.Field(sort.FieldID)
		if !ok {
			return nil, kernel.Invalid("The sort names a field that the table does not have.")
		}
		if seen[field.ID] {
			return nil, kernel.Invalid("The sort names a field twice.")
		}
		seen[field.ID] = true
		if t.Access.Handling(field.ID) != "" {
			return nil, kernel.Invalid(fmt.Sprintf("The field \"%s\" holds personal data in a reduced form and cannot be sorted.", field.Name))
		}
		typ := s.mustType(field.Type)
		if !typ.Sortable() {
			return nil, kernel.Invalid(fmt.Sprintf("A table cannot be sorted by the field \"%s\".", field.Name))
		}
		key := sortKey{field: field, typ: typ, text: isText(field), onID: timeSortsOnID(t, field)}
		switch sort.Direction {
		case "", api.Ascending:
			key.asc = true
		case api.Descending:
			key.asc = false
		default:
			return nil, kernel.Invalid("A sort direction is either \"asc\" or \"desc\".")
		}
		if field.Type == fieldtypes.Number {
			var o struct {
				Format string `json:"format"`
			}
			_ = json.Unmarshal(field.Options, &o)
			if o.Format != "" && o.Format != fieldtypes.FormatInteger {
				key.cast = "::numeric"
			}
		}
		if field.Type == fieldtypes.Formula {
			var o fieldtypes.FormulaOptions
			_ = json.Unmarshal(field.Options, &o)
			if o.ResultType == "number" {
				key.cast = "::numeric"
			}
		}
		keys = append(keys, key)
	}
	return keys, nil
}

// sortExpression writes a sort expression into b, together with the
// parameters it needs, and returns the expression.
func (s *Service) sortExpression(b *sqlbuilder.Builder, t tables.Table, key sortKey) (string, error) {
	if key.onID {
		return column(t, colID), nil
	}
	col, err := fieldExpression(b, t, key.field)
	if err != nil {
		return "", err
	}
	expr, params := key.typ.SortExpression(key.field.Options, col)
	if len(params) != 0 {
		expr = sqlbuilder.Shift(expr, b.Len())
	}
	b.Args(params...)
	if key.text {
		// Orders and compares text in the person's language. Equality is not
		// affected: the collations in use are deterministic.
		expr = b.Collate(expr)
	}
	return expr, nil
}

// isText reports a field whose value is text that people read in order.
func isText(f tables.Field) bool {
	switch f.Type {
	case fieldtypes.Text, fieldtypes.LongText, fieldtypes.Email, fieldtypes.URL:
		return true
	case fieldtypes.Formula:
		return formulaResultType(f) == "text"
	}
	return false
}

// afterCursor builds the predicate "comes after the row the cursor names".
//
// It is built from the last sort key backwards. At each level, a row comes
// after the cursor's row when it is past that key, or equal on it and past the
// next keys. Because empty values sort last in both directions, a key past a
// non-empty value includes every empty one, and a key past an empty value has
// nothing left but other empty ones.
func (s *Service) afterCursor(b *sqlbuilder.Builder, t tables.Table, sorts []sortKey, cur *pageCursor) (string, error) {
	if len(cur.K) != len(sorts) {
		return "", kernel.Invalid("The cursor does not match the sort. Request a first page without a cursor.")
	}
	past := column(t, colID) + " > " + b.Placeholder(cur.ID)

	for i := len(sorts) - 1; i >= 0; i-- {
		key := sorts[i]
		sorted, err := s.sortExpression(b, t, key)
		if err != nil {
			return "", err
		}
		expr := "(" + sorted + ")"
		var step, tie string
		if key.onID {
			// The id of the cursor's row is the key itself.
			compare := " > "
			if !key.asc {
				compare = " < "
			}
			id := b.Placeholder(cur.ID)
			past = "(" + expr + compare + id + " OR (" + expr + " = " + id + " AND " + past + "))"
			continue
		}
		if fieldtypes.IsNull(cur.K[i]) {
			step, tie = "FALSE", expr+" IS NULL"
		} else {
			param, err := key.typ.SortParam(key.field.Options, cur.K[i])
			if err != nil {
				return "", kernel.Invalid("The cursor no longer matches the table. Request a first page without a cursor.")
			}
			compare := ">"
			if !key.asc {
				compare = "<"
			}
			p := "(" + b.Placeholder(param) + key.cast + ")"
			step = "(" + expr + " " + compare + " " + p + " OR " + expr + " IS NULL)"
			tie = "(" + expr + " IS NOT DISTINCT FROM " + p + ")"
		}
		past = "(" + step + " OR (" + tie + " AND " + past + "))"
	}
	return past, nil
}

// filterPredicate compiles a filter tree into one predicate.
func (s *Service) filterPredicate(b *sqlbuilder.Builder, t tables.Table, f api.Filter, depth int) (string, error) {
	if depth > maxFilterDepth {
		return "", kernel.Invalid("The filter is nested too deeply.")
	}
	switch f.Operator {
	case "and", "or":
		if len(f.Args) == 0 {
			return "", kernel.Invalid("An \"and\" or \"or\" group needs at least one condition.")
		}
		if len(f.Args) > maxFilterArgs {
			return "", kernel.Invalid(fmt.Sprintf("A group may hold at most %d conditions.", maxFilterArgs))
		}
		predicates := make([]string, 0, len(f.Args))
		for _, arg := range f.Args {
			predicate, err := s.filterPredicate(b, t, arg, depth+1)
			if err != nil {
				return "", err
			}
			predicates = append(predicates, predicate)
		}
		if f.Operator == "and" {
			return sqlbuilder.And(predicates), nil
		}
		return sqlbuilder.Or(predicates), nil
	default:
		if f.FieldID == nil {
			return "", kernel.Invalid("A condition needs a field.")
		}
		field, ok := t.Field(*f.FieldID)
		if !ok {
			return "", kernel.Invalid("A condition names a field that the table does not have.")
		}
		op, err := fieldtypes.ParseOperator(f.Operator)
		if err != nil {
			return "", err
		}
		if handling := t.Access.Handling(field.ID); handling != "" {
			return reducedPredicate(b, t, field, handling, op, f.Value)
		}
		typ := s.mustType(field.Type)
		if !offers(typ, op) {
			return "", kernel.Invalid(fmt.Sprintf("The operator %q does not apply to the field %q.", op, field.Name))
		}
		raw, err := json.Marshal(f.Value)
		if err != nil {
			return "", kernel.Invalid("The filter value could not be read.")
		}
		if isLink(field.Type) {
			// A link has no column: the predicate reads the links table, which
			// needs the record's own id and not just a column name.
			return linkPredicate(b, t, field, op, raw)
		}
		part := sqlbuilder.New().WithCollation(b.Collation())
		col, err := fieldExpression(part, t, field)
		if err != nil {
			return "", err
		}
		if err := typ.Filter(part, field.Options, col, op, raw); err != nil {
			return "", err
		}
		sql, args := part.Build()
		b.Args(args...)
		predicate := sqlbuilder.Shift(sql, b.Len()-len(args))
		if onID := timeRangeOnID(b, t, field, op, raw); onID != "" { // M7-D07: partition pruning
			predicate = "(" + predicate + " AND " + onID + ")"
		}
		return predicate, nil
	}
}

// VisibleFilter returns the filter without the conditions on fields the
// table does not have, as a saved view applies it to a member who may not see
// every field (docs/PERMISSIONS.md). A group left without conditions goes
// too; nil means no filter is left.
func VisibleFilter(t tables.Table, f *api.Filter) *api.Filter {
	if f == nil {
		return nil
	}
	switch f.Operator {
	case "and", "or":
		args := make([]api.Filter, 0, len(f.Args))
		for i := range f.Args {
			if kept := VisibleFilter(t, &f.Args[i]); kept != nil {
				args = append(args, *kept)
			}
		}
		if len(args) == 0 {
			return nil
		}
		out := *f
		out.Args = args
		return &out
	default:
		if f.FieldID == nil {
			return f
		}
		if _, ok := t.Field(*f.FieldID); !ok {
			return nil
		}
		return f
	}
}

// VisibleSorts returns the sorts on fields the table has.
func VisibleSorts(t tables.Table, sorts []api.Sort) []api.Sort {
	out := make([]api.Sort, 0, len(sorts))
	for _, s := range sorts {
		if _, ok := t.Field(s.FieldID); ok {
			out = append(out, s)
		}
	}
	return out
}

// ValidateViewQuery checks saved filters and sorts against the same rules as
// a live records query.
func (s *Service) ValidateViewQuery(t tables.Table, sorts []api.Sort, filter *api.Filter) error {
	if _, err := s.sortKeys(t, sorts); err != nil {
		return err
	}
	if filter != nil {
		_, err := s.filterPredicate(sqlbuilder.New(), t, *filter, 0)
		return err
	}
	return nil
}

func (s *Service) viewPredicates(b *sqlbuilder.Builder, t tables.Table, q Query) ([]string, error) {
	var predicates []string
	if q.Filter != nil {
		predicate, err := s.filterPredicate(b, t, *q.Filter, 0)
		if err != nil {
			return nil, err
		}
		predicates = append(predicates, predicate)
	}
	if q.CalendarWindow != nil {
		filter, err := calendarFilter(t, *q.CalendarWindow)
		if err != nil {
			return nil, err
		}
		predicate, err := s.filterPredicate(b, t, filter, 0)
		if err != nil {
			return nil, err
		}
		predicates = append(predicates, predicate)
	}
	if search := strings.TrimSpace(q.Search); search != "" {
		if q.searchWords { // M7-D09
			predicates = append(predicates, wordsPredicate(b, t, FullTextFields(t, q.SearchFieldIDs), q))
			return predicates, nil
		}
		predicate, err := searchPredicate(b, t, q.SearchFieldIDs, search)
		if err != nil {
			return nil, err
		}
		predicates = append(predicates, predicate)
	}
	return predicates, nil
}

func calendarFilter(t tables.Table, window api.CalendarWindow) (api.Filter, error) {
	boundary := func(id uuid.UUID, date, datetime string) (string, error) {
		field, ok := t.Field(id)
		switch {
		case ok && field.Type == fieldtypes.Date && date != "":
			return date, nil
		case ok && field.Type == fieldtypes.DateTime && datetime != "":
			return datetime, nil
		default:
			return "", kernel.Invalid("Calendar windows need date or date and time fields from the table and valid boundaries.")
		}
	}
	from, err := boundary(window.StartFieldID, window.FromDate, window.FromDateTime)
	if err != nil {
		return api.Filter{}, err
	}
	before, err := boundary(window.StartFieldID, window.BeforeDate, window.BeforeDateTime)
	if err != nil {
		return api.Filter{}, err
	}
	startsInWindow := api.Filter{FieldID: &window.StartFieldID, Operator: "gte", Value: from}
	continuesInWindow := startsInWindow
	if window.EndFieldID != nil {
		endFrom, err := boundary(*window.EndFieldID, window.FromDate, window.FromDateTime)
		if err != nil {
			return api.Filter{}, err
		}
		continuesInWindow = api.Filter{Operator: "or", Args: []api.Filter{
			startsInWindow, {FieldID: window.EndFieldID, Operator: "gte", Value: endFrom},
		}}
	}
	return api.Filter{Operator: "and", Args: []api.Filter{
		{FieldID: &window.StartFieldID, Operator: "lt", Value: before}, continuesInWindow,
	}}, nil
}

func searchPredicate(b *sqlbuilder.Builder, t tables.Table, ids []uuid.UUID, search string) (string, error) {
	included := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		included[id] = true
	}
	var matches []string
	term := ""
	literalMatch := func(expr string) string {
		if term == "" {
			term = b.Placeholder(search)
		}
		return "strpos(lower(" + expr + "), lower(" + term + ")) > 0"
	}
	for _, f := range t.Fields {
		if ids != nil && !included[f.ID] {
			continue
		}
		if t.Access.Handling(f.ID) != "" {
			// A reduced form cannot be searched: the search would match the
			// value it hides.
			if ids != nil {
				return "", kernel.Invalid(fmt.Sprintf("The field \"%s\" holds personal data in a reduced form and cannot be searched.", f.Name))
			}
			continue
		}
		if !f.HasColumn() && !isSystem(f.Type) {
			// A link holds record ids, not text to search.
			continue
		}
		col := column(t, f.PhysicalName)
		switch f.Type {
		case fieldtypes.SingleSelect, fieldtypes.MultiSelect:
			var opts struct {
				Options []fieldtypes.SelectOption `json:"options"`
			}
			if err := json.Unmarshal(f.Options, &opts); err != nil {
				return "", fmt.Errorf("records: read search options: %w", err)
			}
			var matchingIDs []string
			for _, option := range opts.Options {
				if strings.Contains(strings.ToLower(option.Name), strings.ToLower(search)) {
					matchingIDs = append(matchingIDs, option.ID)
				}
			}
			if len(matchingIDs) == 0 {
				continue
			}
			param := b.Placeholder(matchingIDs) + "::text[]"
			if f.Type == fieldtypes.MultiSelect {
				matches = append(matches, col+" && "+param)
			} else {
				matches = append(matches, col+" = ANY("+param+")")
			}
		case fieldtypes.Collaborator, fieldtypes.CreatedBy, fieldtypes.LastModifiedBy:
			// Only names of users who still belong to this workspace are
			// exposed in the grid and eligible for search.
			workspace := b.Placeholder(t.WorkspaceID)
			matches = append(matches, `EXISTS (
				SELECT 1 FROM deskdb.memberships m JOIN deskdb.users u ON u.id = m.user_id
				WHERE m.workspace_id = `+workspace+" AND u.id = "+col+" AND "+literalMatch("u.name")+")")
		case fieldtypes.LongText:
			var opts struct {
				Rich bool `json:"richText"`
			}
			_ = json.Unmarshal(f.Options, &opts)
			if opts.Rich {
				col = "regexp_replace(" + col + ", '<[^>]*>', ' ', 'g')"
			}
			matches = append(matches, literalMatch(col))
		default:
			matches = append(matches, literalMatch(col+"::text"))
		}
	}
	if len(matches) == 0 {
		return "FALSE", nil
	}
	return sqlbuilder.Or(matches), nil
}

func offers(typ fieldtypes.Type, op fieldtypes.Operator) bool {
	for _, candidate := range typ.Operators() {
		if candidate == op {
			return true
		}
	}
	return false
}

// ------------------------------------------------------------- cursors

func encodeCursor(cur pageCursor) (string, error) {
	raw, err := json.Marshal(struct {
		K  []json.RawMessage `json:"k"`
		ID string            `json:"id"`
	}{K: cur.K, ID: cur.ID.String()})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func decodeCursor(cursor string) (pageCursor, error) {
	if len(cursor) > 8192 {
		return pageCursor{}, kernel.Invalid("The cursor is not valid.")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cursor))
	if err != nil {
		return pageCursor{}, kernel.Invalid("The cursor is not valid.")
	}
	var decoded struct {
		K  []json.RawMessage `json:"k"`
		ID string            `json:"id"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return pageCursor{}, kernel.Invalid("The cursor is not valid.")
	}
	id, err := uuid.Parse(decoded.ID)
	if err != nil {
		return pageCursor{}, kernel.Invalid("The cursor is not valid.")
	}
	return pageCursor{K: decoded.K, ID: id}, nil
}

// ------------------------------------------------------------- reading

// Query returns one page of records of a table.
func (s *Service) Query(ctx context.Context, actor auth.Actor, tableID uuid.UUID, q Query) (api.RecordsPage, error) {
	var page api.RecordsPage
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRead)
		if err != nil {
			return err
		}
		page, err = s.queryPage(ctx, tx, t, q)
		return err
	})
	return page, err
}

// PageIn selects a page of records of a table that the caller has loaded
// under the schema lock inside tx, and checked access to itself. It is for
// modules that read several tables of one base in a transaction, such as the
// base search.
func (s *Service) PageIn(ctx context.Context, tx pgx.Tx, t tables.Table, q Query) (api.RecordsPage, error) {
	return s.queryPage(ctx, tx, t, q)
}

// QueryShared reads an already authorized table within the caller's transaction.
// The caller must enforce the capability and supply the saved view query.
func (s *Service) QueryShared(ctx context.Context, tx pgx.Tx, t tables.Table, q Query) (api.RecordsPage, error) {
	page, err := s.queryPage(ctx, tx, t, q)
	if err == nil && len(q.FieldIDs) == 0 {
		for i := range page.Records {
			page.Records[i].Values = map[string]any{}
		}
	}
	return page, err
}

func (s *Service) queryPage(ctx context.Context, tx pgx.Tx, t tables.Table, q Query) (api.RecordsPage, error) {
	// M7-D08: a list of a large table runs under the list timeout.
	rows, large := s.largeTable(ctx, t)
	if !large {
		return s.queryPageIn(ctx, tx, t, q, rows, false)
	}
	return s.listWithTimeout(ctx, tx, t, q, time.Now(), func() (api.RecordsPage, error) {
		return s.queryPageIn(ctx, tx, t, q, rows, true)
	})
}

func (s *Service) queryPageIn(ctx context.Context, tx pgx.Tx, t tables.Table, q Query, estimate int64, large bool) (api.RecordsPage, error) {
	var err error
	t = t.WithReduced() // the fields a requester gets in a reduced form (M6-A20)
	started := time.Now()
	limit := q.Limit
	switch {
	case limit == 0:
		limit = defaultPage
	case limit < 0 || limit > maxPage:
		return api.RecordsPage{}, kernel.Invalid(fmt.Sprintf("A page holds between 1 and %d records.", maxPage))
	}

	var cur *pageCursor
	if q.Cursor != "" {
		decoded, err := decodeCursor(q.Cursor)
		if err != nil {
			return api.RecordsPage{}, err
		}
		cur = &decoded
	}
	if q.collation, err = s.collationFor(ctx, t); err != nil {
		return api.RecordsPage{}, err
	}
	if q, err = s.planSearch(ctx, tx, t, q); err != nil { // M7-D09
		return api.RecordsPage{}, err
	}
	c, err := s.compile(t, q, limit, cur)
	if err != nil {
		return api.RecordsPage{}, err
	}

	read, keys, err := s.pageRows(ctx, tx, t, q, c, limit)
	if err != nil {
		return api.RecordsPage{}, err
	}
	if err := s.attachLinks(ctx, tx, t, read); err != nil {
		return api.RecordsPage{}, err
	}
	if err := s.attachDerived(ctx, tx, t, read, uuid.Nil); err != nil {
		return api.RecordsPage{}, err
	}
	page := api.RecordsPage{Records: make([]api.Record, 0, len(read))}
	if q.searchWords { // M7-D09
		page.Matching = MatchingWords
	}
	for _, record := range read {
		page.Records = append(page.Records, s.project(record, q.FieldIDs))
	}
	if len(page.Records) > limit {
		page.Records = page.Records[:limit]
		if page.NextCursor, err = encodeCursor(keys[limit-1]); err != nil {
			return api.RecordsPage{}, err
		}
	}

	s.recordShape(t.ID, q, started) // M7-D02
	if q.IncludeCount {
		total, kind, ok, err := s.countOf(ctx, tx, t, q, estimate, large) // M7-D08
		if err != nil {
			return api.RecordsPage{}, err
		}
		if ok {
			page.Total, page.CountKind = &total, kind
		}
	}
	return page, nil
}

// pageRows runs the page statement and reads its rows (one more than the
// limit, which tells whether there is a next page). M7-D09: a word search for
// a common word is tried first with bitmap scans off, which makes PostgreSQL
// walk the records in the order of the page and stop at the limit, for a
// short time; when that takes too long the statement runs again with the
// planner's own choice (see wordsTrial).
func (s *Service) pageRows(ctx context.Context, tx pgx.Tx, t tables.Table, q Query, c compiled, limit int) ([]api.Record, []pageCursor, error) {
	if q.searchWords && q.wordsQuery != "" && !q.wordsFew {
		read, keys, ok, err := s.wordsTrial(ctx, tx, t, c, limit)
		if err != nil || ok {
			return read, keys, err
		}
	}
	return s.readPageRows(ctx, tx, t, c, limit)
}

// wordsTrialTimeout bounds the first try of a common-word search.
const wordsTrialTimeout = "150ms"

// wordsTrial runs the page statement in a savepoint with bitmap scans off and
// a short statement timeout. ok is false when the timeout hit: the savepoint
// is rolled back and the caller runs the statement again. The savepoint is
// always rolled back (the statement reads only), which also ends the settings.
func (s *Service) wordsTrial(ctx context.Context, tx pgx.Tx, t tables.Table, c compiled, limit int) (read []api.Record, keys []pageCursor, ok bool, err error) {
	sub, err := tx.Begin(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	defer func() { _ = sub.Rollback(ctx) }()
	for _, set := range []string{"SET LOCAL enable_bitmapscan = off", "SET LOCAL statement_timeout = '" + wordsTrialTimeout + "'"} {
		if _, err := sub.Exec(ctx, set); err != nil {
			return nil, nil, false, err
		}
	}
	read, keys, err = s.readPageRows(ctx, sub, t, c, limit)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "57014" {
		return nil, nil, false, nil
	}
	return read, keys, err == nil, err
}

// readPageRows runs the page statement and decodes its rows.
func (s *Service) readPageRows(ctx context.Context, tx pgx.Tx, t tables.Table, c compiled, limit int) ([]api.Record, []pageCursor, error) {
	rows, err := tx.Query(ctx, c.sql, append([]any{pgx.QueryExecModeDescribeExec}, c.args...)...)
	if err != nil {
		return nil, nil, fmt.Errorf("records: query: %w", err)
	}
	defer rows.Close()

	read := make([]api.Record, 0, limit+1)
	keys := make([]pageCursor, 0, limit+1)
	for rows.Next() {
		record, key, err := s.readRow(rows, t, c)
		if err != nil {
			return nil, nil, err
		}
		read = append(read, record)
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("records: query: %w", err)
	}
	return read, keys, nil
}

// project keeps only the requested values and errors. Field ids the table
// does not have are ignored.
func (s *Service) project(record api.Record, fieldIDs []uuid.UUID) api.Record {
	if len(fieldIDs) == 0 {
		return record
	}
	kept := make(map[string]any, len(fieldIDs))
	for _, id := range fieldIDs {
		if value, ok := record.Values[id.String()]; ok {
			kept[id.String()] = value
		}
	}
	record.Values = kept
	if len(record.Errors) > 0 {
		keptErrors := make(map[string]api.EvaluationError, len(fieldIDs))
		for _, id := range fieldIDs {
			if failure, ok := record.Errors[id.String()]; ok {
				keptErrors[id.String()] = failure
			}
		}
		record.Errors = keptErrors
	}
	return record
}

// readRow scans one row into a record and the cursor key that continues
// after it.
func (s *Service) readRow(rows pgx.Rows, t tables.Table, c compiled) (api.Record, pageCursor, error) {
	var (
		id        uuid.UUID
		createdAt time.Time
		createdBy *uuid.UUID
		updatedAt time.Time
		updatedBy *uuid.UUID
	)
	values := make([]any, len(c.fields))
	targets := make([]any, len(values))
	for i := range values {
		targets[i] = &values[i]
	}
	matches := make([]bool, len(c.colorRules))
	codes := make([]*string, len(c.failures))
	targets = append([]any{&id, &createdAt, &createdBy, &updatedAt, &updatedBy}, targets...)
	for i := range codes {
		targets = append(targets, &codes[i])
	}
	for i := range matches {
		targets = append(targets, &matches[i])
	}
	if err := rows.Scan(targets...); err != nil {
		return api.Record{}, pageCursor{}, fmt.Errorf("records: read row: %w", err)
	}

	record, decoded, err := s.decode(t, c.fields, id, createdAt, createdBy, updatedAt, updatedBy, values)
	if err != nil {
		return api.Record{}, pageCursor{}, err
	}
	for i, f := range c.failures {
		if codes[i] != nil {
			setFailure(&record, f.ID, *codes[i])
		}
	}
	applyColors(&record, c.colors, c.colorRules, matches)
	key := pageCursor{K: make([]json.RawMessage, len(c.sorts)), ID: id}
	for i, sort := range c.sorts {
		key.K[i] = decoded[sort.field.ID]
	}
	return record, key, nil
}

// selectColumns writes the SELECT list of a full row: the id, the system
// timestamps and actors, the column of every field that owns one, and, for a
// formula that can fail on data, the code of the failure it hit, which is
// NULL when the value did not fail. It returns the formulas it wrote such a
// column for, in order.
//
// The failure column is read only when the value is NULL: a failure is only
// ever shown in place of a blank, so a value that a function kept despite a
// failing argument, as MIN keeps one, is shown and never a failure.
func selectColumns(b *sqlbuilder.Builder, t tables.Table, fields []tables.Field) ([]tables.Field, error) {
	b.SQL("SELECT ").SQL(column(t, colID)).
		SQL(", ").SQL(column(t, colCreatedAt)).
		SQL(", ").SQL(column(t, colCreatedBy)).
		SQL(", ").SQL(column(t, colUpdatedAt)).
		SQL(", ").SQL(column(t, colUpdatedBy))
	var failures []tables.Field
	var failureColumns []string
	for _, f := range fields {
		expr, failure, err := fieldProjection(b, t, f)
		if err != nil {
			return nil, err
		}
		b.SQL(", ").SQL(expr)
		if failure == formulas.NoFailure {
			continue
		}
		failureColumns = append(failureColumns, ", CASE WHEN ("+expr+") IS NULL THEN "+failure+" END")
		failures = append(failures, f)
	}
	for _, projection := range failureColumns {
		b.SQL(projection)
	}
	return failures, nil
}

// setFailure records why a computed field has no value for a record.
func setFailure(record *api.Record, fieldID uuid.UUID, code string) {
	if record.Errors == nil {
		record.Errors = make(map[string]api.EvaluationError)
	}
	record.Errors[fieldID.String()] = api.EvaluationError{Code: code, Message: formulas.FailureMessage(code)}
}

// decode turns one scanned row into a record. It also returns every field's
// value in canonical JSON, which the paging key and the trash snapshot need.
func (s *Service) decode(t tables.Table, fields []tables.Field, id uuid.UUID, createdAt time.Time, createdBy *uuid.UUID, updatedAt time.Time, updatedBy *uuid.UUID, values []any) (api.Record, map[uuid.UUID]json.RawMessage, error) {
	decoded := make(map[uuid.UUID]json.RawMessage, len(t.Fields))
	for i, f := range fields {
		raw, err := s.decodeValue(t, f, values[i])
		if err != nil {
			return api.Record{}, nil, fmt.Errorf("records: decode %s: %w", f.Name, err)
		}
		decoded[f.ID] = raw
	}
	// A system field shows a timestamp or actor column every row already has.
	for _, f := range t.Fields {
		if !isSystem(f.Type) {
			continue
		}
		var sysVal any
		switch f.Type {
		case fieldtypes.CreatedTime:
			sysVal = createdAt
		case fieldtypes.LastModifiedTime:
			sysVal = updatedAt
		case fieldtypes.CreatedBy:
			if createdBy != nil {
				sysVal = *createdBy
			}
		case fieldtypes.LastModifiedBy:
			if updatedBy != nil {
				sysVal = *updatedBy
			}
		}
		raw, err := s.mustType(f.Type).Decode(f.Options, sysVal)
		if err != nil {
			return api.Record{}, nil, fmt.Errorf("records: decode %s: %w", f.Name, err)
		}
		decoded[f.ID] = raw
	}

	record := api.Record{
		ID: id, CreatedAt: createdAt.UTC(), UpdatedAt: updatedAt.UTC(),
		Values: make(map[string]any, len(decoded)),
	}
	for _, f := range t.Fields {
		raw := decoded[f.ID]
		if fieldtypes.IsNull(raw) {
			continue
		}
		// A number stays as it was stored, digit for digit.
		var value any
		if err := kernel.Unmarshal(raw, &value); err != nil {
			return api.Record{}, nil, fmt.Errorf("records: decode %s: %w", f.Name, err)
		}
		record.Values[f.ID.String()] = value
	}
	return record, decoded, nil
}

// count returns how many records match a query's filter.
func (s *Service) count(ctx context.Context, tx db.Querier, t tables.Table, q Query) (int64, error) {
	b := sqlbuilder.New().WithCollation(q.collation).SQL("SELECT count(*) FROM ").QualIdent(t.SchemaName, t.PhysicalName)
	predicates, err := s.viewPredicates(b, t, q)
	if err != nil {
		return 0, err
	}
	if len(predicates) > 0 {
		b.SQL(" WHERE ").SQL(sqlbuilder.And(predicates))
	}
	sql, args := b.Build()
	var total int64
	if err := tx.QueryRow(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...).Scan(&total); err != nil {
		return 0, fmt.Errorf("records: count: %w", err)
	}
	return total, nil
}

// SubmitPublished creates a single record under a capability, without granting table access.
func (s *Service) SubmitPublished(ctx context.Context, actor auth.Actor, tokenHash []byte, values map[string]any) error {
	_, err := s.createRecords(ctx, actor, uuid.Nil, []api.RecordInput{{Values: values}}, nil, tokenHash)
	return err
}
