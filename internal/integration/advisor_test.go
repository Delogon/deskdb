package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/advisor"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/testutil"
)

// advisorFixture is a table of orders with a saved view that sorts and filters.
type advisorFixture struct {
	s        *server
	admin    *client
	ws       api.WorkspaceInfo
	base     api.Base
	table    api.Table
	amount   api.Field
	customer api.Field
	shipped  api.Field
	view     api.View
	schema   string
	physical string
	column   map[uuid.UUID]string
}

const viewName = "Open orders"

// newAdvisorFixture seeds rows records with one INSERT ... SELECT, so that
// 200,000 of them take seconds, not minutes.
func newAdvisorFixture(t *testing.T, rows int) *advisorFixture {
	t.Helper()
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Shop")
	table := createTable(admin, base.ID, "Orders")
	f := &advisorFixture{s: s, admin: admin, ws: ws, base: base, column: map[uuid.UUID]string{}}
	f.amount = addField(admin, table.ID, "Amount", "number", nil)
	f.customer = addField(admin, table.ID, "Customer code", "text", nil)
	f.shipped = addField(admin, table.ID, "Shipped on", "date", nil)
	f.table = getTable(admin, table.ID)
	f.schema, f.physical = s.physical(table.ID)
	rowsQ, err := s.pool.Query(context.Background(), `SELECT id, physical_name FROM deskdb.fields WHERE table_id = $1`, table.ID)
	if err != nil {
		t.Fatal(err)
	}
	for rowsQ.Next() {
		var id uuid.UUID
		var name string
		if err := rowsQ.Scan(&id, &name); err != nil {
			t.Fatal(err)
		}
		f.column[id] = name
	}
	rowsQ.Close()
	if rows > 0 {
		f.seed(rows)
	}
	view := createView(admin, table.ID, viewName)
	f.view = view
	config := map[string]any{
		"sorts":  []map[string]any{{"fieldId": f.amount.ID.String(), "direction": "desc"}},
		"filter": map[string]any{"operator": "and", "args": []map[string]any{{"fieldId": f.customer.ID.String(), "operator": "eq", "value": "cust-42"}}},
	}
	admin.ok(http.MethodPatch, url("views", view.ID.String()), map[string]any{"config": config}, nil)
	return f
}

func (f *advisorFixture) qualified() string {
	return pgx.Identifier{f.schema, f.physical}.Sanitize()
}

func (f *advisorFixture) seed(rows int) {
	f.s.t.Helper()
	amount, customer, shipped := f.column[f.amount.ID], f.column[f.customer.ID], f.column[f.shipped.ID]
	sql := fmt.Sprintf(`INSERT INTO %s (id, %s, %s, %s)
		SELECT gen_random_uuid(), (i * 7919) %% 1000003, 'cust-' || (i %% 5000), DATE '2020-01-01' + (i %% 2000)
		FROM generate_series(1, %d) AS i`, f.qualified(),
		pgx.Identifier{amount}.Sanitize(), pgx.Identifier{customer}.Sanitize(), pgx.Identifier{shipped}.Sanitize(), rows)
	if _, err := f.s.pool.Exec(context.Background(), sql); err != nil {
		f.s.t.Fatalf("seed: %v", err)
	}
	if _, err := f.s.pool.Exec(context.Background(), "ANALYZE "+f.qualified()); err != nil {
		f.s.t.Fatalf("analyze: %v", err)
	}
}

// list asks for the view's query and returns how long the request took.
func (f *advisorFixture) list(value string) time.Duration {
	f.s.t.Helper()
	start := time.Now()
	var page api.RecordsPage
	f.admin.ok(http.MethodPost, url("tables", f.table.ID.String(), "records", "query"), map[string]any{
		"sorts":  []map[string]any{{"fieldId": f.amount.ID.String(), "direction": "desc"}},
		"filter": map[string]any{"operator": "and", "args": []map[string]any{{"fieldId": f.customer.ID.String(), "operator": "eq", "value": value}}},
		"limit":  50,
	}, &page)
	return time.Since(start)
}

func (f *advisorFixture) snapshot() tablehealth.Snapshot {
	f.s.t.Helper()
	ctx := context.Background()
	t, err := f.s.app.Tables.Load(ctx, f.table.ID)
	if err != nil {
		f.s.t.Fatal(err)
	}
	snap, err := f.s.app.Advisor.CatalogueSnapshot(ctx, t)
	if err != nil {
		f.s.t.Fatal(err)
	}
	snap.Table = t
	return snap
}

func (f *advisorFixture) findings() []tablehealth.Finding {
	f.s.t.Helper()
	if err := f.s.app.Advisor.Flush(context.Background()); err != nil {
		f.s.t.Fatal(err)
	}
	return f.s.app.Advisor.Source().Findings(context.Background(), f.snapshot())
}

func (f *advisorFixture) managed() []advisor.Index {
	f.s.t.Helper()
	list, err := f.s.app.Advisor.List(context.Background(), f.table.ID)
	if err != nil {
		f.s.t.Fatal(err)
	}
	return list
}

func (f *advisorFixture) waitReady(what string) advisor.Index {
	f.s.t.Helper()
	var ready advisor.Index
	testutil.EventuallyState(f.s.t, 120*time.Second, what, func() (bool, string) {
		list := f.managed()
		for _, x := range list {
			if x.State == advisor.StateReady {
				ready = x
				return true, ""
			}
			if x.State == advisor.StateFailed {
				f.s.t.Fatalf("%s: the build failed: %s", what, x.Error)
			}
		}
		return false, fmt.Sprintf("%+v", list)
	})
	return ready
}

// indexExists asks PostgreSQL, and says whether the index is valid.
func (f *advisorFixture) indexState(name string) string {
	f.s.t.Helper()
	var valid *bool
	err := f.s.pool.QueryRow(context.Background(), `
		SELECT i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relname = $2`, f.schema, name).Scan(&valid)
	switch {
	case err == pgx.ErrNoRows:
		return "none"
	case err != nil:
		f.s.t.Fatal(err)
	case *valid:
		return "valid"
	}
	return "invalid"
}

func (f *advisorFixture) auditCount(action audit.Action) int {
	f.s.t.Helper()
	return f.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1 AND workspace_id = $2`, string(action), f.ws.ID)
}

func (f *advisorFixture) plan(sql string) string {
	f.s.t.Helper()
	rows, err := f.s.pool.Query(context.Background(), "EXPLAIN "+sql)
	if err != nil {
		f.s.t.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			f.s.t.Fatal(err)
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// The whole story on 200,000 records: shapes are recorded, the advisor
// proposes an index with evidence, the automatic job builds it, and the plan
// of the same list query uses it and is faster.
func TestAdvisorProposesBuildsAndTheListUsesTheIndex(t *testing.T) {
	f := newAdvisorFixture(t, 200_000)
	ctx := context.Background()

	var before time.Duration
	for range 25 {
		d := f.list("cust-42")
		before = max(before, d)
	}
	var coldPlan = f.plan(fmt.Sprintf(`SELECT id FROM %s WHERE %s = 'cust-42' ORDER BY (%s) DESC NULLS LAST, id ASC LIMIT 51`,
		f.qualified(), pgx.Identifier{f.column[f.customer.ID]}.Sanitize(), pgx.Identifier{f.column[f.amount.ID]}.Sanitize()))
	if strings.Contains(coldPlan, "di_") {
		t.Fatalf("an index exists before the advisor built it:\n%s", coldPlan)
	}

	found := f.findings()
	if len(found) != 1 || found[0].Kind != advisor.FindingMissing {
		t.Fatalf("findings = %+v", found)
	}
	fd := found[0]
	if fd.Severity != tablehealth.Advice || fd.Action == nil || !fd.Action.Auto || fd.Action.Kind != advisor.ActionBuild {
		t.Errorf("finding = %+v", fd)
	}
	if len(fd.FieldIDs) != 2 || fd.FieldIDs[0] != f.customer.ID || fd.FieldIDs[1] != f.amount.ID {
		t.Errorf("fields = %v, want customer then amount", fd.FieldIDs)
	}
	ev := fd.Evidence
	if views, _ := ev["views"].([]string); len(views) != 1 || views[0] != viewName {
		t.Errorf("views = %v", ev["views"])
	}
	if uses, _ := ev["uses"].(int64); uses < 25 {
		t.Errorf("uses = %v", ev["uses"])
	}
	if size, _ := ev["estimatedIndexBytes"].(int64); size < 1<<20 {
		t.Errorf("estimated size = %v", ev["estimatedIndexBytes"])
	}
	for _, k := range []string{"avgMs", "maxMs", "estimatedBuildSeconds"} {
		if _, ok := ev[k]; !ok {
			t.Errorf("evidence has no %s", k)
		}
	}
	// Evidence is numbers and names: no value of a cell.
	if raw, _ := json.Marshal(ev); strings.Contains(string(raw), "cust-42") {
		t.Errorf("evidence holds a value: %s", raw)
	}

	// The automatic job queues one build.
	queued, err := f.s.app.Advisor.RunAuto(ctx)
	if err != nil || !queued {
		t.Fatalf("RunAuto = %v, %v", queued, err)
	}
	x := f.waitReady("the automatic build")
	if x.Kind != "btree" || x.CreatedBy != nil || !strings.HasPrefix(x.Name, "di_") || x.Bytes <= 0 {
		t.Errorf("index = %+v", x)
	}
	if !strings.Contains(x.Reason, viewName) {
		t.Errorf("reason = %q, want the view's name", x.Reason)
	}
	if f.indexState(x.Name) != "valid" {
		t.Errorf("the index is %s in PostgreSQL", f.indexState(x.Name))
	}
	if !f.s.app.Advisor.Ready(ctx, f.table.ID, "btree", []uuid.UUID{f.customer.ID, f.amount.ID}) ||
		!f.s.app.Advisor.Ready(ctx, f.table.ID, "btree", []uuid.UUID{f.customer.ID}) ||
		f.s.app.Advisor.Ready(ctx, f.table.ID, "btree", []uuid.UUID{f.amount.ID}) {
		t.Error("Ready does not follow the leading columns")
	}
	if n := f.auditCount(audit.IndexManagedCreated); n != 1 {
		t.Errorf("%d created events, want 1", n)
	}
	if again := f.findings(); len(again) != 0 {
		t.Errorf("the advice stays after the build: %+v", again)
	}
	if _, err := f.s.pool.Exec(ctx, "ANALYZE "+f.qualified()); err != nil {
		t.Fatal(err)
	}
	warmPlan := f.plan(fmt.Sprintf(`SELECT id FROM %s WHERE %s = 'cust-42' ORDER BY (%s) DESC NULLS LAST, id ASC LIMIT 51`,
		f.qualified(), pgx.Identifier{f.column[f.customer.ID]}.Sanitize(), pgx.Identifier{f.column[f.amount.ID]}.Sanitize()))
	if !strings.Contains(warmPlan, x.Name) || strings.Contains(warmPlan, "Seq Scan") {
		t.Errorf("the plan does not use %s:\n%s", x.Name, warmPlan)
	}
	// The fastest of five: one list slowed by the machine (CI runs other
	// tests and jobs meanwhile) says nothing about the index. The plan above
	// already shows that the index is used.
	after := time.Duration(1<<63 - 1)
	for range 5 {
		after = min(after, f.list("cust-42"))
	}
	t.Logf("slowest list before %v, fastest after %v", before, after)
	if after >= before {
		t.Errorf("the list is not faster: before %v, after %v", before, after)
	}
}

// Shapes hold field ids, directions and operator classes, and are bounded.
func TestAdvisorShapesHoldNoValueAndAreBounded(t *testing.T) {
	f := newAdvisorFixture(t, 100)
	ctx := context.Background()
	f.list("SECRET-VALUE-123")
	f.list("SECRET-VALUE-123")
	if err := f.s.app.Advisor.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	var dump string
	if err := f.s.pool.QueryRow(ctx, `SELECT coalesce(string_agg(q::text, ' '), '') FROM deskdb.query_shapes q`).Scan(&dump); err != nil {
		t.Fatal(err)
	}
	if dump == "" || strings.Contains(dump, "SECRET") || strings.Contains(dump, "cust-42") {
		t.Fatalf("query_shapes = %q", dump)
	}
	var uses int64
	if err := f.s.pool.QueryRow(ctx, `SELECT sum(uses) FROM deskdb.query_shapes WHERE table_id = $1`, f.table.ID).Scan(&uses); err != nil || uses != 2 {
		t.Fatalf("uses = %d, %v", uses, err)
	}

	// 300 different shapes, flushed in two rounds: at most 200 stay.
	rec := f.s.app.Advisor.Shapes
	for round := range 2 {
		for i := range 150 {
			id := uuid.UUID{0: byte(i), 1: byte(round), 15: 7}
			rec.RecordShape(f.table.ID, []api.Sort{{FieldID: id}}, nil, time.Millisecond)
		}
		if err := f.s.app.Advisor.Flush(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.s.count(`SELECT count(*) FROM deskdb.query_shapes WHERE table_id = $1`, f.table.ID); n != advisor.MaxShapesPerTable {
		t.Errorf("%d shapes stored, want %d", n, advisor.MaxShapesPerTable)
	}
}

// The caps: the number of indexes, and the disk they may take.
func TestAdvisorCaps(t *testing.T) {
	f := newAdvisorFixture(t, 5000)
	ctx := context.Background()
	// A table with many wide indexes: add number fields.
	var ids []uuid.UUID
	for i := range 5 {
		ids = append(ids, addField(f.admin, f.table.ID, fmt.Sprintf("N%d", i), "number", nil).ID)
	}
	tbl, err := f.s.app.Tables.Load(ctx, f.table.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.pool.Exec(ctx, "ANALYZE "+f.qualified()); err != nil {
		t.Fatal(err)
	}
	// The count cap, from the instance setting.
	if err := f.s.app.Settings.Update(ctx, userID(f.s, adminEmail), map[string]any{advisor.KeyMaxIndexes: 2}); err != nil {
		t.Fatal(err)
	}
	ensure := func(by *uuid.UUID, fields ...uuid.UUID) error {
		_, err := f.s.app.Advisor.Ensure(ctx, advisor.IndexSpec{Table: tbl, Kind: advisor.KindBTree, FieldIDs: fields, WithID: true, By: by, Reason: "test"})
		return err
	}
	if err := ensure(nil, ids[0]); err != nil {
		t.Fatal(err)
	}
	if err := ensure(nil, ids[1]); err != nil {
		t.Fatal(err)
	}
	if err := ensure(nil, ids[2]); err == nil || !strings.Contains(err.Error(), "most indexes") {
		t.Fatalf("the third index: %v", err)
	}
	// The same index again is not a new one.
	a, _ := f.s.app.Advisor.Ensure(ctx, advisor.IndexSpec{Table: tbl, Kind: advisor.KindBTree, FieldIDs: ids[:1], WithID: true})
	b, _ := f.s.app.Advisor.Ensure(ctx, advisor.IndexSpec{Table: tbl, Kind: advisor.KindBTree, FieldIDs: ids[:1], WithID: true})
	if a == uuid.Nil || a != b {
		t.Errorf("the same spec gave %v and %v", a, b)
	}
	if err := f.s.app.Settings.Update(ctx, userID(f.s, adminEmail), map[string]any{advisor.KeyMaxIndexes: 6}); err != nil {
		t.Fatal(err)
	}
	// The disk cap: the indexes already take about as much as the table.
	if _, err := f.s.pool.Exec(ctx, `UPDATE deskdb.managed_indexes SET state = 'ready', bytes = (SELECT pg_table_size($2::regclass)) WHERE table_id = $1`,
		f.table.ID, f.qualified()); err != nil {
		t.Fatal(err)
	}
	if err := ensure(nil, ids[3]); err == nil || !strings.Contains(err.Error(), "more disk") {
		t.Fatalf("over the disk cap: %v", err)
	}
	person := userID(f.s, adminEmail)
	if err := ensure(&person, ids[3]); err != nil {
		t.Fatalf("a person may go past the disk cap: %v", err)
	}
}

// A build that dies leaves an invalid index; it is dropped and the build runs again.
func TestAdvisorCleansUpAnInvalidIndexAfterACrash(t *testing.T) {
	f := newAdvisorFixture(t, 3000)
	ctx := context.Background()
	tbl, err := f.s.app.Tables.Load(ctx, f.table.ID)
	if err != nil {
		t.Fatal(err)
	}
	col := pgx.Identifier{f.column[f.shipped.ID]}.Sanitize()
	name := "di_crashed00001"
	// A unique index over repeating values fails halfway and stays invalid.
	owner := f.s.owner()
	if _, err := owner.Exec(ctx, fmt.Sprintf(`CREATE UNIQUE INDEX CONCURRENTLY %s ON %s (%s)`, name, f.qualified(), col)); err == nil {
		t.Fatal("the unique index was built over repeating values")
	}
	if f.indexState(name) != "invalid" {
		t.Fatalf("the leftover index is %s", f.indexState(name))
	}
	if _, err := f.s.pool.Exec(ctx, `
		INSERT INTO deskdb.managed_indexes (base_id, table_id, schema_name, field_ids, kind, index_name, definition, state, reason)
		VALUES ($1, $2, $3, $4, 'btree', $5, $6, 'building', 'crash test')`,
		tbl.BaseID, tbl.ID, f.schema, []uuid.UUID{f.shipped.ID}, name,
		fmt.Sprintf(`CREATE INDEX CONCURRENTLY IF NOT EXISTS %s ON %s (%s ASC NULLS LAST)`, name, f.qualified(), col)); err != nil {
		t.Fatal(err)
	}
	if err := f.s.app.Advisor.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	x := f.waitReady("the rebuild")
	if x.Name != name || f.indexState(name) != "valid" {
		t.Fatalf("index %s is %s (%+v)", name, f.indexState(name), x)
	}
}

// Unused system-made indexes go after 30 days; a person's index stays.
func TestAdvisorDropsUnusedIndexes(t *testing.T) {
	f := newAdvisorFixture(t, 3000)
	ctx := context.Background()
	tbl, err := f.s.app.Tables.Load(ctx, f.table.ID)
	if err != nil {
		t.Fatal(err)
	}
	person := userID(f.s, adminEmail)
	mine, err := f.s.app.Advisor.Ensure(ctx, advisor.IndexSpec{Table: tbl, Kind: advisor.KindBTree, FieldIDs: []uuid.UUID{f.amount.ID}, By: &person, Reason: "mine"})
	if err != nil {
		t.Fatal(err)
	}
	ours, err := f.s.app.Advisor.Ensure(ctx, advisor.IndexSpec{Table: tbl, Kind: advisor.KindBTree, FieldIDs: []uuid.UUID{f.shipped.ID}, Reason: "ours"})
	if err != nil {
		t.Fatal(err)
	}
	waitIndexes(t, f, 2)
	if _, err := f.s.pool.Exec(ctx, `UPDATE deskdb.managed_indexes SET last_used_at = now() - interval '20 days' WHERE table_id = $1`, f.table.ID); err != nil {
		t.Fatal(err)
	}
	var unused int
	for _, fd := range f.findings() {
		if fd.Kind == advisor.FindingUnused {
			unused++
			if fd.Action == nil || fd.Action.Kind != advisor.ActionDrop || fd.Action.Auto {
				t.Errorf("unused finding = %+v", fd)
			}
		}
	}
	if unused != 2 {
		t.Fatalf("%d unused findings, want 2", unused)
	}
	if _, err := f.s.pool.Exec(ctx, `UPDATE deskdb.managed_indexes SET last_used_at = now() - interval '31 days' WHERE table_id = $1`, f.table.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.s.app.Advisor.RefreshUsage(ctx); err != nil {
		t.Fatal(err)
	}
	n, err := f.s.app.Advisor.DropUnused(ctx)
	if err != nil || n != 1 {
		t.Fatalf("DropUnused = %d, %v", n, err)
	}
	if _, err := f.s.app.Advisor.Get(ctx, ours); err == nil {
		t.Error("the system-made index is still listed")
	}
	if _, err := f.s.app.Advisor.Get(ctx, mine); err != nil {
		t.Errorf("the person's index went: %v", err)
	}
	if got := f.auditCount(audit.IndexManagedDropped); got != 1 {
		t.Errorf("%d dropped events, want 1", got)
	}
	// A person drops theirs from the finding.
	src := f.s.app.Advisor.Source()
	for _, fd := range f.findings() {
		if fd.Kind == advisor.FindingUnused {
			if err := src.Apply(ctx, aiActor(f.s), fd); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(f.managed()) != 0 {
		t.Errorf("indexes left: %+v", f.managed())
	}
}

func waitIndexes(t *testing.T, f *advisorFixture, n int) {
	t.Helper()
	testutil.EventuallyState(t, 120*time.Second, fmt.Sprintf("%d indexes to be ready", n), func() (bool, string) {
		list := f.managed()
		ready := 0
		for _, x := range list {
			if x.State == advisor.StateReady {
				ready++
			}
		}
		return ready >= n, fmt.Sprintf("%+v", list)
	})
}

// Deleting a field drops the indexes that cover it first.
func TestAdvisorDropsIndexesOfAFieldThatGoesAway(t *testing.T) {
	f := newAdvisorFixture(t, 2000)
	ctx := context.Background()
	tbl, err := f.s.app.Tables.Load(ctx, f.table.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.app.Advisor.Ensure(ctx, advisor.IndexSpec{Table: tbl, Kind: advisor.KindBTree, FieldIDs: []uuid.UUID{f.customer.ID, f.amount.ID}, Reason: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.app.Advisor.Ensure(ctx, advisor.IndexSpec{Table: tbl, Kind: advisor.KindBTree, FieldIDs: []uuid.UUID{f.shipped.ID}, Reason: "y"}); err != nil {
		t.Fatal(err)
	}
	waitIndexes(t, f, 2)
	names := map[uuid.UUID]string{}
	for _, x := range f.managed() {
		names[x.ID] = x.Name
	}
	f.admin.send(http.MethodDelete, url("fields", f.customer.ID.String()), nil).wantStatus(http.StatusNoContent)
	purge(f.admin, trashItem(f.admin, f.ws.ID, "field", f.customer.ID)).wantStatus(http.StatusNoContent)
	left := f.managed()
	if len(left) != 1 || len(left[0].FieldIDs) != 1 || left[0].FieldIDs[0] != f.shipped.ID {
		t.Fatalf("managed indexes after the delete: %+v", left)
	}
	for id, name := range names {
		if id != left[0].ID && f.indexState(name) != "none" {
			t.Errorf("index %s is still in PostgreSQL", name)
		}
	}
	if got := f.auditCount(audit.IndexManagedDropped); got != 1 {
		t.Errorf("%d dropped events, want 1", got)
	}

	// A type conversion drops them as well.
	r := f.admin.send(http.MethodPost, url("fields", f.shipped.ID.String(), "conversion", "preview"), map[string]any{"type": "dateTime"})
	if r.status == http.StatusOK {
		var preview api.FieldConversionPreview
		r.into(&preview)
		f.admin.ok(http.MethodPost, url("fields", f.shipped.ID.String(), "conversion"), map[string]any{"type": "dateTime", "token": preview.Token}, nil)
		if left := f.managed(); len(left) != 0 {
			t.Errorf("the conversion kept %+v", left)
		}
	}
}

// With automatic indexes off, the advice waits for a click.
func TestAdvisorAutoModeOffWaitsForAClick(t *testing.T) {
	f := newAdvisorFixture(t, 200_000)
	ctx := context.Background()
	for range 25 {
		f.list("cust-42")
	}
	if err := f.s.app.Settings.Update(ctx, userID(f.s, adminEmail), map[string]any{advisor.KeyAutoIndex: false}); err != nil {
		t.Fatal(err)
	}
	if queued, err := f.s.app.Advisor.RunAuto(ctx); err != nil || queued {
		t.Fatalf("with the switch off RunAuto = %v, %v", queued, err)
	}
	if len(f.managed()) != 0 {
		t.Fatal("an index was queued")
	}
	// The base switch overrides the instance setting in both directions.
	f.admin.ok(http.MethodPut, url("bases", f.base.ID.String(), "auto-index"), map[string]any{"enabled": true}, nil)
	var st advisor.AutoIndexState
	f.admin.ok(http.MethodGet, url("bases", f.base.ID.String(), "auto-index"), nil, &st)
	if st.Enabled == nil || !*st.Enabled || st.Instance || !st.Effective {
		t.Errorf("state = %+v", st)
	}
	f.admin.ok(http.MethodPut, url("bases", f.base.ID.String(), "auto-index"), map[string]any{"enabled": false}, nil)
	if err := f.s.app.Settings.Update(ctx, userID(f.s, adminEmail), map[string]any{advisor.KeyAutoIndex: true}); err != nil {
		t.Fatal(err)
	}
	if queued, err := f.s.app.Advisor.RunAuto(ctx); err != nil || queued {
		t.Fatalf("with the base's switch off RunAuto = %v, %v", queued, err)
	}
	f.admin.ok(http.MethodPut, url("bases", f.base.ID.String(), "auto-index"), map[string]any{"enabled": nil}, nil)
	// The click: a person applies the finding.
	found := f.findings()
	if len(found) != 1 {
		t.Fatalf("findings = %+v", found)
	}
	if err := f.s.app.Advisor.Source().Apply(ctx, aiActor(f.s), found[0]); err != nil {
		t.Fatal(err)
	}
	x := f.waitReady("the build after the click")
	if x.CreatedBy == nil {
		t.Error("the index is not marked as made by a person")
	}
}

// The base switch and the finding actions are in the role matrix.
var advisorRoleCases = []roleCase{
	{"getBaseAutoIndex", authz.ActionRead, send(http.MethodGet,
		func(f *roleFixture) string { return url("bases", f.base.ID.String(), "auto-index") }, nil)},
	{"setBaseAutoIndex", authz.ActionSchemaEdit, send(http.MethodPut,
		func(f *roleFixture) string { return url("bases", f.base.ID.String(), "auto-index") },
		func(*roleFixture) any { return map[string]any{"enabled": true} })},
}

func init() {
	roleCases = append(roleCases, advisorRoleCases...)
	auditedBy["setBaseAutoIndex"] = audit.IndexAutoUpdated
	auditReadOnly = append(auditReadOnly, "getBaseAutoIndex")
	auditedElsewhere[audit.IndexManagedCreated] = "TestAdvisorProposesBuildsAndTheListUsesTheIndex"
	auditedElsewhere[audit.IndexManagedDropped] = "TestAdvisorDropsUnusedIndexes"
}
