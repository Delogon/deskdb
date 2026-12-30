package admin

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/pgconn"
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/settings"
)

func TestPgEndpointDecision(t *testing.T) {
	ok := endpointFacts{Listen: "*", SSL: true, MinTLS: "TLSv1.3", Checked: true,
		HBA: pgconn.HBAState{Readable: true, Role: "deskdb_owner"}}
	for _, tc := range []struct {
		change func(*endpointFacts)
		status scorecard.Status
		code   string
	}{
		{func(*endpointFacts) {}, scorecard.StatusPass, "ok"},
		{func(f *endpointFacts) { f.Listen, f.SSL = "", false }, scorecard.StatusPass, "no_network"},
		{func(f *endpointFacts) { f.SSL = false }, scorecard.StatusFailing, "no_tls"},
		{func(f *endpointFacts) { f.MinTLS = "TLSv1.2" }, scorecard.StatusFailing, "tls_version"},
		{func(f *endpointFacts) { f.HBA.Problems = []string{"line 3 accepts logins without TLS"} }, scorecard.StatusFailing, "rules"},
		{func(f *endpointFacts) { f.Checked = false }, scorecard.StatusSkipped, "not_run"},
		{func(f *endpointFacts) { f.HBA.Readable = false }, scorecard.StatusSkipped, "not_checked"},
	} {
		f := ok
		tc.change(&f)
		got, err := decidePgEndpoint(f)
		if err != nil || got.Status != tc.status || got.Code != tc.code {
			t.Errorf("got %s/%s (%s), want %s/%s", got.Status, got.Code, got.Detail, tc.status, tc.code)
		}
		if de, found := germanFinding("pg_endpoint/" + got.Code); !found || strings.Contains(de(got.Args), "%!") {
			t.Errorf("no German sentence for %s", got.Code)
		}
		if tc.code == "not_checked" && !strings.Contains(got.Detail, `GRANT SELECT ON pg_catalog.pg_hba_file_rules TO "deskdb_owner"`) {
			t.Errorf("the grant is not named: %s", got.Detail)
		}
	}
}

func TestPgConnRows(t *testing.T) {
	c := newCard(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := c.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	state := func(key string, v any) {
		t.Helper()
		if err := settings.WriteState(ctx, c.Pool, key, v); err != nil {
			t.Fatal(err)
		}
	}

	// Nothing to check.
	c.Want("pg_endpoint", scorecard.StatusSkipped, "off")
	c.Want("pg_login_rights", scorecard.StatusSkipped, "off")
	c.Want("pg_appdb_size", scorecard.StatusSkipped, "none")
	c.Want("pg_unused", scorecard.StatusSkipped, "none")
	state(pgconn.KeyEnabled, true)
	c.Want("pg_login_rights", scorecard.StatusSkipped, "none")

	exec(`INSERT INTO deskdb.pg_logins (id, kind, role_name, database_name, conn_limit, state)
		VALUES (gen_random_uuid(), 'app', 'deskdb_a_aaaaaaaaaaaa', 'app_shop', 10, 'active')`)
	exec(`INSERT INTO deskdb.app_databases (id, slug, login_id, note, size_limit_bytes, size_bytes, measured_at)
		SELECT gen_random_uuid(), 'shop', id, '', 10485760, 1048576, now() FROM deskdb.pg_logins`)

	// The test server has no TLS.
	c.Want("pg_endpoint", scorecard.StatusFailing, "no_tls")

	c.Want("pg_login_rights", scorecard.StatusWarning, "stale")
	state("pgconn.state.check", pgconn.CheckState{At: time.Now()})
	c.Want("pg_login_rights", scorecard.StatusPass, "ok")
	state("pgconn.state.check", pgconn.CheckState{At: time.Now(), Findings: 1, Text: "x has more"})
	c.Want("pg_login_rights", scorecard.StatusWarning, "shut")
	state("pgconn.state.check", pgconn.CheckState{At: time.Now(), Findings: 1, Text: "x has more", Open: []string{"x"}})
	c.Want("pg_login_rights", scorecard.StatusFailing, "open")

	c.Want("pg_appdb_size", scorecard.StatusPass, "ok")
	exec(`UPDATE deskdb.app_databases SET size_bytes = 11000000`)
	c.Want("pg_appdb_size", scorecard.StatusWarning, "over")
	exec(`UPDATE deskdb.app_databases SET size_bytes = 20000000, read_only_reason = 'size'`)
	if got := c.Run("pg_appdb_size"); got.Status != scorecard.StatusFailing || !strings.Contains(got.Detail, "app_shop") {
		t.Fatalf("%+v", got)
	}
	exec(`UPDATE deskdb.app_databases SET size_bytes = 1, read_only_reason = 'disk'`)
	c.Want("pg_appdb_size", scorecard.StatusWarning, "disk")
	exec(`UPDATE deskdb.app_databases SET read_only_reason = '', measured_at = now() - interval '1 hour'`)
	c.Want("pg_appdb_size", scorecard.StatusWarning, "stale")

	c.Want("pg_unused", scorecard.StatusPass, "ok") // new, never seen
	exec(`UPDATE deskdb.pg_logins SET created_at = now() - interval '200 days'`)
	if got := c.Run("pg_unused"); got.Status != scorecard.StatusWarning || !strings.Contains(got.Detail, "app_shop") {
		t.Fatalf("%+v", got)
	}
	exec(`UPDATE deskdb.pg_logins SET last_seen_at = now() - interval '89 days'`)
	c.Want("pg_unused", scorecard.StatusPass, "ok")
	exec(`UPDATE deskdb.pg_logins SET last_seen_at = now() - interval '91 days'`)
	c.Want("pg_unused", scorecard.StatusWarning, "unused")
	exec(`UPDATE deskdb.pg_logins SET state = 'disabled'`)
	c.Want("pg_unused", scorecard.StatusSkipped, "none")

	// Every row has a German sentence that fits its values.
	for _, r := range c.SC.Localize(c.SC.Evaluate(ctx, c.Env), "de") {
		if strings.HasPrefix(r.ID, "pg_") {
			if de, found := germanFinding(r.ID + "/" + r.Code); !found || strings.Contains(de(r.Args), "%!") {
				t.Errorf("%s/%s: no German sentence", r.ID, r.Code)
			}
		}
	}
}
