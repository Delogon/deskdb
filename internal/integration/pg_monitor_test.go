//go:build integration

package integration

// PC07: the connection budget, what the check writes down for the scorecard,
// the metrics and the app databases in table health.

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/pgconn"
)

func TestConnectionLimitsFitTheServer(t *testing.T) {
	d := startAppDBs(t, nil)
	var maxConns int
	if err := d.pool.QueryRow(context.Background(), `SELECT current_setting('max_connections')::int`).Scan(&maxConns); err != nil {
		t.Fatal(err)
	}
	if maxConns < 250 || maxConns > 320 {
		t.Skipf("the numbers of this test need max_connections near 300, have %d", maxConns)
	}
	d.set(pgconn.KeyAppConnectionLimit, 100)
	first := d.create(api.AppDatabaseCreate{}).Database
	d.create(api.AppDatabaseCreate{})
	full := d.c.send(http.MethodPost, adminURL("app-databases"), api.AppDatabaseCreate{Name: "three"})
	full.refused(http.StatusConflict, "200 are given out")
	if !strings.Contains(string(full.body), "max_connections is") {
		t.Fatalf("no numbers: %s", full.body)
	}

	// Raising a limit is checked the same way; lowering is not.
	d.set(pgconn.KeyAppConnectionLimit, 10)
	third := d.create(api.AppDatabaseCreate{}).Database
	hundred, five := 100, 5
	d.c.send(http.MethodPatch, adminURL("app-databases", third.ID.String()), api.AppDatabaseUpdate{ConnectionLimit: &hundred}).
		refused(http.StatusConflict, "max_connections")
	d.patch(third, api.AppDatabaseUpdate{ConnectionLimit: &five})

	// One that is switched off leaves its places; taking them back is checked.
	d.post(first, "disable", nil)
	d.mustWork(first.ID)
	d.set(pgconn.KeyAppConnectionLimit, 100)
	d.create(api.AppDatabaseCreate{})
	d.c.send(http.MethodPost, adminURL("app-databases", first.ID.String(), "restore"), nil).refused(http.StatusConflict, "max_connections")
}

func TestMonitoringOfOutsideLogins(t *testing.T) {
	f := startAppDBs(t, nil)
	ctx := context.Background()
	made := f.create(api.AppDatabaseCreate{Name: "shop", SizeLimitBytes: 1 << 30}).Database
	f.maintain()

	// Without the grant the rules of pg_hba.conf are not checked.
	f.check()
	st, found, err := pgconn.ReadHBAState(ctx, f.pool)
	if err != nil || !found || st.Readable {
		t.Fatalf("without the grant: %+v %v %v", st, found, err)
	}
	// With it they are: the test server takes passwords without TLS.
	f.exec(f.admin, pgconn.HBAGrantSQL(st.Role))
	f.check()
	if st, _, err = pgconn.ReadHBAState(ctx, f.pool); err != nil || !st.Readable {
		t.Fatalf("with the grant: %+v %v", st, err)
	}

	// What the check found about the logins.
	got, found, err := pgconn.ReadCheckState(ctx, f.pool)
	if err != nil || !found || got.At.IsZero() {
		t.Fatalf("check state: %+v %v %v", got, found, err)
	}

	// An open session is seen and counted.
	conn := f.session(made)
	defer func() { _ = conn.Close(ctx) }()
	f.check()
	var seen bool
	if err := f.pool.QueryRow(ctx, `SELECT last_seen_at IS NOT NULL FROM deskdb.pg_logins WHERE role_name = $1`, made.Role).Scan(&seen); err != nil || !seen {
		t.Fatalf("last seen: %v %v", seen, err)
	}
	values := map[string]float64{}
	families, err := f.server.Metrics.Registry().Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, fam := range families {
		for _, m := range fam.GetMetric() {
			for _, label := range m.GetLabel() {
				values[fam.GetName()+"/"+label.GetValue()] = m.GetGauge().GetValue()
			}
		}
	}
	if values["deskdb_pg_connections_open/app"] != 1 || values["deskdb_pg_connections_open/read"] != 0 || values["deskdb_app_database_bytes/shop"] <= 0 {
		t.Fatalf("metrics: %v", values)
	}

	// Table health lists the database with its size, and nothing of its contents.
	if _, err := conn.Exec(ctx, "CREATE TABLE secret_table (n int)"); err != nil {
		t.Fatal(err)
	}
	res := f.c.send(http.MethodGet, adminURL("table-health"), nil)
	if res.status != http.StatusOK || !strings.Contains(string(res.body), `"database":"app_shop"`) || strings.Contains(string(res.body), "secret_table") {
		t.Fatalf("table health: %d %s", res.status, res.body)
	}
}
