package search

// M7-D09: the full-text index of large tables.
//
// On a large table, comparing every text cell with the search text is the
// first thing to become unusable. A table with a ready full-text index per
// text field is searched by words: every word of the text must be a whole
// word, or the beginning of one, in one of the fields. The index is
// to_tsvector('simple', <text of the field>) with GIN. The simple
// configuration is used on purpose: no stemming, no stop words, the same in
// every language, accents as written.
//
// The indexes are managed indexes (internal/advisor, kind fulltext): the
// advisor names them, builds them in the heavy lane and drops them when the
// field changes. This file asks for them (by itself when the table is large
// and automatic indexes are on, otherwise on a click on the health finding
// "search.slow"), says whether a table's search may use them, and gives the
// base search its time bound for large tables without one.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/advisor"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
)

// Names of the finding, its action and the job.
const (
	// FindingSlow is the health finding of a large table without a full-text
	// index on every text field.
	FindingSlow = "search.slow"
	// ActionIndex builds the missing indexes.
	ActionIndex = "search.index"
	// KindMaintain is the job that asks for the indexes of large tables.
	KindMaintain = "search.fulltext"

	maintainSchedule = "@every 5m"
	// Why the indexes are asked for, in the managed index list.
	reason = "Full-text search of a large table"
)

// Reasons a table was not searched.
const (
	ReasonBuilding = "index_building"
	ReasonNoIndex  = "no_index"
)

// DefaultTableLimit is how long the base search lets one large table without a
// full-text index take.
const DefaultTableLimit = 3 * time.Second

// Indexes is what the full-text index needs of the advisor.
type Indexes interface {
	Ready(ctx context.Context, tableID uuid.UUID, kind string, fieldIDs []uuid.UUID) bool
	Ensure(ctx context.Context, spec advisor.IndexSpec) (uuid.UUID, error)
	List(ctx context.Context, tableID uuid.UUID) ([]advisor.Index, error)
}

// Sizer says how big a table is (the table health service).
type Sizer interface {
	SizeClass(ctx context.Context, t tables.Table) tablehealth.SizeClass
}

// FullTextOptions builds a FullText.
type FullTextOptions struct {
	Pool     *pgxpool.Pool
	Tables   *tables.Service
	Indexes  Indexes
	Sizer    Sizer
	Settings *settings.Store
	// Queue runs the job that asks for indexes. Nil: no job (tests).
	Queue *jobs.Queue
	Log   *slog.Logger
}

// FullText decides which search a table gets and asks for its indexes.
type FullText struct {
	o     FullTextOptions
	log   *slog.Logger
	limit time.Duration
	job   jobs.Kind[struct{}]
}

// NewFullText creates it and, with a queue, registers the job (before the
// queue starts).
func NewFullText(o FullTextOptions) (*FullText, error) {
	f := &FullText{o: o, log: o.Log, limit: DefaultTableLimit}
	if f.log == nil {
		f.log = slog.Default()
	}
	if o.Queue != nil {
		f.job = jobs.Register(o.Queue, KindMaintain, jobs.KindOptions{MaxAttempts: 1, Timeout: 30 * time.Minute},
			func(ctx context.Context, _ jobs.Job[struct{}]) error { return f.Maintain(ctx) })
		if err := f.job.Every("search-fulltext", maintainSchedule, struct{}{}); err != nil {
			return nil, err
		}
	}
	return f, nil
}

// SetTableLimit sets how long the base search lets a large table take.
func (f *FullText) SetTableLimit(d time.Duration) { f.limit = d }

// Source returns the table health source of the full-text index.
func (f *FullText) Source() tablehealth.Source { return source{f} }

// large tells whether a table runs in large-table mode.
func (f *FullText) large(ctx context.Context, t tables.Table) bool {
	return f.o.Sizer != nil && f.o.Sizer.SizeClass(ctx, t) == tablehealth.Large
}

// UseWords tells records whether the search over these fields is a word search:
// the table is large and every field has a ready index. One field without
// one, for example while it is built, sends the whole table to the search of
// any part of a word.
func (f *FullText) UseWords(ctx context.Context, t tables.Table, fields []tables.Field) bool {
	if f.o.Indexes == nil || len(fields) == 0 || !f.large(ctx, t) {
		return false
	}
	for _, field := range fields {
		if !f.o.Indexes.Ready(ctx, t.ID, advisor.KindFullText, []uuid.UUID{field.ID}) {
			return false
		}
	}
	return true
}

// missing lists the text fields of t that have no ready index.
func (f *FullText) missing(ctx context.Context, t tables.Table) []tables.Field {
	var out []tables.Field
	for _, field := range records.FullTextFields(t, nil) {
		if !f.o.Indexes.Ready(ctx, t.ID, advisor.KindFullText, []uuid.UUID{field.ID}) {
			out = append(out, field)
		}
	}
	return out
}

// building lists the fields whose index is being built.
func (f *FullText) building(ctx context.Context, t tables.Table) map[uuid.UUID]bool {
	out := map[uuid.UUID]bool{}
	list, err := f.o.Indexes.List(ctx, t.ID)
	if err != nil {
		return out
	}
	for _, x := range list {
		if x.Kind == advisor.KindFullText && x.State == advisor.StateBuilding && len(x.FieldIDs) == 1 {
			out[x.FieldIDs[0]] = true
		}
	}
	return out
}

// why says why a table without ready indexes could not be searched.
func (f *FullText) why(ctx context.Context, t tables.Table) string {
	if len(f.building(ctx, t)) > 0 {
		return ReasonBuilding
	}
	return ReasonNoIndex
}

// Definition is the CREATE INDEX statement of a field's index.
func Definition(t tables.Table, field tables.Field) string {
	return "CREATE INDEX CONCURRENTLY IF NOT EXISTS ON " + sqlbuilder.New().QualIdent(t.SchemaName, t.PhysicalName).Text() +
		" USING gin (" + records.FullTextVector(t, field) + ")"
}

// Ask asks the advisor for the index of each of the fields. It returns how many
// were asked for.
func (f *FullText) Ask(ctx context.Context, t tables.Table, ids []uuid.UUID, by *uuid.UUID) (int, error) {
	n := 0
	for _, id := range ids {
		field, ok := t.Field(id)
		if !ok || !records.FullTextEligible(field) {
			continue
		}
		_, err := f.o.Indexes.Ensure(ctx, advisor.IndexSpec{
			Table: t, Kind: advisor.KindFullText, FieldIDs: []uuid.UUID{id},
			Definition: Definition(t, field), Reason: reason, By: by,
		})
		if err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// autoOn tells whether automatic indexes are on for a base: its own switch
// when it has one, else the instance setting storage.auto_index.
func (f *FullText) autoOn(ctx context.Context, baseID uuid.UUID) bool {
	var own *bool
	if err := f.o.Pool.QueryRow(ctx, `SELECT auto_index FROM deskdb.advisor_bases WHERE base_id = $1`, baseID).Scan(&own); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	if own != nil {
		return *own
	}
	if f.o.Settings == nil {
		return true
	}
	on, err := f.o.Settings.Bool(ctx, advisor.KeyAutoIndex)
	return err == nil && on
}

// Maintain asks for the indexes of the large tables that lack them, when
// automatic indexes are on for their base. A field whose build failed is left
// to the finding's button. It is the job's body and runs again every
// quarter hour, which is also how a new text field of a large table gets its
// index.
func (f *FullText) Maintain(ctx context.Context) error {
	rows, err := f.o.Pool.Query(ctx, `
		SELECT t.id FROM deskdb.tables t JOIN deskdb.bases b ON b.id = t.base_id
		WHERE t.deleted_at IS NULL AND b.deleted_at IS NULL ORDER BY t.created_at, t.id`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !f.large(ctx, tables.Table{ID: id}) {
			continue
		}
		t, err := f.o.Tables.Load(ctx, id)
		if err != nil {
			continue
		}
		if err := f.analyzeAfterBuild(ctx, t); err != nil {
			f.log.Info("search: analyze after the index build", "table", t.ID, "err", err)
		}
		if !f.autoOn(ctx, t.BaseID) {
			continue
		}
		if _, err := f.AskMissing(ctx, t, nil, false); err != nil {
			f.log.Info("search: full-text index not asked for", "table", t.ID, "err", err)
		}
	}
	return nil
}

// analyzeAfterBuild collects the statistics of a large table whose full-text
// index was built after its last ANALYZE. The planner knows nothing of the
// words of an expression index until then, takes every word for a common one
// and walks the table in the order of its ids instead of using the index.
func (f *FullText) analyzeAfterBuild(ctx context.Context, t tables.Table) error {
	list, err := f.o.Indexes.List(ctx, t.ID)
	if err != nil {
		return err
	}
	var readyAt time.Time
	for _, x := range list {
		if x.Kind == advisor.KindFullText && x.State == advisor.StateReady && x.ReadyAt != nil && x.ReadyAt.After(readyAt) {
			readyAt = *x.ReadyAt
		}
	}
	if readyAt.IsZero() {
		return nil
	}
	var last *time.Time
	if err := f.o.Pool.QueryRow(ctx, `
		SELECT greatest(last_analyze, last_autoanalyze) FROM pg_stat_user_tables WHERE schemaname = $1 AND relname = $2`,
		t.SchemaName, t.PhysicalName).Scan(&last); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if last != nil && last.After(readyAt) {
		return nil
	}
	return pgx.BeginFunc(ctx, f.o.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL statement_timeout = 0"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "ANALYZE "+sqlbuilder.New().QualIdent(t.SchemaName, t.PhysicalName).Text())
		return err
	})
}

// AskMissing asks for the indexes the table lacks, among only (all text
// fields when nil). Indexes whose build failed are asked for again only when
// retry is set.
func (f *FullText) AskMissing(ctx context.Context, t tables.Table, only []uuid.UUID, retry bool) (int, error) {
	list, err := f.o.Indexes.List(ctx, t.ID)
	if err != nil {
		return 0, err
	}
	failed := map[uuid.UUID]bool{}
	for _, x := range list {
		if x.Kind == advisor.KindFullText && x.State == advisor.StateFailed && len(x.FieldIDs) == 1 {
			failed[x.FieldIDs[0]] = true
		}
	}
	var ids []uuid.UUID
	for _, field := range f.missing(ctx, t) {
		if only != nil && !contains(only, field.ID) {
			continue
		}
		if failed[field.ID] && !retry {
			continue
		}
		ids = append(ids, field.ID)
	}
	return f.Ask(ctx, t, ids, nil)
}

func contains(ids []uuid.UUID, id uuid.UUID) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

// ---------------------------------------------------- the time bound

// queryCanceled is PostgreSQL's code for a statement cut by its time limit.
const queryCanceled = "57014"

// bounded runs fn, which searches the records of a large table, within the
// table's time limit. It reports false, without an error, when the limit
// cut it: the transaction continues and the table is not searched. Only the
// statements of fn are limited; the setting is the previous one afterwards.
func (f *FullText) bounded(ctx context.Context, tx pgx.Tx, fn func(pgx.Tx) error) (bool, error) {
	sub, err := tx.Begin(ctx)
	if err != nil {
		return false, err
	}
	var prev string
	if err := sub.QueryRow(ctx, `SELECT current_setting('statement_timeout')`).Scan(&prev); err != nil {
		_ = sub.Rollback(ctx)
		return false, err
	}
	if _, err := sub.Exec(ctx, `SELECT set_config('statement_timeout', $1, true)`, fmt.Sprintf("%dms", f.limit.Milliseconds())); err != nil {
		_ = sub.Rollback(ctx)
		return false, err
	}
	if err := fn(sub); err != nil {
		_ = sub.Rollback(ctx)
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == queryCanceled && ctx.Err() == nil {
			return false, nil
		}
		return false, err
	}
	if _, err := sub.Exec(ctx, `SELECT set_config('statement_timeout', $1, true)`, prev); err != nil {
		_ = sub.Rollback(ctx)
		return false, err
	}
	return true, sub.Commit(ctx)
}

// skipped is the entry of a table the search did not look at.
func (f *FullText) skipped(ctx context.Context, t tables.Table) api.SearchSkipped {
	return api.SearchSkipped{TableID: t.ID, TableName: t.Name, Reason: f.why(ctx, t)}
}

// ------------------------------------------------------ table health

type source struct{ f *FullText }

func (source) Kind() string { return "search" }

// Findings reports a large table whose text fields do not all have a ready
// index: its search is the slow one.
func (s source) Findings(ctx context.Context, snap tablehealth.Snapshot) []tablehealth.Finding {
	t := snap.Table
	if snap.Class != tablehealth.Large || s.f.o.Indexes == nil {
		return nil
	}
	missing := s.f.missing(ctx, t)
	if len(missing) == 0 {
		return nil
	}
	building := s.f.building(ctx, t)
	ids := make([]uuid.UUID, 0, len(missing))
	idle := 0
	for _, field := range missing {
		ids = append(ids, field.ID)
		if !building[field.ID] {
			idle++
		}
	}
	auto := s.f.autoOn(ctx, t.BaseID)
	finding := tablehealth.Finding{
		Kind: FindingSlow, Severity: tablehealth.Advice, BaseID: t.BaseID, TableID: t.ID, FieldIDs: ids,
		Evidence: map[string]any{
			"rows": snap.Rows, "fields": len(ids), "building": len(ids) - idle, "auto": auto,
		},
	}
	if idle > 0 {
		finding.Action = &tablehealth.Action{Kind: ActionIndex, Auto: auto}
	}
	return []tablehealth.Finding{finding}
}

// Apply builds the missing indexes of the finding's fields. A person's click
// also retries a build that failed.
func (s source) Apply(ctx context.Context, actor auth.Actor, fd tablehealth.Finding) error {
	if fd.Kind != FindingSlow {
		return kernel.Invalid("The search does not know this kind of advice.")
	}
	t, err := s.f.o.Tables.Load(ctx, fd.TableID)
	if err != nil {
		return err
	}
	var by *uuid.UUID
	if actor.UserID != uuid.Nil {
		by = &actor.UserID
	}
	var ids []uuid.UUID
	for _, field := range s.f.missing(ctx, t) {
		if contains(fd.FieldIDs, field.ID) {
			ids = append(ids, field.ID)
		}
	}
	_, err = s.f.Ask(ctx, t, ids, by)
	return err
}
