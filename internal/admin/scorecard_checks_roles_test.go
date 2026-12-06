package admin

import (
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/db"
)

func TestTheDBRoleCheckDecides(t *testing.T) {
	app := db.RoleStatus{User: "deskdb_app", HasRoles: true, InBases: true}
	seen := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		st   db.RoleStatus
		f    roleFacts
		want Status
		code string
	}{
		{"superuser", db.RoleStatus{User: "postgres", Superuser: true}, roleFacts{}, StatusFailing, "superuser"},
		{"file access", db.RoleStatus{User: "x", Dangerous: []string{"pg_read_server_files"}}, roleFacts{}, StatusFailing, "dangerous"},
		{"createrole", db.RoleStatus{User: "x", CreateRole: true}, roleFacts{}, StatusFailing, "dangerous"},
		{"one role does everything", db.RoleStatus{User: "deskdb", OwnsSchema: true}, roleFacts{}, StatusWarning, "owner"},
		{"least privilege", app, roleFacts{}, StatusPass, "least_privilege"},
		// M5 review S1
		{"serve holds the owner URL", app, roleFacts{OwnerURLSet: true}, StatusWarning, "owner_url"},
		{"maintain never ran", app, roleFacts{Maintain: MaintainStatus{Missing: true}}, StatusWarning, "maintain_missing"},
		{"maintain stopped", app, roleFacts{Maintain: MaintainStatus{Missing: true, LastSeen: &seen}}, StatusWarning, "maintain_missing"},
		{"maintain runs", app, roleFacts{Maintain: MaintainStatus{LastSeen: &seen}}, StatusPass, "least_privilege"},
	} {
		r, err := decideDBRole(c.st, c.f)
		if err != nil || r.Status != c.want || r.Code != c.code {
			t.Errorf("%s: %+v %v, want %s/%s", c.name, r, err, c.want, c.code)
		}
	}
	if got := len(rolesChecks()); got != 1 {
		t.Fatalf("%d checks", got)
	}
}

// M5 review S1: the German findings exist and name the time.
func TestTheMaintainFindingsAreTranslated(t *testing.T) {
	seen := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	for _, st := range []MaintainStatus{{Missing: true}, {Missing: true, LastSeen: &seen}} {
		r, _ := decideDBRole(db.RoleStatus{User: "deskdb_app"}, roleFacts{Maintain: st})
		de, ok := scorecardFindingsDE["db_role/"+r.Code]
		if !ok {
			t.Fatalf("no German text for %s", r.Code)
		}
		got := de(r.Args)
		if st.LastSeen != nil && !strings.Contains(got, "2026-12-06T08:00:00Z") || st.LastSeen == nil && !strings.Contains(got, "noch nie") {
			t.Errorf("German finding: %s", got)
		}
	}
	if _, ok := scorecardFindingsDE["db_role/owner_url"]; !ok {
		t.Fatal("no German text for owner_url")
	}
}
