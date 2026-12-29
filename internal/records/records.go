// Package records stores and queries the rows of a table.
//
// A query is compiled into one SQL statement over the table's real rows:
// filters become the WHERE clause, sorts the ORDER BY, and a page is selected
// by continuing from the last row of the page before it. PostgreSQL does the
// work, so a page costs about the same however large the table is.
package records

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
	kpage "github.com/Delogon/deskdb/internal/kernel/page"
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
	colID        = tables.ColID
	colCreatedAt = tables.ColCreatedAt
	colCreatedBy = tables.ColCreatedBy
	colUpdatedAt = tables.ColUpdatedAt
	colUpdatedBy = tables.ColUpdatedBy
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
	// pageUndo reverses changes to pages (changes_page.go).
	pageUndo PageUndo
	// retention is how long record history is kept.
	retention time.Duration
	// jobs runs the undo of a change too large for a request (SetUndoJobs).
	undoJob    jobs.Kind[undoArgs]
	undoJobSet bool
	// collations chooses the collation text is ordered with.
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
	// (M7-D07).
	series TimeSeries
	// summaryTables lists the current summary tables of a source (M7-D14).
	summaryTables SummaryProvider
}

// FormValidator checks one submission against a saved form and returns the
// values the record may store: a form drops what it hides.
type FormValidator interface {
	ValidateForm(context.Context, pgx.Tx, auth.Actor, tables.Table, uuid.UUID, map[string]any) (map[string]any, error)
}

// SetFormValidator wires the views module, which checks form submissions.
// It is a setter because views is built on records.
func (s *Service) SetFormValidator(validator FormValidator) {
	s.forms = validator
}

// Collations names the collation to order a workspace's text with
// (internal/collation). The name is one the database's catalogue holds.
type Collations interface {
	ForWorkspace(ctx context.Context, workspaceID uuid.UUID) (string, error)
}

// collationFor returns the collation of a table's workspace, or "" for the
// database default.
func (s *Service) collationFor(ctx context.Context, t tables.Table) (string, error) {
	return s.collations.ForWorkspace(ctx, t.WorkspaceID)
}

// New creates the service. Access is checked through the tables service, which
// knows the workspace a table belongs to.
func New(pool *pgxpool.Pool, tablesSvc *tables.Service, opts Options) *Service {
	return &Service{
		pool: pool, tables: tablesSvc, collations: opts.Collations, series: opts.TimeSeries,
		retention: opts.HistoryRetention,
	}
}

// Options are the services records works with that need no records or
// tables service of their own.
type Options struct {
	// Collations chooses the collation of a workspace's text sorts and
	// comparisons.
	Collations Collations
	// TimeSeries makes the partitions of time series and checks the times of
	// readings (M7-D07).
	TimeSeries TimeSeries
	// HistoryRetention is how long record history is kept, so that the
	// answer to an undo that is too late can say so. Zero is forever.
	HistoryRetention time.Duration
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

// ---------------------------------------------------------------- compiling

// ------------------------------------------------------------- cursors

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
	// M7-D08: a list of a large table runs under the list timeout. When it
	// hits, the answer is the helpful refusal, and the shape counts as a slow
	// one for the index advisor. A caller's tighter limit is the caller's to
	// report.
	m := s.sizeOf(ctx, t)
	started := time.Now()
	var page api.RecordsPage
	timedOut, err := m.run(ctx, tx, func(tx pgx.Tx) (err error) {
		page, err = s.queryPageIn(ctx, tx, t, q, m)
		return err
	})
	if timedOut {
		s.recordShape(t.ID, q, started.Add(-m.timeout)) // M7-D02: the advisor learns that this shape is slow
		return api.RecordsPage{}, m.slow(ctx, q)
	}
	return page, err
}

func (s *Service) queryPageIn(ctx context.Context, tx pgx.Tx, t tables.Table, q Query, m sizeMode) (api.RecordsPage, error) {
	var err error
	t = t.WithReduced() // the fields a requester gets in a reduced form (M6-A20)
	started := time.Now()
	if q.Limit < 0 || q.Limit > maxPage {
		return api.RecordsPage{}, kernel.Invalid(fmt.Sprintf("A page holds between 1 and %d records.", maxPage))
	}
	limit := kpage.Limit(q.Limit, defaultPage, maxPage)

	var cur *pageCursor
	if q.Cursor != "" {
		decoded, err := kpage.Decode[pageCursor](q.Cursor)
		if err != nil {
			return api.RecordsPage{}, err
		}
		if decoded.ID == uuid.Nil {
			return api.RecordsPage{}, kernel.Invalid("The cursor is not valid.")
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
		page.NextCursor = Cursor(keys[limit-1].K, keys[limit-1].ID)
	}

	s.recordShape(t.ID, q, started) // M7-D02
	if q.IncludeCount {
		total, kind, ok, err := s.countOf(ctx, tx, t, q, m) // M7-D08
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
const wordsTrialTimeout = 150 * time.Millisecond

// wordsTrial runs the page statement in a savepoint with bitmap scans off and
// a short statement timeout. ok is false when the timeout hit: the savepoint
// is rolled back and the caller runs the statement again.
func (s *Service) wordsTrial(ctx context.Context, tx pgx.Tx, t tables.Table, c compiled, limit int) (read []api.Record, keys []pageCursor, ok bool, err error) {
	timedOut, err := db.WithinTimeout(ctx, tx, wordsTrialTimeout, func(tx pgx.Tx) (err error) {
		read, keys, err = s.readPageRows(ctx, tx, t, c, limit)
		return err
	}, "enable_bitmapscan = off")
	return read, keys, err == nil && !timedOut, err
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
