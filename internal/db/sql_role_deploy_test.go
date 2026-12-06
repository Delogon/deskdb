package db

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// The compose init script creates RoleSQL by hand; it must set what the
// server's self-check expects, or SQL stays unavailable on compose installs.
func TestComposeInitCreatesTheSQLRoleAsDesigned(t *testing.T) {
	b, err := os.ReadFile("../../deploy/postgres-init/10-deskdb-roles.sh")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	want := []string{
		fmt.Sprintf("NOINHERIT NOREPLICATION NOBYPASSRLS CONNECTION LIMIT %d", SQLRoleConnectionLimit),
		"ALTER ROLE deskdb_sql SET search_path = pg_catalog;",
	}
	for k, v := range SQLRoleSettings {
		if v == "on" {
			want = append(want, fmt.Sprintf("ALTER ROLE deskdb_sql SET %s = on;", k))
		} else {
			want = append(want, fmt.Sprintf("ALTER ROLE deskdb_sql SET %s = '%s';", k, v))
		}
	}
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("postgres-init/10-deskdb-roles.sh lacks %q", w)
		}
	}
}
