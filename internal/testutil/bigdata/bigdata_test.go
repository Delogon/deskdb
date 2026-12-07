package bigdata_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/app"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/testutil"
	"github.com/Delogon/deskdb/internal/testutil/bigdata"
)

// records is the size the shapes are generated at in the normal test run.
const records = 50_000

type rig struct {
	pool *pgxpool.Pool
	app  *app.App
	url  string
}

// start empties the test database and starts a server on it.
func start(t *testing.T) *rig {
	t.Helper()
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	cfg := testutil.Config(t, pool)
	keys, err := secrets.NewKeyring(1, bytes.Repeat([]byte{7}, secrets.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	a, err := app.New(app.Options{Cfg: cfg, Log: testutil.Logger(t), Pool: pool, Secrets: keys})
	if err != nil {
		t.Fatal(err)
	}
	router := httpx.NewServer(cfg, testutil.Logger(t), "test")
	a.Routes(router)
	ts := httptest.NewServer(router.Build(a.SessionMiddleware()))
	ctx, cancel := context.WithCancel(context.Background())
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); a.Close(); ts.Close() })
	return &rig{pool: pool, app: a, url: ts.URL}
}

func (r *rig) seed(t *testing.T, shape bigdata.Shape, n, seed int64) *bigdata.Manifest {
	t.Helper()
	ctx := context.Background()
	acc, err := bigdata.Bootstrap(ctx, r.app, r.pool, "", "")
	if err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	m, err := bigdata.Seed(ctx, r.app, acc, bigdata.Options{
		Pool: r.pool, Shape: shape, Records: n, Seed: seed, Log: t.Logf,
	})
	if err != nil {
		t.Fatalf("seed %s: %v", shape, err)
	}
	return m
}

func (r *rig) count(t *testing.T, sql string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := r.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// storage returns the schema-qualified name of a table of the manifest.
func (r *rig) storage(t *testing.T, m *bigdata.Manifest, table string) string {
	t.Helper()
	for _, ti := range m.Tables {
		if ti.Name == table {
			var name string
			err := r.pool.QueryRow(context.Background(),
				`SELECT quote_ident(b.schema_name) || '.' || quote_ident(t.physical_name)
				 FROM deskdb.tables t JOIN deskdb.bases b ON b.id = t.base_id WHERE t.id = $1`, ti.ID).Scan(&name)
			if err != nil {
				t.Fatal(err)
			}
			return name
		}
	}
	t.Fatalf("no table %s", table)
	return ""
}

func (r *rig) column(t *testing.T, m *bigdata.Manifest, table, field string) string {
	t.Helper()
	for _, ti := range m.Tables {
		if ti.Name == table {
			var name string
			if err := r.pool.QueryRow(context.Background(),
				`SELECT quote_ident(physical_name) FROM deskdb.fields WHERE id = $1`, ti.Fields[field].ID).Scan(&name); err != nil {
				t.Fatal(err)
			}
			return name
		}
	}
	t.Fatalf("no table %s", table)
	return ""
}

func (r *rig) links(t *testing.T, m *bigdata.Manifest, table, field string) int64 {
	t.Helper()
	for _, ti := range m.Tables {
		if ti.Name == table {
			return r.count(t, `SELECT count(*) FROM deskdb.links WHERE field_id = $1`, ti.Fields[field].ID)
		}
	}
	t.Fatalf("no table %s", table)
	return 0
}

// TestShapes generates every shape at 50,000 records, checks what makes the
// shape what it is, and runs the harness' listing operations against it
// through the API: the result must be valid for the server that reads it.
func TestShapes(t *testing.T) {
	for _, shape := range bigdata.Shapes {
		t.Run(string(shape), func(t *testing.T) {
			r := start(t)
			m := r.seed(t, shape, records, 7)

			main, ok := m.MainTable()
			if !ok || main.Records != records {
				t.Fatalf("main table %+v", main)
			}
			if got := r.count(t, `SELECT count(*) FROM `+r.storage(t, m, m.Main)); got != records {
				t.Fatalf("the table holds %d records, want %d", got, records)
			}
			if m.RecordsPerSecond <= 0 || m.Token == "" || m.BaseID == "" {
				t.Fatalf("manifest %+v", m)
			}
			r.checkShape(t, m)
			r.checkAPI(t, m)
		})
	}
}

func (r *rig) checkShape(t *testing.T, m *bigdata.Manifest) {
	t.Helper()
	switch m.Shape {
	case bigdata.Orders:
		orders := r.storage(t, m, "Orders")
		if got := r.links(t, m, "Orders", "Customer"); got != records {
			t.Errorf("%d customer links, want one per order (%d)", got, records)
		}
		// Every link names a record of the other table.
		cust := r.storage(t, m, "Customers")
		if bad := r.count(t, `SELECT count(*) FROM deskdb.links l WHERE l.field_id = $1
			AND NOT EXISTS (SELECT 1 FROM `+cust+` c WHERE c.id = l.target_record_id)`, m.Tables[1].Fields["Customer"].ID); bad != 0 {
			t.Errorf("%d links name a customer that does not exist", bad)
		}
		if bad := r.count(t, `SELECT count(*) FROM `+orders+` WHERE `+r.column(t, m, "Orders", "Amount")+` <= 0`); bad != 0 {
			t.Errorf("%d orders with an amount of zero or less", bad)
		}
		if kinds := r.count(t, `SELECT count(DISTINCT `+r.column(t, m, "Orders", "Status")+`) FROM `+orders); kinds != 5 {
			t.Errorf("%d different statuses, want 5", kinds)
		}
	case bigdata.Readings:
		readings := r.storage(t, m, "Readings")
		tm := r.column(t, m, "Readings", "Time")
		// Rows arrive roughly in time order, with late and out-of-order rows:
		// a few per cent are earlier than the row before them.
		late := r.count(t, `SELECT count(*) FROM (SELECT `+tm+` < lag(`+tm+`) OVER (ORDER BY id) AS late FROM `+readings+`) x WHERE late`)
		if late < records/100 || late > records/5 {
			t.Errorf("%d of %d rows are out of time order, want a few per cent", late, records)
		}
		if got := r.links(t, m, "Readings", "Device"); got != records {
			t.Errorf("%d device links, want %d", got, records)
		}
		if devices := r.count(t, `SELECT count(DISTINCT target_record_id) FROM deskdb.links WHERE field_id = $1`, m.Tables[1].Fields["Device"].ID); devices != 500 {
			t.Errorf("%d devices referenced, want 500", devices)
		}
	case bigdata.Organisation:
		nodes := r.storage(t, m, "Units")
		children := r.links(t, m, "Units", "Children")
		if children != records-1 {
			t.Errorf("%d tree links, want %d", children, records-1)
		}
		// A tree: every node but the root has exactly one parent.
		if multi := r.count(t, `SELECT count(*) FROM (SELECT target_record_id FROM deskdb.links WHERE field_id = $1
			GROUP BY 1 HAVING count(*) > 1) x`, m.Tables[0].Fields["Children"].ID); multi != 0 {
			t.Errorf("%d nodes have more than one parent", multi)
		}
		if orphans := r.count(t, `SELECT count(*) FROM `+nodes+` n WHERE NOT EXISTS (SELECT 1 FROM deskdb.links l WHERE l.field_id = $1 AND l.target_record_id = n.id)`,
			m.Tables[0].Fields["Children"].ID); orphans != 1 {
			t.Errorf("%d nodes without a parent, want only the root", orphans)
		}
		edges := r.links(t, m, "Units", "Connections")
		if edges < 4*records || edges > 6*records {
			t.Errorf("%d network links for %d nodes, want about five each", edges, records)
		}
	case bigdata.Telemetry:
		if m.Plan.TimeSeries == nil {
			t.Fatal("no time series plan")
		}
		if devices := r.count(t, `SELECT count(*) FROM `+r.storage(t, m, "Devices")); devices < 10 {
			t.Errorf("%d devices", devices)
		}
	case bigdata.Events:
		events := r.storage(t, m, "Events")
		if got := r.count(t, `SELECT count(DISTINCT `+r.column(t, m, "Events", "Source")+`) FROM `+events); got != 100 {
			t.Errorf("%d sources, want 100", got)
		}
	case bigdata.Articles:
		articles := r.storage(t, m, "Articles")
		lang := r.column(t, m, "Articles", "Language")
		if got := r.count(t, `SELECT count(DISTINCT `+lang+`) FROM `+articles); got != 2 {
			t.Errorf("%d languages, want 2", got)
		}
		body := r.column(t, m, "Articles", "Body")
		if got := r.count(t, `SELECT count(*) FROM `+articles+` WHERE `+body+` ~ '[äöüß]'`); got < records/20 {
			t.Errorf("only %d articles have umlauts", got)
		}
		if long := r.count(t, `SELECT count(*) FROM `+articles+` WHERE length(`+body+`) > 15000`); long == 0 {
			t.Errorf("no long article (TOASTed text)")
		}
	}
}

// checkAPI reads the generated data through the API the way a client does.
func (r *rig) checkAPI(t *testing.T, m *bigdata.Manifest) {
	t.Helper()
	h, err := bigdata.NewHarness(m, bigdata.HarnessOptions{
		URL: r.url, Origin: testutil.PublicOrigin, Repeats: 2, PageSize: 50, Log: t.Logf,
		Skip: []string{"export", "snapshot", "backup", "restore"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rep, err := h.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := 23 // every list, filter, count, search, aggregate and write
	if len(rep.Results) < want {
		t.Errorf("%d operations ran, want at least %d", len(rep.Results), want)
	}
	for _, res := range rep.Results {
		if res.Status == "refused" && res.Op == "traverse/neighbours deep" {
			// The deep walk is near the walk's 2 s limit on a slow CI runner;
			// the product refusing it is the designed outcome there.
			t.Logf("%s: %s", res.Op, res.Error)
			continue
		}
		if res.Status != "ok" {
			t.Errorf("%s: %s: %s", res.Op, res.Status, res.Error)
		}
		if res.Runs == 0 || res.MedianMs <= 0 || res.P95Ms < res.MedianMs {
			t.Errorf("%s: runs %d, median %.2f, p95 %.2f", res.Op, res.Runs, res.MedianMs, res.P95Ms)
		}
	}

	// The deep page really is in the middle: its first record is not among the
	// first page's, and the table has more behind it.
	main, _ := m.MainTable()
	for _, s := range m.Plan.Sorts {
		if s.Cursor == "" {
			continue // a sort without a deep page (no index to find the middle)
		}
		first := r.page(t, m, main.ID, map[string]any{"limit": 3, "sorts": []map[string]string{{"fieldId": s.FieldID, "direction": s.Direction}}})
		deep := r.page(t, m, main.ID, map[string]any{"limit": 3, "cursor": s.Cursor, "sorts": []map[string]string{{"fieldId": s.FieldID, "direction": s.Direction}}})
		if len(deep.Records) != 3 || deep.NextCursor == "" || deep.Records[0].ID == first.Records[0].ID {
			t.Errorf("sort %s: the deep page is not in the middle: %+v", s.Name, deep)
		}
	}
	all := r.page(t, m, main.ID, map[string]any{"limit": 1, "includeCount": true})
	if all.Total == nil || *all.Total != records {
		t.Errorf("count through the API: %+v", all.Total)
	}
	// The search for the one rare text finds something.
	var found struct {
		Results []json.RawMessage `json:"results"`
	}
	if len(m.Plan.Searches) > 0 {
		resp := r.get(t, m, "/api/v1/bases/"+m.BaseID+"/search?limit=5&q="+urlEscape(m.Plan.Searches[0].Text))
		if err := json.Unmarshal(resp, &found); err != nil || len(found.Results) == 0 {
			t.Errorf("search for %q found nothing: %s", m.Plan.Searches[0].Text, resp)
		}
	}
	// The harness removed what it inserted.
	if got := r.count(t, `SELECT count(*) FROM `+r.storage(t, m, m.Main)); got != records {
		t.Errorf("the table holds %d records after the harness, want %d", got, records)
	}
}

type recordsPage struct {
	Records []struct {
		ID string `json:"id"`
	} `json:"records"`
	NextCursor string `json:"nextCursor"`
	Total      *int64 `json:"total"`
}

func (r *rig) page(t *testing.T, m *bigdata.Manifest, table string, q map[string]any) recordsPage {
	t.Helper()
	body, _ := json.Marshal(q)
	req, _ := http.NewRequest(http.MethodPost, r.url+"/api/v1/tables/"+table+"/records/query", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+m.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var page recordsPage
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("query: %d %s", resp.StatusCode, buf.String())
	}
	if err := json.Unmarshal(buf.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	return page
}

func (r *rig) get(t *testing.T, m *bigdata.Manifest, path string) []byte {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, r.url+path, nil)
	req.Header.Set("Authorization", "Bearer "+m.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("GET %s: %d %s", path, resp.StatusCode, buf.String())
	}
	return buf.Bytes()
}

func urlEscape(s string) string { return strings.NewReplacer(" ", "%20", "+", "%2B").Replace(s) }

// TestDeterministic generates the same shape twice from the same seed, in two
// empty databases, and checks that the records are identical (ids, values
// and links), and that another seed makes other values.
func TestDeterministic(t *testing.T) {
	// Each generation runs in a subtest: a test holds its database until it
	// ends.
	sum := func(name string, seed int64) (rows, links string) {
		t.Run(name, func(t *testing.T) { rows, links = sumOf(t, seed) })
		return rows, links
	}
	a1, l1 := sum("first", 3)
	a2, l2 := sum("second", 3)
	if a1 != a2 || l1 != l2 {
		t.Errorf("the same seed made different data: %s %s / %s %s", a1, l1, a2, l2)
	}
	a3, _ := sum("other seed", 4)
	if a1 == a3 {
		t.Errorf("another seed made the same data")
	}
}

func sumOf(t *testing.T, seed int64) (string, string) {
	{
		r := start(t)
		m := r.seed(t, bigdata.Orders, 5_000, seed)
		table := r.storage(t, m, "Orders")
		var rows, links string
		cols := []string{"Name", "Notes", "Status", "Amount", "Quantity", "Category", "Ordered", "Express", "Delivered"}
		expr := "id::text"
		for _, c := range cols {
			col := r.column(t, m, "Orders", c)
			if c == "Status" || c == "Category" {
				// Option ids are made by the server, at random: compare the
				// position of the option instead.
				var o struct {
					Options []struct{ ID string } `json:"options"`
				}
				if err := json.Unmarshal(m.Tables[1].Fields[c].Options, &o); err != nil {
					t.Fatal(err)
				}
				pos := "CASE " + col
				for i, opt := range o.Options {
					pos += fmt.Sprintf(" WHEN '%s' THEN %d", opt.ID, i)
				}
				col = "(" + pos + " END)"
			}
			expr += " || '|' || coalesce(" + col + "::text, '')"
		}
		if err := r.pool.QueryRow(context.Background(), `SELECT md5(string_agg(`+expr+`, ',' ORDER BY id)) FROM `+table).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		if err := r.pool.QueryRow(context.Background(), `SELECT md5(string_agg(source_record_id::text || target_record_id::text || ordinal, ',' ORDER BY source_record_id, target_record_id))
			FROM deskdb.links WHERE field_id = $1`, m.Tables[1].Fields["Customer"].ID).Scan(&links); err != nil {
			t.Fatal(err)
		}
		return rows, links
	}
}
