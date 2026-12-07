package sqlaccess

import (
	"context"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/scorecard/scorecardtest"
)

// M6-A15: the rows of read-only SQL. The self-check itself is tested against
// a real role in internal/integration (TestSQLSelfCheckFailsOnAnExtraGrant).

func TestSQLRowsAreSkippedWithoutTheURL(t *testing.T) {
	env := &scorecard.CheckEnv{Cfg: &kernel.Config{}}
	for _, run := range []func(context.Context, *scorecard.CheckEnv) (scorecard.Result, error){checkSQLRole, checkSQLUnused} {
		r, err := run(context.Background(), env)
		if err != nil || r.Status != scorecard.StatusSkipped || r.Code != "off" {
			t.Errorf("without DESKDB_SQL_DATABASE_URL: %+v %v", r, err)
		}
	}
}

func TestSQLRoleRowNamesTheFailedCheck(t *testing.T) {
	r, _ := decideSQLRole(nil)
	if r.Status != scorecard.StatusPass {
		t.Errorf("no failures: %+v", r)
	}
	r, _ = decideSQLRole([]Failure{{Check: "membership", Detail: "deskdb_sql is a member of deskdb_bases"}, {Check: "relation", Detail: "x"}})
	if r.Status != scorecard.StatusFailing || r.Code != "failed" || !strings.Contains(r.Detail, "membership: deskdb_sql is a member of deskdb_bases") {
		t.Errorf("a failure: %+v", r)
	}
	if de := germanFindingOf("sql_role/failed")(r.Args); !strings.Contains(de, "membership: deskdb_sql is a member of deskdb_bases") || !strings.Contains(de, "2") {
		t.Errorf("German: %s", de)
	}
}

func TestSQLUnusedRowAdvises(t *testing.T) {
	if r, _ := decideSQLUnused(0); r.Status != scorecard.StatusPass {
		t.Errorf("none unused: %+v", r)
	}
	if r, _ := decideSQLUnused(2); r.Status != scorecard.StatusWarning || r.Args[0] != 2 {
		t.Errorf("two unused: %+v", r)
	}
}

func germanFindingOf(key string) scorecard.Finding {
	f, _ := scorecardtest.GermanFinding(ScorecardChecks(), key)
	return f
}
