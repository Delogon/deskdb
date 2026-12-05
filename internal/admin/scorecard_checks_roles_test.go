package admin

import (
	"testing"

	"github.com/Delogon/deskdb/internal/db"
)

func TestTheDBRoleCheckDecides(t *testing.T) {
	for _, c := range []struct {
		name string
		st   db.RoleStatus
		want Status
		code string
	}{
		{"superuser", db.RoleStatus{User: "postgres", Superuser: true}, StatusFailing, "superuser"},
		{"file access", db.RoleStatus{User: "x", Dangerous: []string{"pg_read_server_files"}}, StatusFailing, "dangerous"},
		{"createrole", db.RoleStatus{User: "x", CreateRole: true}, StatusFailing, "dangerous"},
		{"one role does everything", db.RoleStatus{User: "deskdb", OwnsSchema: true}, StatusWarning, "owner"},
		{"least privilege", db.RoleStatus{User: "deskdb_app", HasRoles: true, InBases: true}, StatusPass, "least_privilege"},
	} {
		r, err := decideDBRole(c.st)
		if err != nil || r.Status != c.want || r.Code != c.code {
			t.Errorf("%s: %+v %v, want %s/%s", c.name, r, err, c.want, c.code)
		}
	}
	if got := len(rolesChecks()); got != 1 {
		t.Fatalf("%d checks", got)
	}
}
