package records

// Large-table mode (M7-D08): what the list, the count, the groups and the
// footers do differently on a table that table health calls large.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/tables"
)

// The kinds of a count (api.RecordsPage.CountKind).
const (
	// CountExact: the number of matching records.
	CountExact = "exact"
	// CountCapped: at least CountCap records match; the number is the cap.
	CountCapped = "capped"
	// CountEstimate: the planner's estimate of the whole table.
	CountEstimate = "estimate"
)

// CountCap is how far a filtered count on a large table counts.
const CountCap = 10_000

// GroupCap is how many groups of each level a large table returns.
const GroupCap = 1_000

// LargeMode tells the records service how big a table is and what a list
// may cost on it. It is wired by internal/largetable; without it every table
// behaves as a small one.
type LargeMode interface {
	// Estimate is the catalogue's estimate of the table's records and
	// whether the table is large (storage.large_rows).
	Estimate(ctx context.Context, t tables.Table) (rows int64, large bool)
	// ListTimeout is how long one list request on a large table may run.
	ListTimeout(ctx context.Context) time.Duration
	// IndexState says whether an index that would serve the fields is being
	// built ("building") or not ("none").
	IndexState(ctx context.Context, t tables.Table, fieldIDs []uuid.UUID) string
}

// SetLargeMode wires large-table mode.
func (s *Service) SetLargeMode(m LargeMode) { s.large = m }

// SetTableHistoryKeep wires the lookup of a table's own history retention in
// days (M7-D08): undo says "this table keeps its history for n days" when the
// history of a change is gone.
func (s *Service) SetTableHistoryKeep(f func(ctx context.Context, tableID uuid.UUID) (int, bool)) {
	s.tableKeep = f
}

func (s *Service) tableKeepDays(ctx context.Context, tableID uuid.UUID) (int, bool) {
	if s.tableKeep == nil {
		return 0, false
	}
	return s.tableKeep(ctx, tableID)
}

// largeTable reports the estimate and whether the table is large.
func (s *Service) largeTable(ctx context.Context, t tables.Table) (int64, bool) {
	if s.large == nil {
		return 0, false
	}
	return s.large.Estimate(ctx, t)
}

// limitStatements sets the statement timeout of the transaction and returns
// the function that puts the previous one back. A tighter limit that a caller
// already set (the base search's per-table bound) is kept.
func limitStatements(ctx context.Context, tx pgx.Tx, d time.Duration) (func(context.Context), error) {
	if tighter, err := tighterLimit(ctx, tx, d); err != nil {
		return nil, err
	} else if tighter {
		return func(context.Context) {}, nil
	}
	var prev string
	if err := tx.QueryRow(ctx, `SELECT current_setting('statement_timeout')`).Scan(&prev); err != nil {
		return nil, fmt.Errorf("records: read statement timeout: %w", err)
	}
	set := func(ctx context.Context, v string) error {
		_, err := tx.Exec(ctx, `SELECT set_config('statement_timeout', $1, true)`, v)
		return err
	}
	if err := set(ctx, fmt.Sprintf("%dms", max(d.Milliseconds(), 1))); err != nil {
		return nil, fmt.Errorf("records: set statement timeout: %w", err)
	}
	return func(ctx context.Context) { _ = set(ctx, prev) }, nil
}

// tighterLimit reports whether the transaction already runs under a statement
// timeout shorter than d.
func tighterLimit(ctx context.Context, tx pgx.Tx, d time.Duration) (bool, error) {
	var ms int64
	if err := tx.QueryRow(ctx, `SELECT setting::bigint FROM pg_settings WHERE name = 'statement_timeout'`).Scan(&ms); err != nil {
		return false, fmt.Errorf("records: read statement timeout: %w", err)
	}
	return ms > 0 && ms < d.Milliseconds(), nil
}

// isTimeout reports a statement that PostgreSQL cancelled for running too long.
func isTimeout(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "57014" && strings.Contains(pg.Message, "statement timeout")
}

// SlowListError is the refusal of a list that took longer than a large table
// allows. It names the sort and the filter that are slow and says whether an
// index for them is being built; the table's health shows the finding.
type SlowListError struct {
	BaseID, TableID uuid.UUID
	// Sorts and Filters are the names of the fields the list sorts by and
	// filters on.
	Sorts, Filters []string
	// Index is "building" when an index that serves the list is being built,
	// "none" otherwise (then the health view can propose one).
	Index   string
	Timeout time.Duration
}

func (e *SlowListError) Error() string {
	what := "This list"
	switch {
	case len(e.Sorts) > 0 && len(e.Filters) > 0:
		what = fmt.Sprintf("Sorting by %s and filtering on %s", quoteNames(e.Sorts), quoteNames(e.Filters))
	case len(e.Sorts) > 0:
		what = "Sorting by " + quoteNames(e.Sorts)
	case len(e.Filters) > 0:
		what = "Filtering on " + quoteNames(e.Filters)
	}
	msg := fmt.Sprintf("%s takes longer than %d seconds on a table this large, so it was stopped.", what, int(e.Timeout.Seconds()))
	if e.Index == "building" {
		return msg + " An index for it is being built; try again in a few minutes."
	}
	return msg + " An index would make it fast: open the table's health to build one, or sort and filter on other fields."
}

func quoteNames(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = "\"" + n + "\""
	}
	return strings.Join(q, ", ")
}

// ProblemType is the type of the problem document of a slow list.
const ProblemTypeSlowList = "urn:deskdb:problem:slow-list"

// GetStatus makes the refusal a 503 answer: it may succeed once the index exists.
func (e *SlowListError) GetStatus() int { return http.StatusServiceUnavailable }

// ContentType makes the answer a problem document.
func (e *SlowListError) ContentType(string) string { return "application/problem+json" }

// MarshalJSON writes the refusal as problem details with what is slow.
func (e *SlowListError) MarshalJSON() ([]byte, error) {
	list := func(s []string) []string {
		if s == nil {
			return []string{}
		}
		return s
	}
	return json.Marshal(struct {
		Type    string   `json:"type"`
		Title   string   `json:"title"`
		Status  int      `json:"status"`
		Detail  string   `json:"detail"`
		BaseID  string   `json:"baseId"`
		TableID string   `json:"tableId"`
		Sorts   []string `json:"sorts"`
		Filters []string `json:"filters"`
		Index   string   `json:"index"`
		Seconds int      `json:"timeoutSeconds"`
	}{
		Type: ProblemTypeSlowList, Title: "This list is too slow", Status: http.StatusServiceUnavailable, Detail: e.Error(),
		BaseID: e.BaseID.String(), TableID: e.TableID.String(),
		Sorts: list(e.Sorts), Filters: list(e.Filters), Index: e.Index, Seconds: int(e.Timeout.Seconds()),
	})
}

// slowListError builds the refusal for a list of t that timed out.
func (s *Service) slowListError(ctx context.Context, t tables.Table, q Query, timeout time.Duration) error {
	e := &SlowListError{BaseID: t.BaseID, TableID: t.ID, Timeout: timeout, Index: "none"}
	var ids []uuid.UUID
	for _, sort := range q.Sorts {
		if f, ok := t.Field(sort.FieldID); ok {
			e.Sorts = append(e.Sorts, f.Name)
			ids = append(ids, f.ID)
		}
	}
	var walk func(f *api.Filter)
	walk = func(f *api.Filter) {
		if f == nil {
			return
		}
		if f.FieldID != nil {
			if field, ok := t.Field(*f.FieldID); ok {
				e.Filters = append(e.Filters, field.Name)
				ids = append(ids, field.ID)
			}
		}
		for i := range f.Args {
			walk(&f.Args[i])
		}
	}
	walk(q.Filter)
	if s.large != nil {
		e.Index = s.large.IndexState(ctx, t, ids)
	}
	return e
}

// listWithTimeout runs a list of a large table with the list timeout. When
// the timeout hits, the answer is the helpful refusal, and the shape counts
// as a slow one for the index advisor.
func (s *Service) listWithTimeout(ctx context.Context, tx pgx.Tx, t tables.Table, q Query, started time.Time, run func() (api.RecordsPage, error)) (api.RecordsPage, error) {
	timeout := s.large.ListTimeout(ctx)
	outer, err := tighterLimit(ctx, tx, timeout)
	if err != nil {
		return api.RecordsPage{}, err
	}
	restore, err := limitStatements(ctx, tx, timeout)
	if err != nil {
		return api.RecordsPage{}, err
	}
	page, err := run()
	if err != nil {
		// A caller's tighter limit is the caller's to report.
		if isTimeout(err) && !outer {
			s.recordShape(t.ID, q, started.Add(-timeout)) // M7-D02: the advisor learns that this shape is slow
			return api.RecordsPage{}, s.slowListError(ctx, t, q, timeout)
		}
		return api.RecordsPage{}, err
	}
	restore(ctx)
	return page, nil
}

// countOf is the count of a page on a table: how many records match and of
// which kind. A count that cannot be had in time comes back as ok == false.
func (s *Service) countOf(ctx context.Context, tx pgx.Tx, t tables.Table, q Query, rows int64, large bool) (total int64, kind string, ok bool, err error) {
	if !large {
		total, err = s.count(ctx, tx, t, q)
		return total, CountExact, err == nil, err
	}
	b := sqlbuilder.New().WithCollation(q.collation)
	predicates, err := s.viewPredicates(b, t, q)
	if err != nil {
		return 0, "", false, err
	}
	if len(predicates) == 0 {
		// Nothing narrows the table: its estimate is the answer, shown as "about".
		return max(rows, 0), CountEstimate, true, nil
	}
	// A bounded count: one more than the cap tells that there are more.
	b = sqlbuilder.New().WithCollation(q.collation).SQL("SELECT count(*) FROM (SELECT 1 FROM ").
		QualIdent(t.SchemaName, t.PhysicalName)
	if predicates, err = s.viewPredicates(b, t, q); err != nil {
		return 0, "", false, err
	}
	b.SQL(" WHERE ").SQL(sqlbuilder.And(predicates)).SQL(fmt.Sprintf(" LIMIT %d) c", CountCap+1))
	sql, args := b.Build()
	// The count runs in a savepoint: a count that is too slow does not take the page with it.
	sp, err := tx.Begin(ctx)
	if err != nil {
		return 0, "", false, fmt.Errorf("records: count: %w", err)
	}
	if err := sp.QueryRow(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...).Scan(&total); err != nil {
		_ = sp.Rollback(ctx)
		if isTimeout(err) {
			return 0, "", false, nil
		}
		return 0, "", false, fmt.Errorf("records: count: %w", err)
	}
	if err := sp.Commit(ctx); err != nil {
		return 0, "", false, fmt.Errorf("records: count: %w", err)
	}
	if total > CountCap {
		return CountCap, CountCapped, true, nil
	}
	return total, CountExact, true, nil
}
