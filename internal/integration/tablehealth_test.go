package integration

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

// Table health (M7-D01, docs/guide/table-health.md): snapshots from the
// catalogue, the daily sample, growth, the size class, who sees which finding,
// and dismissals that come back when a finding gets worse.

// healthTestSource is a source of the tests: it reports a demo finding with an
// action for every table, and what a test sets in extra.
type healthTestSource struct{}

var healthTest struct {
	sync.Mutex
	extra   func(tablehealth.Snapshot) []tablehealth.Finding
	applied []string
}

func (healthTestSource) Kind() string { return "healthtest" }

func (healthTestSource) Findings(_ context.Context, s tablehealth.Snapshot) []tablehealth.Finding {
	healthTest.Lock()
	defer healthTest.Unlock()
	out := []tablehealth.Finding{{
		Kind: "healthtest.demo", Severity: tablehealth.Advice,
		Evidence: map[string]any{"rows": s.Rows},
		Action:   &tablehealth.Action{Kind: "noop"},
	}}
	if healthTest.extra != nil {
		out = append(out, healthTest.extra(s)...)
	}
	return out
}

func (healthTestSource) Apply(_ context.Context, _ auth.Actor, f tablehealth.Finding) error {
	healthTest.Lock()
	defer healthTest.Unlock()
	healthTest.applied = append(healthTest.applied, f.Kind+" "+f.TableID.String())
	return nil
}

func setExtra(t *testing.T, fn func(tablehealth.Snapshot) []tablehealth.Finding) {
	t.Helper()
	healthTest.Lock()
	healthTest.extra = fn
	healthTest.Unlock()
	t.Cleanup(func() {
		healthTest.Lock()
		healthTest.extra = nil
		healthTest.Unlock()
	})
}

func init() {
	tablehealth.Register(healthTestSource{})

	healthPath := func(f *roleFixture) string {
		return url("bases", f.base.ID.String(), "tables", f.table.ID.String(), "health")
	}
	roleCases = append(roleCases,
		roleCase{"getBaseHealth", authz.ActionRead, send(http.MethodGet,
			func(f *roleFixture) string { return url("bases", f.base.ID.String(), "health") }, nil)},
		roleCase{"getTableHealth", authz.ActionRead, send(http.MethodGet, healthPath, nil)},
		roleCase{"applyHealthAction", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
			return c.send(http.MethodPost, healthPath(f)+"/actions", tablehealth.ActionRequest{Kind: "healthtest.demo"})
		}},
		roleCase{"dismissHealthFinding", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
			return c.send(http.MethodPost, healthPath(f)+"/dismissals", tablehealth.DismissRequest{Kind: "healthtest.demo"})
		}},
		roleCase{"cancelHealthJob", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
			var id uuid.UUID
			if err := f.s.pool.QueryRow(context.Background(), `
				INSERT INTO deskdb.heavy_jobs (kind, base_id, table_id, state) VALUES ('index.build', $1, $2, 'queued')
				RETURNING id`, f.base.ID, f.table.ID).Scan(&id); err != nil {
				f.s.t.Fatal(err)
			}
			return c.send(http.MethodPost, url("bases", f.base.ID.String(), "health", "jobs", id.String(), "cancel"), nil)
		}},
	)
	auditedBy["applyHealthAction"] = audit.TableHealthApplied
	auditedBy["dismissHealthFinding"] = audit.TableHealthDismissed
	auditedBy["cancelHealthJob"] = audit.TableHealthJobCancel
	auditReadOnly = append(auditReadOnly, "getBaseHealth", "getTableHealth")
	auditedElsewhere[audit.AdminHeavyJobCancel] = "TestAdminTableHealthList"
}

// healthBase is a base with one table whose rows are written straight into
// PostgreSQL, so that the statistics are known.
type healthBase struct {
	s      *server
	ada    *client
	ws     api.WorkspaceInfo
	base   api.Base
	table  api.Table
	number api.Field
	schema string
	phys   string
	numCol string
	nameCl string
}

func newHealthBase(t *testing.T) *healthBase {
	t.Helper()
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.Limits.RequestsPerMinute = 1_000_000
		cfg.Limits.UserRequestsPerMinute = 1_000_000
		cfg.Limits.TokenRequestsPerMinute = 1_000_000
	})
	ada, ws := s.admin()
	h := &healthBase{s: s, ada: ada, ws: ws}
	h.base = createBase(ada, ws.ID, "Shop")
	h.table = createTable(ada, h.base.ID, "Orders")
	h.number = addField(ada, h.table.ID, "Amount", "number", nil)
	h.schema, h.phys = s.physical(h.table.ID)
	h.numCol = h.column(h.number.ID)
	h.nameCl = h.column(primary(ada, h.table).ID)
	// Autovacuum would clean up the dead rows a test counts.
	h.ddl(fmt.Sprintf(`ALTER TABLE %s SET (autovacuum_enabled = false)`, h.rel()))
	return h
}

func (h *healthBase) rel() string { return fmt.Sprintf(`"%s"."%s"`, h.schema, h.phys) }

func (h *healthBase) column(fieldID uuid.UUID) string {
	var name string
	if err := h.s.pool.QueryRow(context.Background(), `SELECT physical_name FROM deskdb.fields WHERE id = $1`, fieldID).Scan(&name); err != nil {
		h.s.t.Fatal(err)
	}
	return name
}

func (h *healthBase) exec(sql string, args ...any) {
	h.s.t.Helper()
	if _, err := h.s.pool.Exec(context.Background(), sql, args...); err != nil {
		h.s.t.Fatalf("%s: %v", sql, err)
	}
}

// ddl runs statements that create or change objects of the base, as the role
// that owns them (the way DeskDB does it).
func (h *healthBase) ddl(statements ...string) {
	h.s.t.Helper()
	ctx := context.Background()
	err := pgx.BeginFunc(ctx, h.s.pool, func(tx pgx.Tx) error {
		if err := db.SetBasesRole(ctx, tx); err != nil {
			return err
		}
		for _, sql := range statements {
			if _, err := tx.Exec(ctx, sql); err != nil {
				return fmt.Errorf("%s: %w", sql, err)
			}
		}
		return nil
	})
	if err != nil {
		h.s.t.Fatal(err)
	}
}

// fill writes n rows with the numbers 1 to n.
func (h *healthBase) fill(n int) {
	h.s.t.Helper()
	ctx := context.Background()
	// PostgreSQL reports the inserts before ANALYZE sets the estimate, or it
	// would count them on top of it.
	err := pgx.BeginFunc(ctx, h.s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`INSERT INTO %s ("%s", "%s") SELECT 'order ' || g, g FROM generate_series(1, %d) g`, h.rel(), h.nameCl, h.numCol, n)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `SELECT pg_stat_force_next_flush()`)
		return err
	})
	if err != nil {
		h.s.t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	h.exec(`ANALYZE ` + h.rel())
}

func (h *healthBase) svc() *tablehealth.Service { return h.s.app.TableHealth }

func (h *healthBase) health(c *client) tablehealth.TableHealth {
	h.s.t.Helper()
	var out tablehealth.TableHealth
	c.ok(http.MethodGet, url("bases", h.base.ID.String(), "tables", h.table.ID.String(), "health"), nil, &out)
	return out
}

func findingNamed(h tablehealth.TableHealth, kind string) *tablehealth.FindingView {
	for i := range h.Findings {
		if h.Findings[i].Kind == kind {
			return &h.Findings[i]
		}
	}
	return nil
}

// waitStats waits until PostgreSQL's statistics collector has reported what a
// test did (statistics are flushed a moment after a transaction ends).
func waitStats(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("PostgreSQL's statistics did not catch up")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func TestSnapshotNumbersOfASeededTable(t *testing.T) {
	h := newHealthBase(t)
	ctx := context.Background()
	if n, err := h.svc().RunSample(ctx); err != nil || n < 1 {
		t.Fatalf("first sample: %d tables, %v", n, err)
	}
	h.fill(3000)
	// Delete half in one transaction and make PostgreSQL report it at once.
	tx, err := h.s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE "%s" %% 2 = 0`, h.rel(), h.numCol)); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_stat_force_next_flush()`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	var snap tablehealth.Snapshot
	waitStats(t, func() bool {
		var err error
		if snap, err = h.svc().Snapshot(ctx, h.table.ID); err != nil {
			t.Fatal(err)
		}
		return snap.Deletes == 1500 && snap.Inserts == 3000
	})
	if snap.Rows != 1500 {
		t.Errorf("rows = %d, want 1500", snap.Rows)
	}
	if snap.DeadRatio < 0.45 || snap.DeadRatio > 0.55 {
		t.Errorf("dead ratio = %v, want about 0.5", snap.DeadRatio)
	}
	if snap.Updates != 0 {
		t.Errorf("updates = %d, want 0", snap.Updates)
	}
	var heap, index int64
	if err := h.s.pool.QueryRow(ctx, fmt.Sprintf(`SELECT pg_relation_size('%s'), pg_indexes_size('%s')`, h.rel(), h.rel())).Scan(&heap, &index); err != nil {
		t.Fatal(err)
	}
	if snap.Bytes != heap || snap.IndexBytes != index || heap == 0 || index == 0 {
		t.Errorf("bytes = %d (heap %d), index bytes = %d (%d)", snap.Bytes, heap, snap.IndexBytes, index)
	}
	// The planner's numbers of the column, and nothing else.
	var amount *tablehealth.ColumnStats
	for i := range snap.Columns {
		if snap.Columns[i].FieldID == h.number.ID {
			amount = &snap.Columns[i]
		}
	}
	if amount == nil {
		t.Fatalf("no statistics for the number field: %+v", snap.Columns)
	}
	if amount.NullFrac != 0 || amount.AvgWidth <= 0 || amount.Distinct > -0.9 {
		t.Errorf("column statistics = %+v, want no nulls, a width and all values distinct", amount)
	}

	// The endpoint shows the same, with the bloat finding and its evidence.
	got := h.health(h.ada)
	if got.Rows != 1500 || got.TotalBytes != got.Bytes+got.IndexBytes+got.ToastBytes || got.SizeClass != "small" {
		t.Errorf("health = %+v", got)
	}
	bloat := findingNamed(got, "table.bloat")
	if bloat == nil || bloat.Severity != "attention" {
		t.Fatalf("no attention finding table.bloat: %+v", got.Findings)
	}
	if bloat.Evidence["deadRows"] == nil || bloat.Evidence["deadRatio"] == nil {
		t.Errorf("evidence = %v", bloat.Evidence)
	}
	// Attention findings come first.
	if got.Findings[0].Kind != "table.bloat" {
		t.Errorf("first finding = %s, want the attention one first", got.Findings[0].Kind)
	}
}

func TestGrowthFromTwoSamples(t *testing.T) {
	h := newHealthBase(t)
	ctx := context.Background()
	h.fill(3000)
	// A sample from ten days ago with 1,000 rows and 1 MB.
	h.exec(`INSERT INTO deskdb.table_stats (table_id, day, sampled_at, rows, bytes, inserts, updates, deletes)
		VALUES ($1, (now() - interval '10 days')::date, now() - interval '10 days', 1000, 8192, 0, 0, 0)`, h.table.ID)
	waitStats(t, func() bool {
		snap, err := h.svc().Snapshot(ctx, h.table.ID)
		if err != nil {
			t.Fatal(err)
		}
		return snap.Inserts >= 3000
	})
	snap, err := h.svc().Snapshot(ctx, h.table.ID)
	if err != nil {
		t.Fatal(err)
	}
	if snap.GrowthPerDay < 199 || snap.GrowthPerDay > 201 {
		t.Errorf("growth per day = %d, want 200 (1,000 to 3,000 rows in ten days)", snap.GrowthPerDay)
	}
	got := h.health(h.ada)
	if got.GrowthPerDay != snap.GrowthPerDay || got.BytesGrowthPerDay <= 0 || got.SampledSince == nil {
		t.Errorf("health growth = %d, bytes/day %d, since %v", got.GrowthPerDay, got.BytesGrowthPerDay, got.SampledSince)
	}
	// Inserts since the first sample are what PostgreSQL counted, minus what
	// the first sample held: here it held zero.
	if got.Inserts < 3000 {
		t.Errorf("inserts = %d", got.Inserts)
	}
}

func TestPartitionedTableSumsItsPartitions(t *testing.T) {
	h := newHealthBase(t)
	ctx := context.Background()
	sch := fmt.Sprintf(`"%s"`, h.schema)
	h.ddl(
		fmt.Sprintf(`CREATE TABLE %s.parted (LIKE %s INCLUDING DEFAULTS) PARTITION BY RANGE (created_at)`, sch, h.rel()),
		fmt.Sprintf(`CREATE TABLE %s.parted_a PARTITION OF %s.parted FOR VALUES FROM ('2020-01-01') TO ('2025-01-01')`, sch, sch),
		fmt.Sprintf(`CREATE TABLE %s.parted_b PARTITION OF %s.parted FOR VALUES FROM ('2025-01-01') TO ('2100-01-01')`, sch, sch),
		fmt.Sprintf(`INSERT INTO %s.parted ("%s", "%s", created_at) SELECT 'p' || g, g, CASE WHEN g %% 3 = 0 THEN '2024-05-05' ELSE '2026-05-05' END::timestamptz
			FROM generate_series(1, 1500) g`, sch, h.nameCl, h.numCol),
		`ANALYZE `+sch+`.parted`)
	h.exec(`UPDATE deskdb.tables SET physical_name = 'parted' WHERE id = $1`, h.table.ID)

	snap, err := h.svc().Snapshot(ctx, h.table.ID)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Rows != 1500 {
		t.Errorf("rows = %d, want the 1,500 rows of both partitions", snap.Rows)
	}
	var heap int64
	if err := h.s.pool.QueryRow(ctx, fmt.Sprintf(`SELECT pg_relation_size('%s.parted_a') + pg_relation_size('%s.parted_b')`, sch, sch)).Scan(&heap); err != nil {
		t.Fatal(err)
	}
	if snap.Bytes != heap || heap == 0 {
		t.Errorf("bytes = %d, want the %d of the partitions", snap.Bytes, heap)
	}
	var withStats int
	for _, c := range snap.Columns {
		if c.FieldID == h.number.ID {
			withStats++
		}
	}
	if withStats != 1 {
		t.Errorf("the number field has statistics %d times, want once", withStats)
	}
	// The daily sample stores the sum as well.
	if _, err := h.svc().RunSample(ctx); err != nil {
		t.Fatal(err)
	}
	if n := h.s.count(`SELECT count(*) FROM deskdb.table_stats WHERE table_id = $1 AND rows = 1500 AND bytes = $2`, h.table.ID, heap); n != 1 {
		t.Errorf("the sample holds the partitions' sum %d times", n)
	}
}

func TestSizeClassFollowsStorageLargeRows(t *testing.T) {
	h := newHealthBase(t)
	ctx := context.Background()
	h.fill(300)
	tbl, err := h.s.app.Tables.Load(ctx, h.table.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The default of the standard profile is a million rows.
	if got := h.svc().SizeClass(ctx, tbl); got != tablehealth.Small {
		t.Errorf("300 rows = %v, want small", got)
	}
	if got := h.health(h.ada); got.SizeClass != "small" || findingNamed(got, "table.large") != nil {
		t.Errorf("300 rows: class %s, findings %+v", got.SizeClass, got.Findings)
	}
	admin := userID(h.s, adminEmail)
	set := func(n int64) {
		if err := h.s.app.Settings.Update(ctx, admin, map[string]any{tablehealth.KeyLargeRows: n}); err != nil {
			t.Fatal(err)
		}
	}
	set(3000) // a tenth of it is 300 rows: medium
	waitClass := func(want tablehealth.SizeClass) {
		deadline := time.Now().Add(40 * time.Second)
		for h.svc().SizeClass(ctx, tbl) != want {
			if time.Now().After(deadline) {
				t.Fatalf("size class never became %v", want)
			}
			time.Sleep(time.Second)
		}
	}
	waitClass(tablehealth.Medium)
	set(1000)
	h.fill(0)
	set(300)
	waitClass(tablehealth.Large)
	large := findingNamed(h.health(h.ada), "table.large")
	if large == nil || large.Severity != "info" || large.Evidence["largeRows"] != float64(300) {
		t.Errorf("table.large = %+v", large)
	}
}

func TestLargeRowsDefaultsByProfile(t *testing.T) {
	s := start(t)
	for profile, want := range map[kernel.Profile]int64{
		kernel.ProfileStandard: 1_000_000, kernel.ProfileMini: 500_000, kernel.ProfilePi: 250_000,
	} {
		st := settings.New(s.pool, nil)
		tablehealth.DefineSettings(st, profile)
		got, err := st.Int(context.Background(), tablehealth.KeyLargeRows)
		if err != nil || got != want {
			t.Errorf("%s: storage.large_rows = %d, %v; want %d", profile, got, err, want)
		}
	}
}

func TestDismissedFindingReturnsWhenItGetsWorse(t *testing.T) {
	h := newHealthBase(t)
	severity := tablehealth.Advice
	setExtra(t, func(tablehealth.Snapshot) []tablehealth.Finding {
		return []tablehealth.Finding{{Kind: "healthtest.level", Severity: severity, Evidence: map[string]any{"n": 1}}}
	})
	path := url("bases", h.base.ID.String(), "tables", h.table.ID.String(), "health", "dismissals")
	level := func() *tablehealth.FindingView { return findingNamed(h.health(h.ada), "healthtest.level") }

	if f := level(); f == nil || f.Dismissed {
		t.Fatalf("before: %+v", f)
	}
	var after tablehealth.TableHealth
	h.ada.ok(http.MethodPost, path, tablehealth.DismissRequest{Kind: "healthtest.level"}, &after)
	if f := findingNamed(after, "healthtest.level"); f == nil || !f.Dismissed || f.DismissedAt == nil || f.DismissedBy == nil {
		t.Fatalf("after dismissing: %+v", f)
	}
	if f := level(); !f.Dismissed {
		t.Errorf("a dismissed finding shows again at once: %+v", f)
	}
	severity = tablehealth.Attention
	if f := level(); f.Dismissed {
		t.Errorf("a finding that got worse stays dismissed: %+v", f)
	}
	severity = tablehealth.Advice
	if f := level(); !f.Dismissed {
		t.Errorf("the dismissal was lost when the finding got worse and better again: %+v", f)
	}
	// The dismissal names who and when, and is audited.
	if n := h.s.count(`SELECT count(*) FROM deskdb.health_dismissals WHERE table_id = $1 AND kind = 'healthtest.level' AND dismissed_by = $2`,
		h.table.ID, userID(h.s, adminEmail)); n != 1 {
		t.Errorf("dismissals stored = %d", n)
	}
	// A kind that is not a finding of the table cannot be dismissed.
	h.ada.send(http.MethodPost, path, tablehealth.DismissRequest{Kind: "healthtest.nothing"}).wantStatus(http.StatusNotFound)
}

func TestApplyRunsTheSourcesActionForTheFindingOnly(t *testing.T) {
	h := newHealthBase(t)
	path := url("bases", h.base.ID.String(), "tables", h.table.ID.String(), "health", "actions")
	healthTest.Lock()
	healthTest.applied = nil
	healthTest.Unlock()

	h.ada.ok(http.MethodPost, path, tablehealth.ActionRequest{Kind: "healthtest.demo"}, nil)
	healthTest.Lock()
	applied := strings.Join(healthTest.applied, ",")
	healthTest.Unlock()
	if applied != "healthtest.demo "+h.table.ID.String() {
		t.Errorf("applied = %q", applied)
	}
	// What is no finding of the table, or has no action, is refused.
	h.ada.send(http.MethodPost, path, tablehealth.ActionRequest{Kind: "healthtest.nothing"}).wantStatus(http.StatusNotFound)
	h.ada.send(http.MethodPost, path, tablehealth.ActionRequest{Kind: "healthtest.demo", FieldIDs: []uuid.UUID{h.number.ID}}).wantStatus(http.StatusNotFound)
	h.ada.send(http.MethodPost, path, tablehealth.ActionRequest{Kind: "table.large"}).wantStatus(http.StatusNotFound)
}

func TestHiddenFieldsLeaveTheirFindingsOut(t *testing.T) {
	h := newHealthBase(t)
	secret := addField(h.ada, h.table.ID, "Salary", "number", nil)
	setExtra(t, func(s tablehealth.Snapshot) []tablehealth.Finding {
		return []tablehealth.Finding{{
			Kind: "healthtest.field", Severity: tablehealth.Advice, FieldIDs: []uuid.UUID{secret.ID},
			Evidence: map[string]any{"distinct": 3},
		}}
	})
	editor := h.s.member(h.ws.ID, "editor@example.org", "Edith", authz.RoleEditor)
	viewer := h.s.member(h.ws.ID, "viewer@example.org", "Victor", authz.RoleViewer)
	h.ada.ok(http.MethodPut, url("tables", h.table.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: secret.ID, Access: api.RoleFieldAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}}},
	}, nil)

	if f := findingNamed(h.health(h.ada), "healthtest.field"); f == nil || len(f.Fields) != 1 || f.Fields[0].Name != "Salary" {
		t.Errorf("the owner does not get the finding with the field's name: %+v", f)
	}
	for who, c := range map[string]*client{"editor": editor, "viewer": viewer} {
		got := h.health(c)
		if findingNamed(got, "healthtest.field") != nil {
			t.Errorf("%s gets a finding about a field they cannot see", who)
		}
		if findingNamed(got, "healthtest.demo") == nil {
			t.Errorf("%s does not get the findings about the table itself", who)
		}
		var base tablehealth.BaseHealth
		r := c.send(http.MethodGet, url("bases", h.base.ID.String(), "health"), nil)
		r.wantStatus(http.StatusOK)
		r.into(&base)
		if strings.Contains(string(r.body), secret.ID.String()) || strings.Contains(string(r.body), "Salary") {
			t.Errorf("%s: the base list names the hidden field: %s", who, r.body)
		}
		if len(base.Tables) != 2 {
			t.Errorf("%s sees %d tables", who, len(base.Tables))
		}
	}
	// Applying a finding about a hidden field is not possible either.
	editor.send(http.MethodPost, url("bases", h.base.ID.String(), "tables", h.table.ID.String(), "health", "actions"),
		tablehealth.ActionRequest{Kind: "healthtest.field", FieldIDs: []uuid.UUID{secret.ID}}).refused(http.StatusForbidden, "hidden from your role")
}

func TestHiddenTablesAreNotListed(t *testing.T) {
	h := newHealthBase(t)
	vault := createTable(h.ada, h.base.ID, "Vault")
	viewer := h.s.member(h.ws.ID, "viewer@example.org", "Victor", authz.RoleViewer)
	h.ada.ok(http.MethodPut, url("tables", vault.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}, Fields: []api.FieldAccessRule{},
	}, nil)
	var base tablehealth.BaseHealth
	viewer.ok(http.MethodGet, url("bases", h.base.ID.String(), "health"), nil, &base)
	for _, tbl := range base.Tables {
		if tbl.TableID == vault.ID || tbl.Name == "Vault" {
			t.Errorf("the viewer sees the hidden table: %+v", tbl)
		}
	}
	if len(base.Tables) != 2 {
		t.Errorf("the viewer sees %d tables, want the 2 that are not hidden", len(base.Tables))
	}
	viewer.send(http.MethodGet, url("bases", h.base.ID.String(), "tables", vault.ID.String(), "health"), nil).wantStatus(http.StatusNotFound)
}

func TestTokenOutsideItsBaseGetsNothing(t *testing.T) {
	h := newHealthBase(t)
	other := createBase(h.ada, h.ws.ID, "Other")
	created := createGrantToken(h.ada, "bot", api.TokenGrant{WorkspaceID: h.ws.ID, BaseIDs: []uuid.UUID{other.ID}, Capabilities: []string{"read", "schema"}})
	bot := h.s.withToken(created.Secret)
	bot.send(http.MethodGet, url("bases", h.base.ID.String(), "health"), nil).wantStatus(http.StatusNotFound)
	bot.send(http.MethodGet, url("bases", h.base.ID.String(), "tables", h.table.ID.String(), "health"), nil).wantStatus(http.StatusNotFound)
	bot.send(http.MethodPost, url("bases", h.base.ID.String(), "tables", h.table.ID.String(), "health", "dismissals"),
		tablehealth.DismissRequest{Kind: "healthtest.demo"}).wantStatus(http.StatusNotFound)
	var own tablehealth.BaseHealth
	bot.ok(http.MethodGet, url("bases", other.ID.String(), "health"), nil, &own)
	if len(own.Tables) != 1 {
		t.Errorf("the token sees %d tables of its own base, want its 1 (the default table)", len(own.Tables))
	}
	// A token with read only may look but not dismiss.
	reader := h.s.withToken(createGrantToken(h.ada, "reader", api.TokenGrant{WorkspaceID: h.ws.ID, Capabilities: []string{"read"}}).Secret)
	reader.ok(http.MethodGet, url("bases", h.base.ID.String(), "health"), nil, nil)
	reader.send(http.MethodPost, url("bases", h.base.ID.String(), "tables", h.table.ID.String(), "health", "dismissals"),
		tablehealth.DismissRequest{Kind: "healthtest.demo"}).wantStatus(http.StatusForbidden)
}

func TestHeavyJobsShowWithProgressAndCancel(t *testing.T) {
	h := newHealthBase(t)
	var id uuid.UUID
	if err := h.s.pool.QueryRow(context.Background(), `
		INSERT INTO deskdb.heavy_jobs (kind, base_id, table_id, state, done, total, phase, started_at)
		VALUES ('index.build', $1, $2, 'running', 40, 100, 'building', now()) RETURNING id`, h.base.ID, h.table.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	got := h.health(h.ada)
	if len(got.Jobs) != 1 || got.Jobs[0].Done != 40 || got.Jobs[0].Total != 100 || got.Jobs[0].Phase != "building" {
		t.Fatalf("jobs = %+v", got.Jobs)
	}
	var base tablehealth.BaseHealth
	h.ada.ok(http.MethodGet, url("bases", h.base.ID.String(), "health"), nil, &base)
	withJob := 0
	for _, tbl := range base.Tables {
		if tbl.TableID == h.table.ID && len(tbl.Jobs) == 1 {
			withJob++
		}
	}
	if withJob != 1 {
		t.Errorf("base list jobs = %+v", base.Tables)
	}
	viewer := h.s.member(h.ws.ID, "viewer@example.org", "Victor", authz.RoleViewer)
	cancel := url("bases", h.base.ID.String(), "health", "jobs", id.String(), "cancel")
	viewer.send(http.MethodPost, cancel, nil).wantStatus(http.StatusForbidden)
	h.ada.send(http.MethodPost, cancel, nil).wantStatus(http.StatusNoContent)
	if n := h.s.count(`SELECT count(*) FROM deskdb.heavy_jobs WHERE id = $1 AND cancel_requested`, id); n != 1 {
		t.Errorf("the cancel was not recorded")
	}
	if n := h.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'table.health.job_cancel' AND details->>'jobId' = $1`, id.String()); n != 1 {
		t.Errorf("audit events = %d", n)
	}
	// A job of another base is not found through this one.
	other := createBase(h.ada, h.ws.ID, "Other")
	h.ada.send(http.MethodPost, url("bases", other.ID.String(), "health", "jobs", id.String(), "cancel"), nil).wantStatus(http.StatusNotFound)
}

func TestAdminTableHealthList(t *testing.T) {
	h := newHealthBase(t)
	h.fill(2000)
	ctx := context.Background()
	h.exec(fmt.Sprintf(`DELETE FROM %s WHERE "%s" <= 1500`, h.rel(), h.numCol))
	small := createTable(h.ada, h.base.ID, "Small")
	_ = small
	waitStats(t, func() bool {
		snap, err := h.svc().Snapshot(ctx, h.table.ID)
		if err != nil {
			t.Fatal(err)
		}
		return snap.DeadRatio > 0.5
	})
	var id uuid.UUID
	if err := h.s.pool.QueryRow(ctx, `
		INSERT INTO deskdb.heavy_jobs (kind, base_id, table_id, state) VALUES ('index.build', $1, $2, 'queued') RETURNING id`,
		h.base.ID, h.table.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}

	var list tablehealth.AdminOverview
	h.ada.ok(http.MethodGet, "/api/v1/admin/table-health", nil, &list)
	if list.Tables != 3 || len(list.Largest) != 3 || list.Largest[0].Name != "Orders" || list.Largest[0].BaseName != "Shop" {
		t.Errorf("overview: %d tables, largest %+v", list.Tables, list.Largest)
	}
	if len(list.Attention) != 1 || list.Attention[0].Name != "Orders" {
		t.Errorf("attention = %+v", list.Attention)
	}
	if len(list.Jobs) != 1 || list.Jobs[0].ID != id {
		t.Errorf("jobs = %+v", list.Jobs)
	}
	member := h.s.member(h.ws.ID, "ed@example.org", "Ed", authz.RoleOwner)
	member.send(http.MethodGet, "/api/v1/admin/table-health", nil).wantStatus(http.StatusNotFound)
	member.send(http.MethodPost, "/api/v1/admin/table-health/jobs/"+id.String()+"/cancel", nil).wantStatus(http.StatusNotFound)

	h.ada.send(http.MethodPost, "/api/v1/admin/table-health/jobs/"+id.String()+"/cancel", nil).wantStatus(http.StatusNoContent)
	if n := h.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'admin.heavy_job_cancel' AND object_id = $1`, id.String()); n != 1 {
		t.Errorf("admin audit events = %d", n)
	}

	// The scorecard line counts the same table once a sample ran, and not
	// after the finding was dismissed.
	if _, err := h.svc().RunSample(ctx); err != nil {
		t.Fatal(err)
	}
	row := func() (string, string) {
		var card admin.ScorecardReport
		h.ada.ok(http.MethodGet, adminURL("scorecard"), nil, &card)
		got := scorecardRow(card, "table_health")
		return string(got.Status), got.Code
	}
	if status, code := row(); status != "warning" || code != "attention" {
		t.Errorf("scorecard row = %s/%s, want warning/attention", status, code)
	}
	h.ada.ok(http.MethodPost, url("bases", h.base.ID.String(), "tables", h.table.ID.String(), "health", "dismissals"), tablehealth.DismissRequest{Kind: "table.bloat"}, nil)
	if status, code := row(); status != "pass" || code != "ok" {
		t.Errorf("scorecard row after dismissal = %s/%s, want pass/ok", status, code)
	}
}

func TestDailySampleKeepsOneRowPerTableAndDayFor400Days(t *testing.T) {
	h := newHealthBase(t)
	ctx := context.Background()
	h.fill(100)
	for range 2 {
		if _, err := h.svc().RunSample(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := h.s.count(`SELECT count(*) FROM deskdb.table_stats WHERE table_id = $1`, h.table.ID); n != 1 {
		t.Errorf("rows after two runs on one day = %d, want 1", n)
	}
	h.exec(`INSERT INTO deskdb.table_stats (table_id, day) VALUES ($1, current_date - 401), ($1, current_date - 399)`, h.table.ID)
	if _, err := h.svc().RunSample(ctx); err != nil {
		t.Fatal(err)
	}
	if n := h.s.count(`SELECT count(*) FROM deskdb.table_stats WHERE table_id = $1 AND day = current_date - 401`, h.table.ID); n != 0 {
		t.Errorf("a sample older than 400 days is kept")
	}
	if n := h.s.count(`SELECT count(*) FROM deskdb.table_stats WHERE table_id = $1 AND day = current_date - 399`, h.table.ID); n != 1 {
		t.Errorf("a sample younger than 400 days was removed")
	}
	if n := h.s.count(`SELECT count(*) FROM deskdb.table_stats WHERE table_id = $1 AND findings <> '[]'::jsonb`, h.table.ID); n < 1 {
		t.Errorf("the sample holds no findings (the test source reports one for every table)")
	}
	// The job is registered with its schedule.
	if n := h.s.count(`SELECT count(*) FROM deskdb.job_schedules WHERE name = 'tablehealth-sample-daily'`); n != 1 {
		t.Errorf("schedules = %d", n)
	}
}

func TestDailySampleOf500TablesStaysInItsBounds(t *testing.T) {
	if testing.Short() {
		t.Skip("creates 500 tables")
	}
	h := newHealthBase(t)
	ctx := context.Background()
	h.ddl(fmt.Sprintf(`
		DO $$
		DECLARE i int;
		BEGIN
		  FOR i IN 1..498 LOOP
		    EXECUTE format('CREATE TABLE "%[1]s".%%I (id uuid PRIMARY KEY DEFAULT uuidv7(), name text)', 'bulk_' || i);
		    EXECUTE format('INSERT INTO "%[1]s".%%I (name) SELECT ''row'' || g FROM generate_series(1, 20) g', 'bulk_' || i);
		  END LOOP;
		END $$`, h.schema))
	h.exec(`INSERT INTO deskdb.tables (id, base_id, physical_name, name, ordinal)
		SELECT uuidv7(), $1, 'bulk_' || i, 'Bulk ' || i, 100 + i FROM generate_series(1, 498) i`, h.base.ID)
	if n := h.s.count(`SELECT count(*) FROM deskdb.tables WHERE base_id = $1`, h.base.ID); n != 500 {
		t.Fatalf("tables = %d", n)
	}

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	n, err := h.svc().RunSample(ctx)
	took := time.Since(start)
	runtime.ReadMemStats(&after)
	if err != nil || n != 500 {
		t.Fatalf("sampled %d tables: %v", n, err)
	}
	if took > 5*time.Second {
		t.Errorf("sampling 500 tables took %v", took)
	}
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 64<<20 {
		t.Errorf("sampling 500 tables allocated %d MB", alloc>>20)
	}
	t.Logf("500 tables sampled in %v, %d MB allocated", took, (after.TotalAlloc-before.TotalAlloc)>>20)
	if rows := h.s.count(`SELECT count(*) FROM deskdb.table_stats`); rows != 500 {
		t.Errorf("sample rows = %d, want one per table", rows)
	}
	// The statistics come from one catalogue query, not one per table.
	var base tablehealth.BaseHealth
	start = time.Now()
	h.ada.ok(http.MethodGet, url("bases", h.base.ID.String(), "health"), nil, &base)
	if len(base.Tables) != 500 {
		t.Errorf("the base list has %d tables", len(base.Tables))
	}
	t.Logf("base list of 500 tables in %v", time.Since(start))
}

func TestTableHealthNeverReadsValues(t *testing.T) {
	h := newHealthBase(t)
	// A recognisable value in a text field reaches no part of the output.
	notes := addField(h.ada, h.table.ID, "Remarks", "text", nil)
	col := h.column(notes.ID)
	h.exec(fmt.Sprintf(`INSERT INTO %s ("%s", "%s") SELECT 'alpha' || (g %% 5), 'ZEBRA-SECRET-' || (g %% 7) FROM generate_series(1, 700) g`, h.rel(), h.nameCl, col))
	h.exec(`ANALYZE ` + h.rel())
	r := h.ada.send(http.MethodGet, url("bases", h.base.ID.String(), "health"), nil)
	r.wantStatus(http.StatusOK)
	r2 := h.ada.send(http.MethodGet, "/api/v1/admin/table-health", nil)
	r2.wantStatus(http.StatusOK)
	for _, body := range []string{string(r.body), string(r2.body)} {
		if strings.Contains(body, "ZEBRA") || strings.Contains(body, "alpha") {
			t.Errorf("a cell value is in the output: %s", body)
		}
	}
	// PostgreSQL does hold the values in its statistics: they are just never read.
	if n := h.s.count(`SELECT count(*) FROM pg_stats WHERE schemaname = $1 AND tablename = $2 AND most_common_vals::text LIKE '%ZEBRA%'`, h.schema, h.phys); n < 1 {
		t.Skip("PostgreSQL gathered no most common values, nothing to leak")
	}
}
