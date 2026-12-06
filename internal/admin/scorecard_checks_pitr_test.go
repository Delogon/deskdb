package admin

import (
	"context"
	"strings"
	"testing"
)

func TestPITRCheck(t *testing.T) {
	c := newCard(t)
	c.sc.Add(pitrChecks()[0]) // builtinChecks() gets it at integration
	var mode string
	if err := c.pool.QueryRow(context.Background(), `SELECT current_setting('archive_mode')`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "off" {
		t.Skip("the test server archives WAL")
	}
	// No spool, PostgreSQL does not archive: a warning that says how.
	c.want("pitr", StatusWarning, "off")
	// The spool is set but PostgreSQL was not started with archiving.
	c.cfg.PITR.Spool = t.TempDir()
	c.want("pitr", StatusFailing, "archive_mode_off")
	if r := c.run("pitr"); !strings.Contains(r.Detail, "archive_mode is off") {
		t.Fatalf("detail %q", r.Detail)
	}
}

func TestPITRFindingsHaveGerman(t *testing.T) {
	args := map[string][]any{
		"off": nil, "no_base": nil,
		"external_failing": {"x"}, "external_ok": {"on", 3}, "archive_mode_off": {"off"}, "archive_failing": {"x"},
		"lag_high": {70, "boom"}, "verify_failed": {"x"}, "no_replication": {pitrReplicationFix},
		"base_stale": {"w"}, "base_old": {"w"}, "gap_open": {"w", "r"}, "lag": {20},
		"local_only": {"w"}, "ok_plain": {"a", "b"}, "ok": {"a", "b"},
	}
	for code, a := range args {
		rows := LocalizeRows([]ScorecardRow{{ID: "pitr", Code: code, Title: "t", Detail: "english", args: a}}, "de")
		if rows[0].Detail == "english" || strings.Contains(rows[0].Detail, "%!") || rows[0].Title == "t" {
			t.Errorf("%s: %q", code, rows[0].Detail)
		}
	}
}
