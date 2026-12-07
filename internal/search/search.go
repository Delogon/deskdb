// Package search finds the records, tables, views and fields of a base by
// name.
//
// One search covers a whole base. The text matches the names of tables, views
// and fields and the values of records, the way the search of a table's grid
// does. Results come in a fixed order: the tables, then the views, the fields
// and the records, each where its table comes. A page can therefore continue
// after the last result of the page before it.
//
// Only what the viewer may see is searched: nothing in the trash, no view
// that is another user's personal view, no field that is not live, and no
// table or field that granular permissions hide from the viewer's role.
package search

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/bases"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
)

// Bounds of what one search may do.
const (
	defaultLimit = 20
	maxLimit     = 50
	// maxSearchRunes bounds the search text, like the search of a grid.
	maxSearchRunes = 200
	maxCursorBytes = 2048
)

// Service searches bases.
type Service struct {
	pool    *pgxpool.Pool
	bases   *bases.Service
	tables  *tables.Service
	records *records.Service
	// ft chooses between the two kinds of record search and bounds the time
	// of large tables (SetFullText, M7-D09). Nil: every table is searched for
	// any part of a word, without a time bound.
	ft *FullText
	// meaning serves the modes meaning and hybrid (SetMeaning, M7-D16). Nil:
	// only the text search exists.
	meaning *Meaning
}

// SetFullText wires the full-text index of large tables.
func (s *Service) SetFullText(ft *FullText) { s.ft = ft }

// New creates the service. Access is checked through the bases service, which
// knows the workspace a base belongs to.
func New(pool *pgxpool.Pool, basesSvc *bases.Service, tablesSvc *tables.Service, recordsSvc *records.Service) *Service {
	return &Service{pool: pool, bases: basesSvc, tables: tablesSvc, records: recordsSvc}
}

// Query searches a base.
type Query struct {
	// Text is found in names and in record values, as written, ignoring case.
	Text string
	// Limit is the page size, up to maxLimit. Zero selects the default.
	Limit int
	// Cursor continues after the page it came from.
	Cursor string
	// Mode is text (the default), meaning or hybrid (M7-D16).
	Mode string
}

// Search returns one page of what a base holds that matches the text.
func (s *Service) Search(ctx context.Context, actor auth.Actor, baseID uuid.UUID, q Query) (api.SearchPage, error) {
	term := strings.TrimSpace(q.Text)
	if term == "" {
		return api.SearchPage{}, kernel.Invalid("The search text must have at least 1 character.")
	}
	if utf8.RuneCountInString(term) > maxSearchRunes {
		return api.SearchPage{}, kernel.Invalid(fmt.Sprintf("The search text must have at most %d characters.", maxSearchRunes))
	}
	limit := q.Limit
	switch {
	case limit == 0:
		limit = defaultLimit
	case limit < 0 || limit > maxLimit:
		return api.SearchPage{}, kernel.Invalid(fmt.Sprintf("A page holds between 1 and %d results.", maxLimit))
	}
	var cur *cursor
	if q.Cursor != "" {
		decoded, err := decodeCursor(q.Cursor)
		if err != nil {
			return api.SearchPage{}, err
		}
		cur = &decoded
	}

	// The check of reading the base: it must exist, and the viewer must
	// belong to its workspace. Everything a search can find is reached
	// through the base.
	base, err := s.bases.Get(ctx, actor, baseID)
	if err != nil {
		return api.SearchPage{}, err
	}

	// M7-D16: the modes beyond text.
	if page, handled, err := s.byMeaning(ctx, actor, base, q, term, limit); handled {
		return page, err
	}

	var page api.SearchPage
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		all, err := s.tables.LockTables(ctx, tx, baseID)
		if err != nil {
			return err
		}
		// Granular permissions: a table or field hidden from the viewer's
		// role is not searched, and neither is anything computed from it.
		access, err := s.tables.AccessOf(ctx, tx, actor.UserID, base.WorkspaceID, baseID)
		if err != nil {
			return err
		}
		list := make([]tables.Table, 0, len(all))
		for _, t := range all {
			if access.TableVisible(t.ID) {
				list = append(list, t)
			}
		}
		page, err = s.page(ctx, tx, baseID, actor.UserID, list, term, limit, cur, access)
		return err
	})
	return page, err
}

// ------------------------------------------------------------- the page

// kind is what a result is. The kinds are in the order of the results.
type kind int

const (
	kindTable kind = iota
	kindView
	kindField
	kindRecord
)

// name is the kind as the client sees it.
func (k kind) name() string {
	switch k {
	case kindTable:
		return "table"
	case kindView:
		return "view"
	case kindField:
		return "field"
	default:
		return "record"
	}
}

// cursor says where a page continues. With a table, it is after the hit of
// Kind with the id S in that table; with After set, in the tables that come
// after it. Without a table, it is at the start of Kind: the page before ended
// with the last result of the kind before it. For records, S is the record
// engine's own cursor for the table's records.
type cursor struct {
	Kind  kind   `json:"k"`
	Table string `json:"t,omitempty"`
	After bool   `json:"a,omitempty"`
	S     string `json:"s,omitempty"`
}

// position is a cursor resolved against the base: the kind it is in, and
// either the start of that kind or the table and key of the hit it follows.
type position struct {
	kind       kind
	fresh      bool
	table      int
	afterTable bool
	// hit is the id of the view or field the page ended after, or the record
	// engine's cursor.
	hit   string
	view  *viewKey
	field *fieldKey
}

// viewKey is what views are sorted by inside a table, as views.List sorts.
type viewKey struct {
	personal  bool
	ordinal   int
	createdAt time.Time
}

// fieldKey is what fields are sorted by inside a table, as loadFields sorts.
type fieldKey struct {
	ordinal int
}

func (s *Service) page(ctx context.Context, tx pgx.Tx, baseID uuid.UUID, viewer uuid.UUID, list []tables.Table, term string, limit int, cur *cursor, access *tables.Access) (api.SearchPage, error) {
	page := api.SearchPage{Results: make([]api.SearchResult, 0, limit)}
	var pos *position
	if cur != nil {
		resolved, err := s.resolve(ctx, tx, baseID, viewer, list, *cur)
		if err != nil {
			return page, err
		}
		pos = resolved
	}

	// Each kind fills the page in turn. A kind is asked for one result more
	// than fits, which tells whether more of it remain.
	steps := []func(want int) (bool, error){
		func(want int) (bool, error) {
			return s.addTables(ctx, tx, &page, baseID, list, term, pos, want, access)
		},
		func(want int) (bool, error) {
			return s.addViews(ctx, tx, &page, baseID, viewer, list, term, pos, want, access)
		},
		func(want int) (bool, error) {
			return s.addFields(ctx, tx, &page, baseID, list, term, pos, want, access)
		},
		func(want int) (bool, error) { return s.addRecords(ctx, tx, &page, list, term, limit, pos, access) },
	}
	for k, step := range steps {
		// A kind the page before ended after has nothing left.
		if pos != nil && pos.kind > kind(k) {
			continue
		}
		if len(page.Results) == limit {
			// The kind before filled the page to its last result. The next
			// page starts at this kind, without looking at it now.
			page.NextCursor = encodeCursor(cursor{Kind: kind(k)})
			break
		}
		full, err := step(limit - len(page.Results))
		if err != nil {
			return page, err
		}
		if full {
			break
		}
	}
	return page, nil
}

// staleCursor is the answer to a cursor that names nothing the base has now.
var staleCursor = kernel.Invalid("The cursor no longer matches the base. Start a new search.")

// resolve finds where a cursor points in the base as it is now. A cursor that
// names something the base no longer has, or the viewer no longer sees, is
// refused rather than continued from the wrong place.
func (s *Service) resolve(ctx context.Context, tx pgx.Tx, baseID uuid.UUID, viewer uuid.UUID, list []tables.Table, cur cursor) (*position, error) {
	if cur.Table == "" {
		return &position{kind: cur.Kind, fresh: true}, nil
	}
	tableID, _ := uuid.Parse(cur.Table)
	pos := &position{kind: cur.Kind, afterTable: cur.After, hit: cur.S}
	for i := range list {
		if list[i].ID != tableID {
			continue
		}
		pos.table = i
		switch cur.Kind {
		case kindField:
			key, err := s.fieldKey(ctx, tx, tableID, mustID(cur.S))
			if err != nil {
				return nil, err
			}
			pos.field = key
		case kindView:
			key, err := s.viewKey(ctx, tx, baseID, viewer, tableID, mustID(cur.S))
			if err != nil {
				return nil, err
			}
			pos.view = key
		}
		return pos, nil
	}
	return nil, staleCursor
}

func mustID(id string) uuid.UUID {
	parsed, _ := uuid.Parse(id) // decodeCursor has checked the form.
	return parsed
}

// viewKey reads what a view is sorted by. The view must be one the viewer
// sees, on the terms of views.List.
func (s *Service) viewKey(ctx context.Context, tx pgx.Tx, baseID uuid.UUID, viewer, tableID, viewID uuid.UUID) (*viewKey, error) {
	var key viewKey
	err := tx.QueryRow(ctx, `
		SELECT v.ordinal, v.created_at, v.owner_user_id IS NOT NULL
		FROM deskdb.views v JOIN deskdb.tables t ON t.id = v.table_id
		WHERE v.id = $1 AND v.table_id = $2 AND t.base_id = $3
		  AND v.deleted_at IS NULL AND (v.owner_user_id IS NULL OR v.owner_user_id = $4)`,
		viewID, tableID, baseID, viewer).Scan(&key.ordinal, &key.createdAt, &key.personal)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, staleCursor
	}
	if err != nil {
		return nil, fmt.Errorf("search: read view: %w", err)
	}
	return &key, nil
}

// fieldKey reads what a field is sorted by. The field must be live.
func (s *Service) fieldKey(ctx context.Context, tx pgx.Tx, tableID, fieldID uuid.UUID) (*fieldKey, error) {
	var key fieldKey
	err := tx.QueryRow(ctx, `
		SELECT ordinal FROM deskdb.fields
		WHERE id = $1 AND table_id = $2 AND deleted_at IS NULL`, fieldID, tableID).Scan(&key.ordinal)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, staleCursor
	}
	if err != nil {
		return nil, fmt.Errorf("search: read field: %w", err)
	}
	return &key, nil
}

// --------------------------------------------------------------- names

// from is the start of every query over the names of a base: its tables, each
// joined to its base, so that a base in the trash has nothing. The base id
// follows as the first parameter.
const from = ` JOIN deskdb.bases b ON b.id = t.base_id
		WHERE t.base_id = `

// live is the condition that the table of a row, and its base, are not in
// the trash.
const live = ` AND t.deleted_at IS NULL AND b.deleted_at IS NULL`

// visible adds the condition that the table t is not hidden from the viewer's
// role.
func visible(b *sqlbuilder.Builder, access *tables.Access) {
	if hidden := access.HiddenTables(); len(hidden) > 0 {
		b.SQL(` AND t.id <> ALL(`).Param(hidden).SQL(`::uuid[])`)
	}
}

// tableOrder is how tables are sorted, as tables.List sorts them.
const tableOrder = `(t.ordinal, t.created_at, t.id)`

// matches adds the condition that a column's text contains the search text,
// ignoring case, as the search over record values does.
func matches(b *sqlbuilder.Builder, column, term string) *sqlbuilder.Builder {
	return b.SQL(` AND strpos(lower(`).SQL(column).SQL(`), lower(`).Param(term).SQL(`)) > 0`)
}

// tableKey adds the sort key of a table as parameters and returns it as a
// row to compare tableOrder with.
func tableKey(b *sqlbuilder.Builder, t tables.Table) string {
	return "(" + b.Placeholder(t.Ordinal) + "::integer, " +
		b.Placeholder(t.CreatedAt) + "::timestamptz, " +
		b.Placeholder(t.ID) + "::uuid)"
}

// query runs a statement of this package.
func query(ctx context.Context, tx pgx.Tx, b *sqlbuilder.Builder) (pgx.Rows, error) {
	sql, args := b.Build()
	rows, err := tx.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("search: query: %w", err)
	}
	return rows, nil
}

// afterTable writes the condition that a row comes after the sort key key:
// in a later table, or in that table after what the second condition says.
// Neither is written for a first page; the key is written only when the
// condition is.
func afterTable(b *sqlbuilder.Builder, key, condition string) {
	if key == "" {
		return
	}
	b.SQL(` AND (`).SQL(tableOrder).SQL(` > `).SQL(key)
	if condition != "" {
		b.SQL(` OR (`).SQL(tableOrder).SQL(` = `).SQL(key).SQL(` AND `).SQL(condition).SQL(`)`)
	}
	b.SQL(`)`)
}

// addTables appends the tables whose name matches. It reports whether the page
// is full, and sets the cursor when it is.
func (s *Service) addTables(ctx context.Context, tx pgx.Tx, page *api.SearchPage, baseID uuid.UUID, list []tables.Table, term string, pos *position, want int, access *tables.Access) (bool, error) {
	b := sqlbuilder.New().SQL(`SELECT t.id, t.name FROM deskdb.tables t`).SQL(from).Param(baseID).SQL(live)
	visible(b, access)
	matches(b, "t.name", term)
	var key string
	if pos != nil && pos.kind == kindTable && !pos.fresh {
		key = tableKey(b, list[pos.table])
	}
	afterTable(b, key, "")
	b.SQL(` ORDER BY `).SQL(tableOrder).SQL(` LIMIT `).Param(int32(want + 1))
	rows, err := query(ctx, tx, b)
	if err != nil {
		return false, err
	}
	defer rows.Close()

	n := 0
	for rows.Next() {
		hit := api.SearchResult{Kind: kindTable.name()}
		if err := rows.Scan(&hit.ID, &hit.Name); err != nil {
			return false, fmt.Errorf("search: read table: %w", err)
		}
		if n == want {
			page.NextCursor = encodeCursor(cursor{Kind: kindTable, Table: last(page).ID.String()})
			return true, rows.Err()
		}
		hit.TableID, hit.TableName = hit.ID, hit.Name
		page.Results = append(page.Results, hit)
		n++
	}
	return false, rows.Err()
}

// addViews appends the views the viewer sees whose name matches. A personal
// view is seen by its owner only.
func (s *Service) addViews(ctx context.Context, tx pgx.Tx, page *api.SearchPage, baseID uuid.UUID, viewer uuid.UUID, list []tables.Table, term string, pos *position, want int, access *tables.Access) (bool, error) {
	b := sqlbuilder.New().SQL(`SELECT t.id, t.name, v.id, v.name, v.kind, v.owner_user_id IS NOT NULL
		FROM deskdb.views v JOIN deskdb.tables t ON t.id = v.table_id`).SQL(from).Param(baseID).
		SQL(live).SQL(` AND v.deleted_at IS NULL
		AND (v.owner_user_id IS NULL OR v.owner_user_id = `).Param(viewer).SQL(`)`)
	visible(b, access)
	matches(b, "v.name", term)
	var key, condition string
	if pos != nil && pos.kind == kindView && !pos.fresh {
		key = tableKey(b, list[pos.table])
		v := pos.view
		condition = `(v.owner_user_id IS NOT NULL, v.ordinal, v.created_at, v.id) > (` +
			b.Placeholder(v.personal) + "::boolean, " + b.Placeholder(v.ordinal) + "::integer, " +
			b.Placeholder(v.createdAt) + "::timestamptz, " + b.Placeholder(mustID(pos.hit)) + "::uuid)"
	}
	afterTable(b, key, condition)
	b.SQL(` ORDER BY `).SQL(tableOrder).SQL(`, v.owner_user_id IS NOT NULL, v.ordinal, v.created_at, v.id LIMIT `).Param(int32(want + 1))
	rows, err := query(ctx, tx, b)
	if err != nil {
		return false, err
	}
	defer rows.Close()

	n := 0
	for rows.Next() {
		var tableID uuid.UUID
		hit := api.SearchResult{Kind: kindView.name()}
		if err := rows.Scan(&tableID, &hit.TableName, &hit.ID, &hit.Name, &hit.Detail, &hit.Personal); err != nil {
			return false, fmt.Errorf("search: read view: %w", err)
		}
		if n == want {
			page.NextCursor = encodeCursor(cursor{Kind: kindView, Table: last(page).TableID.String(), S: last(page).ID.String()})
			return true, rows.Err()
		}
		hit.TableID = tableID
		page.Results = append(page.Results, hit)
		n++
	}
	return false, rows.Err()
}

// addFields appends the live fields whose name matches.
func (s *Service) addFields(ctx context.Context, tx pgx.Tx, page *api.SearchPage, baseID uuid.UUID, list []tables.Table, term string, pos *position, want int, access *tables.Access) (bool, error) {
	b := sqlbuilder.New().SQL(`SELECT t.id, t.name, f.id, f.name, f.type
		FROM deskdb.fields f JOIN deskdb.tables t ON t.id = f.table_id`).SQL(from).Param(baseID).
		SQL(live).SQL(` AND f.deleted_at IS NULL`)
	visible(b, access)
	if hidden := access.HiddenFields(); len(hidden) > 0 {
		b.SQL(` AND f.id <> ALL(`).Param(hidden).SQL(`::uuid[])`)
	}
	matches(b, "f.name", term)
	var key, condition string
	if pos != nil && pos.kind == kindField && !pos.fresh {
		key = tableKey(b, list[pos.table])
		field := pos.field
		condition = `(f.ordinal, f.id) > (` + b.Placeholder(field.ordinal) + "::integer, " +
			b.Placeholder(mustID(pos.hit)) + "::uuid)"
	}
	afterTable(b, key, condition)
	b.SQL(` ORDER BY `).SQL(tableOrder).SQL(`, f.ordinal, f.id LIMIT `).Param(int32(want + 1))
	rows, err := query(ctx, tx, b)
	if err != nil {
		return false, err
	}
	defer rows.Close()

	n := 0
	for rows.Next() {
		var tableID uuid.UUID
		hit := api.SearchResult{Kind: kindField.name()}
		if err := rows.Scan(&tableID, &hit.TableName, &hit.ID, &hit.Name, &hit.Detail); err != nil {
			return false, fmt.Errorf("search: read field: %w", err)
		}
		if n == want {
			page.NextCursor = encodeCursor(cursor{Kind: kindField, Table: last(page).TableID.String(), S: last(page).ID.String()})
			return true, rows.Err()
		}
		hit.TableID = tableID
		page.Results = append(page.Results, hit)
		n++
	}
	return false, rows.Err()
}

// last is the last result of a page, which is the one a cursor follows.
func last(page *api.SearchPage) api.SearchResult {
	return page.Results[len(page.Results)-1]
}

// ------------------------------------------------------------- records

// readableFields returns the fields whose values the viewer may read: the
// live fields of a table loaded for the viewer, without those granular
// permissions hide. A field in the trash keeps its column, but is not
// readable.
func readableFields(t tables.Table) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(t.Fields))
	for _, f := range t.Fields {
		ids = append(ids, f.ID)
	}
	return ids
}

// primary returns the field whose value stands for the record.
func primary(t tables.Table) (tables.Field, bool) {
	for _, f := range t.Fields {
		if f.IsPrimary {
			return f, true
		}
	}
	return tables.Field{}, false
}

// addRecords appends the records whose readable values match, table by table
// in the order of the tables and by id inside a table. limit is the page
// size: the record engine is asked for what is left of the page. The fields
// of a table are read only once its records are searched, so a page that
// fills up early costs nothing for the tables after it.
func (s *Service) addRecords(ctx context.Context, tx pgx.Tx, page *api.SearchPage, list []tables.Table, term string, limit int, pos *position, access *tables.Access) (bool, error) {
	start := 0
	if pos != nil && pos.kind == kindRecord {
		start = pos.table
		if pos.afterTable {
			start++
		}
	}
	for i := start; i < len(list) && len(page.Results) < limit; i++ {
		t := list[i]
		var err error
		if t.Fields, err = s.tables.FieldsOf(ctx, tx, t.ID); err != nil {
			return false, err
		}
		t = access.Narrow(t)
		q := records.Query{Search: term, SearchFieldIDs: readableFields(t), Limit: limit - len(page.Results)}
		if p, ok := primary(t); ok {
			q.FieldIDs = []uuid.UUID{p.ID}
		}
		if pos != nil && pos.kind == kindRecord && !pos.afterTable && !pos.fresh && i == start {
			q.Cursor = pos.hit
		}
		matches, searched, err := s.pageIn(ctx, tx, t, q)
		if err != nil {
			return false, err
		}
		if !searched {
			page.NotSearched = append(page.NotSearched, s.ft.skipped(ctx, t))
			continue
		}
		switch {
		case matches.Matching == records.MatchingWords:
			page.Matching = records.MatchingWords
		case page.Matching == "":
			page.Matching = records.MatchingSubstrings
		}
		for _, r := range matches.Records {
			hit := api.SearchResult{Kind: kindRecord.name(), ID: r.ID, TableID: t.ID, TableName: t.Name}
			if p, ok := primary(t); ok {
				hit.Name = title(r.Values[p.ID.String()])
			}
			page.Results = append(page.Results, hit)
		}
		if matches.NextCursor != "" || len(page.Results) == limit {
			// The page is full. Either this table has more records, or its
			// last matching record filled it and the next page starts after
			// the table.
			c := cursor{Kind: kindRecord, Table: t.ID.String()}
			if matches.NextCursor != "" {
				c.S = matches.NextCursor
			} else {
				c.After = true
			}
			page.NextCursor = encodeCursor(c)
			return true, nil
		}
	}
	return false, nil
}

// pageIn searches one table. A large table is given a time limit: when the
// search of it is cut, which happens without a full-text index, the table is
// reported as not searched.
func (s *Service) pageIn(ctx context.Context, tx pgx.Tx, t tables.Table, q records.Query) (api.RecordsPage, bool, error) {
	if s.ft == nil || !s.ft.large(ctx, t) {
		page, err := s.records.PageIn(ctx, tx, t, q)
		return page, true, err
	}
	var page api.RecordsPage
	ok, err := s.ft.bounded(ctx, tx, func(sub pgx.Tx) error {
		var err error
		page, err = s.records.PageIn(ctx, sub, t, q)
		return err
	})
	return page, ok, err
}

// title is the text that stands for a record: its primary value.
func title(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		if v {
			return "true"
		}
		return "false"
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		return string(raw)
	}
}

// -------------------------------------------------------------- cursors

func encodeCursor(c cursor) string {
	raw, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// decodeCursor checks that a cursor has the shape of one of ours.
func decodeCursor(text string) (cursor, error) {
	invalid := kernel.Invalid("The cursor is not valid.")
	if len(text) > maxCursorBytes {
		return cursor{}, invalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil {
		return cursor{}, invalid
	}
	var c cursor
	if err := json.Unmarshal(raw, &c); err != nil || c.Kind < kindTable || c.Kind > kindRecord {
		return cursor{}, invalid
	}
	if c.Table == "" {
		// The start of a kind names nothing else.
		if c.S != "" || c.After {
			return cursor{}, invalid
		}
		return c, nil
	}
	if _, err := uuid.Parse(c.Table); err != nil {
		return cursor{}, invalid
	}
	switch c.Kind {
	case kindTable:
		if c.S != "" || c.After {
			return cursor{}, invalid
		}
	case kindView, kindField:
		if _, err := uuid.Parse(c.S); err != nil || c.After {
			return cursor{}, invalid
		}
	case kindRecord:
		// A record cursor either continues the table's records, or starts
		// after the table.
		if c.After == (c.S != "") {
			return cursor{}, invalid
		}
	}
	return c, nil
}
