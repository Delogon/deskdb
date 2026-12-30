package partition_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/partition"
	"github.com/Delogon/deskdb/internal/testutil"
)

// scratch returns the runtime role's pool (deskdb_app, as `deskdb serve`
// runs) and an empty base schema of its own, dropped afterwards.
func scratch(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	pool := testutil.DB(t)
	schema := "b_part_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	ctx := context.Background()
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return db.ExecAsBases(ctx, tx, "CREATE SCHEMA "+schema)
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = testutil.OwnerPool(t, pool).Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	})
	return pool, schema
}

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func createParent(t *testing.T, e *partition.Engine, pool *pgxpool.Pool, s partition.Spec, cols string) {
	t.Helper()
	ctx := context.Background()
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return e.CreateParent(ctx, tx, s, cols) }); err != nil {
		t.Fatal(err)
	}
}

type span struct {
	name     string
	from, to time.Time
}

func spans(t *testing.T, e *partition.Engine, s partition.Spec) []span {
	t.Helper()
	parts, err := e.List(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]span, len(parts))
	for i, p := range parts {
		out[i] = span{p.Name, p.From, p.To}
	}
	return out
}

func wantSpans(t *testing.T, got []span, want ...span) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("partitions %v, want %v", got, want)
	}
	for i := range want {
		if got[i].name != want[i].name || !got[i].from.Equal(want[i].from) || !got[i].to.Equal(want[i].to) {
			t.Fatalf("partition %d is %v, want %v (all: %v)", i, got[i], want[i], got)
		}
	}
}

func TestEnsureListAndDropBefore(t *testing.T) {
	pool, schema := scratch(t)
	ctx := context.Background()
	e := partition.New(pool, nil)
	s := partition.Spec{Schema: schema, Table: "events", Key: "at", Kind: partition.KeyTimestamp, Width: partition.WidthMonth}
	createParent(t, e, pool, s, "id bigint NOT NULL, at timestamptz NOT NULL, v text, PRIMARY KEY (at, id)")

	if err := e.Ensure(ctx, s, day(2024, 1, 15), day(2024, 4, 2)); err != nil {
		t.Fatal(err)
	}
	wantSpans(t, spans(t, e, s),
		span{"events_p20240101", day(2024, 1, 1), day(2024, 2, 1)},
		span{"events_p20240201", day(2024, 2, 1), day(2024, 3, 1)},
		span{"events_p20240301", day(2024, 3, 1), day(2024, 4, 1)},
		span{"events_p20240401", day(2024, 4, 1), day(2024, 5, 1)})
	// Idempotent.
	if err := e.Ensure(ctx, s, day(2024, 1, 1), day(2024, 5, 1)); err != nil {
		t.Fatal(err)
	}
	if n := len(spans(t, e, s)); n != 4 {
		t.Fatalf("%d partitions after a second Ensure", n)
	}

	// Late and early rows land in their month; a row of a month without a
	// partition is refused until Ensure made it (no DEFAULT partition).
	ins := func(at time.Time) error {
		_, err := pool.Exec(ctx, "INSERT INTO "+schema+".events (id, at, v) VALUES ($1, $2, 'x')", at.UnixNano(), at)
		return err
	}
	for _, at := range []time.Time{day(2024, 1, 1), day(2024, 2, 29).Add(23*time.Hour + 59*time.Minute), day(2024, 4, 30)} {
		if err := ins(at); err != nil {
			t.Fatalf("insert at %s: %v", at, err)
		}
	}
	future := time.Now().UTC().AddDate(1, 0, 0)
	if err := ins(future); err == nil {
		t.Fatal("a row without a partition was accepted")
	}
	if err := e.Ensure(ctx, s, future, future.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := ins(future); err != nil {
		t.Fatalf("future row after Ensure: %v", err)
	}
	var defaults int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_partitioned_table WHERE partdefid <> 0 AND partrelid = $1::regclass`, schema+".events").Scan(&defaults); err != nil || defaults != 0 {
		t.Fatalf("default partitions: %d %v", defaults, err)
	}

	// Partitions belong to deskdb_bases, like everything in a base schema.
	var foreign int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_class c WHERE c.relnamespace = $1::regnamespace AND c.relkind IN ('r', 'p')
		  AND to_regrole('deskdb_bases') IS NOT NULL AND c.relowner <> 'deskdb_bases'::regrole`, schema).Scan(&foreign); err != nil || foreign != 0 {
		t.Fatalf("%d partitions not owned by deskdb_bases: %v", foreign, err)
	}

	// Row estimates sum the partitions once they are analysed.
	if err := e.Analyze(ctx, s); err != nil {
		t.Fatal(err)
	}
	if n, err := e.RowEstimate(ctx, schema, "events"); err != nil || n != 4 {
		t.Fatalf("row estimate %d: %v", n, err)
	}

	// DropBefore drops only what lies entirely before the cutoff.
	dropped, err := e.DropBefore(ctx, s, day(2024, 3, 15))
	if err != nil {
		t.Fatal(err)
	}
	if len(dropped) != 2 || dropped[0].Name != "events_p20240101" || dropped[0].Rows != 1 || dropped[1].Rows != 1 {
		t.Fatalf("dropped %+v", dropped)
	}
	got := spans(t, e, s)
	if got[0].name != "events_p20240301" {
		t.Fatalf("left %v", got)
	}
}

func TestMixedWidthsAndGapsAreClipped(t *testing.T) {
	pool, schema := scratch(t)
	ctx := context.Background()
	e := partition.New(pool, nil)
	s := partition.Spec{Schema: schema, Table: "m", Key: "at", Kind: partition.KeyTimestamp}
	createParent(t, e, pool, s, "at timestamptz NOT NULL")

	years := s
	years.Width = partition.WidthYear
	if err := e.Ensure(ctx, years, day(2020, 5, 1), day(2021, 12, 31)); err != nil {
		t.Fatal(err)
	}
	months := s
	months.Width = partition.WidthMonth
	if err := e.Ensure(ctx, months, day(2021, 6, 1), day(2022, 2, 10)); err != nil {
		t.Fatal(err)
	}
	// A gap between two partitions is filled clipped to them.
	if err := e.Ensure(ctx, months, day(2022, 6, 1), day(2022, 7, 1)); err != nil {
		t.Fatal(err)
	}
	if err := e.Ensure(ctx, years, day(2022, 2, 15), day(2022, 6, 10)); err != nil {
		t.Fatal(err)
	}
	weeks := s
	weeks.Width = partition.WidthWeek
	if err := e.Ensure(ctx, weeks, day(2022, 7, 2), day(2022, 7, 5)); err != nil {
		t.Fatal(err)
	}
	wantSpans(t, spans(t, e, s),
		span{"m_p20200101", day(2020, 1, 1), day(2021, 1, 1)},
		span{"m_p20210101", day(2021, 1, 1), day(2022, 1, 1)},
		span{"m_p20220101", day(2022, 1, 1), day(2022, 2, 1)},
		span{"m_p20220201", day(2022, 2, 1), day(2022, 3, 1)},
		span{"m_p20220301", day(2022, 3, 1), day(2022, 6, 1)}, // clipped to the June partition
		span{"m_p20220601", day(2022, 6, 1), day(2022, 7, 1)},
		span{"m_p20220701", day(2022, 7, 1), day(2022, 7, 4)}, // a week from Monday 27 June, clipped at the start by June
		span{"m_p20220704", day(2022, 7, 4), day(2022, 7, 11)})
	for _, at := range []time.Time{day(2020, 2, 29), day(2021, 12, 31), day(2022, 4, 30), day(2022, 7, 10)} {
		if _, err := pool.Exec(ctx, "INSERT INTO "+schema+".m VALUES ($1)", at); err != nil {
			t.Fatalf("insert %s: %v", at, err)
		}
	}
	days := s
	days.Width = partition.WidthDay
	if err := e.Ensure(ctx, days, day(2022, 7, 11).Add(time.Hour), day(2022, 7, 13)); err != nil {
		t.Fatal(err)
	}
	got := spans(t, e, s)
	if last := got[len(got)-1]; last.name != "m_p20220712" || !last.to.Equal(day(2022, 7, 13)) {
		t.Fatalf("day partitions: %v", got)
	}
}

func TestEnsureRefusesBeyondTheCap(t *testing.T) {
	pool, schema := scratch(t)
	ctx := context.Background()
	e := partition.New(pool, nil)
	s := partition.Spec{Schema: schema, Table: "capped", Key: "at", Kind: partition.KeyTimestamp, Width: partition.WidthDay, MaxPartitions: 3}
	createParent(t, e, pool, s, "at timestamptz NOT NULL")
	if err := e.Ensure(ctx, s, day(2024, 1, 1), day(2024, 1, 4)); err != nil {
		t.Fatal(err)
	}
	err := e.Ensure(ctx, s, day(2024, 1, 1), day(2024, 1, 5))
	if !errors.Is(err, partition.ErrTooManyPartitions) {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{"storage.max_partitions", "day", "3 partitions"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the error %q does not name %q", err, want)
		}
	}
	if n := len(spans(t, e, s)); n != 3 {
		t.Fatalf("%d partitions", n)
	}
}

// Twenty writers that each find no partition for their row make it and
// write; none of them fails and every month has exactly one partition.
func TestEnsureUnderConcurrentWriters(t *testing.T) {
	pool, schema := scratch(t)
	ctx := context.Background()
	e := partition.New(pool, nil)
	s := partition.Spec{Schema: schema, Table: "busy", Key: "at", Kind: partition.KeyTimestamp, Width: partition.WidthMonth}
	createParent(t, e, pool, s, "w integer NOT NULL, at timestamptz NOT NULL")
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for w := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			at := day(2025, time.Month(1+w%6), 1+w)
			if err := e.Ensure(ctx, s, at, at.AddDate(0, 0, 40)); err != nil {
				errs <- err
				return
			}
			if _, err := pool.Exec(ctx, "INSERT INTO "+schema+".busy VALUES ($1, $2)", w, at); err != nil {
				errs <- fmt.Errorf("writer %d: %w", w, err)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	got := spans(t, e, s)
	if len(got) != 7 { // January to July 2025
		t.Fatalf("partitions %v", got)
	}
	for i := 1; i < len(got); i++ {
		if !got[i].from.Equal(got[i-1].to) {
			t.Fatalf("gap or overlap: %v", got)
		}
	}
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+schema+".busy").Scan(&n); err != nil || n != 20 {
		t.Fatalf("%d rows: %v", n, err)
	}
}

func TestUUIDv7KeyAndIndexes(t *testing.T) {
	pool, schema := scratch(t)
	ctx := context.Background()
	e := partition.New(pool, nil)
	s := partition.Spec{Schema: schema, Table: "series", Key: "id", Kind: partition.KeyUUIDv7, Width: partition.WidthMonth}
	createParent(t, e, pool, s, "id uuid NOT NULL PRIMARY KEY, v double precision")
	now := time.Now().UTC()
	if err := e.Ensure(ctx, s, now.AddDate(0, -2, 0), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got := spans(t, e, s)
	if len(got) != 3 || !got[0].from.Equal(time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -2, 0)) {
		t.Fatalf("partitions %v", got)
	}
	// The bound is the SQL floor of the moment, the same as Floor.
	var bound string
	if err := pool.QueryRow(ctx, `SELECT pg_get_expr(relpartbound, oid) FROM pg_class WHERE relname = $1 AND relnamespace = $2::regnamespace`,
		got[2].name, schema).Scan(&bound); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(bound, partition.Floor(got[2].from).String()) || !strings.Contains(bound, partition.Floor(got[2].to).String()) {
		t.Fatalf("bound %s, floor %s", bound, partition.Floor(got[2].from))
	}
	for range 5 {
		if _, err := pool.Exec(ctx, "INSERT INTO "+schema+".series VALUES ($1, 1)", uuid.Must(uuid.NewV7())); err != nil {
			t.Fatal(err)
		}
	}
	old := partition.Floor(now.AddDate(0, -2, 0))
	old[15] = 1
	if _, err := pool.Exec(ctx, "INSERT INTO "+schema+".series VALUES ($1, 2)", old); err != nil {
		t.Fatalf("late row: %v", err)
	}

	// An index built partition by partition ends valid and attached; a
	// partition made afterwards gets it too; a second run changes nothing.
	if err := e.CreateIndex(ctx, s, "series_v_idx", "(v)", nil); err != nil {
		t.Fatal(err)
	}
	if err := e.CreateIndex(ctx, s, "series_v_idx", "(v)", nil); err != nil {
		t.Fatal(err)
	}
	if err := e.Ensure(ctx, s, now, now.AddDate(0, 2, 0)); err != nil {
		t.Fatal(err)
	}
	var valid bool
	var leaves int
	if err := pool.QueryRow(ctx, `
		SELECT i.indisvalid, (SELECT count(*) FROM pg_partition_tree(i.indexrelid) t WHERE t.isleaf)
		FROM pg_index i WHERE i.indexrelid = to_regclass($1)`, schema+".series_v_idx").Scan(&valid, &leaves); err != nil {
		t.Fatal(err)
	}
	if parts := len(spans(t, e, s)); !valid || leaves != parts {
		t.Fatalf("index valid %v on %d of %d partitions", valid, leaves, parts)
	}
	if got := partition.PartitionIndexName("series_v_idx", got[0].name); got != "series_v_idx_p"+got[len(got)-8:] {
		t.Fatalf("partition index name %s", got)
	}
}

func TestSpecsAreChecked(t *testing.T) {
	e := partition.New(nil, nil)
	ctx := context.Background()
	for _, s := range []partition.Spec{
		{Schema: "deskdb", Table: "audit_events", Key: "at"},
		{Schema: "b_x", Table: strings.Repeat("t", 54), Key: "at"},
		{Schema: "b_x", Table: "t", Key: "at", Width: "fortnight"},
		{Schema: "b_x", Table: "t"},
	} {
		if err := e.Ensure(ctx, s, day(2024, 1, 1), day(2024, 2, 1)); err == nil {
			t.Errorf("spec %+v was accepted", s)
		}
	}
	if err := e.CreateIndex(ctx, partition.History, "x", "(id)", nil); err == nil {
		t.Error("an index on deskdb.record_history was accepted")
	}
}

// The record history goes through the definer functions: the runtime role,
// which does not own the table, makes and lists its partitions.
func TestHistoryBackendRunsAsTheRuntimeRole(t *testing.T) {
	pool := testutil.DB(t)
	ctx := context.Background()
	e := partition.New(pool, nil)
	var user string
	if err := pool.QueryRow(ctx, "SELECT current_user").Scan(&user); err != nil {
		t.Fatal(err)
	}
	from := time.Now().UTC().AddDate(-3, 0, 0)
	if err := e.Ensure(ctx, partition.History, from, from.AddDate(0, 2, 0)); err != nil {
		t.Fatalf("as %s: %v", user, err)
	}
	parts, err := e.List(ctx, partition.History)
	if err != nil {
		t.Fatal(err)
	}
	if parts[0].From.After(from) {
		t.Fatalf("oldest partition starts %s", parts[0].From)
	}
	if user == db.RoleApp {
		// The runtime role cannot do it directly.
		_, err := pool.Exec(ctx, `SELECT deskdb.partition_ensure('deskdb.record_history'::regclass, 'timestamptz', 'month', 500, $1, $2)`,
			from.AddDate(-1, 0, 0), from)
		if err == nil {
			t.Fatal("the runtime role made a partition of deskdb.record_history itself")
		}
	}
	// Beyond the allowed range the definer function refuses.
	if err := e.Ensure(ctx, partition.History, time.Now().AddDate(0, 0, 1), time.Now().AddDate(3, 0, 0)); err == nil {
		t.Fatal("a range three years ahead was accepted")
	}
}

func TestMaintainPremakesAndAnalyses(t *testing.T) {
	pool, schema := scratch(t)
	ctx := context.Background()
	owner := testutil.OwnerPool(t, pool)
	e := partition.New(owner, nil)
	s := partition.Spec{Schema: schema, Table: "watched", Key: "at", Kind: partition.KeyTimestamp, Width: partition.WidthWeek, Premake: 2}
	createParent(t, partition.New(pool, nil), pool, s, "at timestamptz NOT NULL")
	e.Watch(func(context.Context) ([]partition.Spec, error) { return []partition.Spec{s}, nil })
	r, err := e.Maintain(ctx, testutil.Logger(t))
	if err != nil {
		t.Fatal(err)
	}
	got := spans(t, e, s)
	if len(got) < 3 || got[len(got)-1].to.Before(time.Now().AddDate(0, 0, 14)) {
		t.Fatalf("premade %v", got)
	}
	hist, err := e.List(ctx, partition.History)
	if err != nil {
		t.Fatal(err)
	}
	if last := hist[len(hist)-1]; last.To.Before(time.Now().AddDate(0, 3, 0)) {
		t.Fatalf("history premade until %s", last.To)
	}
	analysed := strings.Join(r.Analyzed, ",")
	if !strings.Contains(analysed, "deskdb.record_history") || !strings.Contains(analysed, schema+".watched") {
		t.Fatalf("analysed %s", analysed)
	}
	if r.Budget.Capacity <= 0 || r.Budget.Relations <= 0 {
		t.Fatalf("budget %+v", r.Budget)
	}
}

// EnsureAt makes the partitions that contain the moments and none between
// them: one stray old reading must not create every month up to now.
func TestEnsureAtMakesOnlyTheNeededPartitions(t *testing.T) {
	pool, schema := scratch(t)
	ctx := context.Background()
	e := partition.New(pool, nil)
	s := partition.Spec{Schema: schema, Table: "sparse", Key: "at", Kind: partition.KeyTimestamp, Width: partition.WidthMonth, MaxPartitions: 5}
	createParent(t, e, pool, s, "at timestamptz NOT NULL")

	moments := []time.Time{day(2010, 3, 9), day(2010, 3, 20), day(2024, 6, 2), day(2024, 6, 30)}
	if err := e.EnsureAt(ctx, s, moments); err != nil {
		t.Fatal(err)
	}
	wantSpans(t, spans(t, e, s),
		span{"sparse_p20100301", day(2010, 3, 1), day(2010, 4, 1)},
		span{"sparse_p20240601", day(2024, 6, 1), day(2024, 7, 1)})
	// Idempotent, and a moment next to an existing partition adds one.
	if err := e.EnsureAt(ctx, s, append(moments, day(2024, 7, 5))); err != nil {
		t.Fatal(err)
	}
	if n := len(spans(t, e, s)); n != 3 {
		t.Fatalf("%d partitions, want 3", n)
	}
	// The cap counts partitions, not months: three more distinct months
	// reach it, a sixth is refused.
	if err := e.EnsureAt(ctx, s, []time.Time{day(2015, 1, 1), day(2016, 1, 1)}); err != nil {
		t.Fatal(err)
	}
	err := e.EnsureAt(ctx, s, []time.Time{day(2017, 1, 1)})
	if !errors.Is(err, partition.ErrTooManyPartitions) {
		t.Fatalf("err = %v", err)
	}
}
