package admin

import (
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/scorecard"
)

func TestTheDBRoleCheckDecides(t *testing.T) {
	app := db.RoleStatus{User: "deskdb_app", HasRoles: true, InBases: true}
	seen := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		st   db.RoleStatus
		f    roleFacts
		want scorecard.Status
		code string
	}{
		{"superuser", db.RoleStatus{User: "postgres", Superuser: true}, roleFacts{}, scorecard.StatusFailing, "superuser"},
		{"file access", db.RoleStatus{User: "x", Dangerous: []string{"pg_read_server_files"}}, roleFacts{}, scorecard.StatusFailing, "dangerous"},
		{"createrole", db.RoleStatus{User: "x", CreateRole: true}, roleFacts{}, scorecard.StatusFailing, "dangerous"},
		{"another role makes roles", db.RoleStatus{User: "deskdb_app", RoleMakers: []string{"deskdb_sql"}}, roleFacts{}, scorecard.StatusFailing, "role_makers"},
		{"one role does everything", db.RoleStatus{User: "deskdb", OwnsSchema: true}, roleFacts{}, scorecard.StatusWarning, "owner"},
		{"least privilege", app, roleFacts{}, scorecard.StatusPass, "least_privilege"},
		// M5 review S1
		{"serve holds the owner URL", app, roleFacts{OwnerURLSet: true}, scorecard.StatusWarning, "owner_url"},
		{"maintain never ran", app, roleFacts{Maintain: MaintainStatus{Missing: true}}, scorecard.StatusWarning, "maintain_missing"},
		{"maintain stopped", app, roleFacts{Maintain: MaintainStatus{Missing: true, LastSeen: &seen}}, scorecard.StatusWarning, "maintain_missing"},
		{"maintain runs", app, roleFacts{Maintain: MaintainStatus{LastSeen: &seen}}, scorecard.StatusPass, "least_privilege"},
	} {
		r, err := decideDBRole(c.st, c.f)
		if err != nil || r.Status != c.want || r.Code != c.code {
			t.Errorf("%s: %+v %v, want %s/%s", c.name, r, err, c.want, c.code)
		}
	}
	if got := len(RoleChecks()); got != 1 {
		t.Fatalf("%d checks", got)
	}
}

// M5 review S1: the German findings exist and name the time.
func TestTheMaintainFindingsAreTranslated(t *testing.T) {
	seen := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	for _, st := range []MaintainStatus{{Missing: true}, {Missing: true, LastSeen: &seen}} {
		r, _ := decideDBRole(db.RoleStatus{User: "deskdb_app"}, roleFacts{Maintain: st})
		de, ok := germanFinding("db_role/" + r.Code)
		if !ok {
			t.Fatalf("no German text for %s", r.Code)
		}
		got := de(r.Args)
		if st.LastSeen != nil && !strings.Contains(got, "2026-12-06T08:00:00Z") || st.LastSeen == nil && !strings.Contains(got, "noch nie") {
			t.Errorf("German finding: %s", got)
		}
	}
	if _, ok := germanFinding("db_role/owner_url"); !ok {
		t.Fatal("no German text for owner_url")
	}
}
