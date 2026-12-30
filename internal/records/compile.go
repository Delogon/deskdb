package records

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	kpage "github.com/Delogon/deskdb/internal/kernel/page"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/google/uuid"
)

// pageCursor holds the sort key of the row a page continues after.
type pageCursor struct {
	// K holds one value per sort, in canonical JSON.
	K  []json.RawMessage `json:"k"`
	ID uuid.UUID         `json:"id"`
}

// Cursor returns the page cursor that continues after the record id, whose
// values for the query's sorts are keys (canonical JSON, one per sort).
func Cursor(keys []json.RawMessage, id uuid.UUID) string {
	return kpage.Encode(pageCursor{K: keys, ID: id})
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
// record's own row. A system field shows a column every table already has, a
// link keeps its values in the links table, and a derived field is worked out
// from the linked records later, so none of them is selected here.
func dataFields(fields []tables.Field) []tables.Field {
	out := make([]tables.Field, 0, len(fields))
	for _, f := range fields {
		if !isSystem(f.Type) && !isLink(f.Type) && !f.IsDerived() {
			out = append(out, f)
		}
	}
	return out
}

// isSystem reports a field type that shows a system column.
func isSystem(id fieldtypes.ID) bool {
	typ, ok := fieldtypes.Builtin(id)
	return ok && typ.IsSystem()
}

func (s *Service) mustType(id fieldtypes.ID) fieldtypes.Type {
	t, ok := s.tables.FieldType(id)
	if !ok {
		panic("records: field type is not registered: " + id)
	}
	return t
}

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
		if !fieldtypes.SortableWith(typ, field.Options) {
			return nil, kernel.Invalid(fmt.Sprintf("A table cannot be sorted by the field \"%s\".%s", field.Name, whyDerived(field)))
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
		if !offers(typ, field, op) {
			return "", kernel.Invalid(fmt.Sprintf("The operator %q does not apply to the field %q.%s", op, field.Name, whyDerived(field)))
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
// every field (docs/PERMISSIONS.md), and without those on fields that have
// become calculated from linked records since the view was saved, as the app
// drops them. A group left without conditions goes too; nil means no filter
// is left.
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
		if field, ok := t.Field(*f.FieldID); !ok || field.IsDerived() {
			return nil
		}
		return f
	}
}

// FilterVisible reports whether VisibleFilter keeps every condition of f.
func FilterVisible(t tables.Table, f *api.Filter) bool {
	if f == nil {
		return true
	}
	if f.Operator == "and" || f.Operator == "or" {
		return !slices.ContainsFunc(f.Args, func(arg api.Filter) bool { return !FilterVisible(t, &arg) })
	}
	if f.FieldID == nil {
		return true
	}
	field, ok := t.Field(*f.FieldID)
	return ok && !field.IsDerived()
}

// VisibleSorts returns the sorts on fields the table has and can still be
// sorted by, like VisibleFilter.
func VisibleSorts(t tables.Table, sorts []api.Sort) []api.Sort {
	out := make([]api.Sort, 0, len(sorts))
	for _, s := range sorts {
		if field, ok := t.Field(s.FieldID); ok && !field.IsDerived() {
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
			options, err := fieldtypes.SelectOptionsOf(f.Options)
			if err != nil {
				return "", fmt.Errorf("records: read search options: %w", err)
			}
			var matchingIDs []string
			for _, option := range options {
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

func offers(typ fieldtypes.Type, field tables.Field, op fieldtypes.Operator) bool {
	return !field.IsDerived() && slices.Contains(typ.Operators(), op)
}

// whyDerived is the sentence that explains why a derived field cannot be used
// in a query, to append to the refusal; it is empty for any other field.
func whyDerived(field tables.Field) string {
	if !field.IsDerived() {
		return ""
	}
	return " Its value is calculated from linked records, so it can be shown but not sorted, filtered, grouped or summarised."
}
