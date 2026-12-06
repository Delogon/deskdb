package kernel

import "testing"

func TestSQLDatabaseURL(t *testing.T) {
	for _, tc := range []struct {
		url, want string
	}{
		{"", ""},
		// The compose file names the role with an empty password while
		// DESKDB_SQL_PASSWORD is unset: not set.
		{"postgres://deskdb_sql:@localhost/x", ""},
		{"postgres://deskdb_sql:pw@localhost/x", "postgres://deskdb_sql:pw@localhost/x"},
		// A socket connection without a password is a real setting.
		{"postgres://deskdb_sql@/x?host=/run/pg", "postgres://deskdb_sql@/x?host=/run/pg"},
	} {
		env := diskEnv()
		if tc.url != "" {
			env = append(env, "DESKDB_SQL_DATABASE_URL="+tc.url)
		}
		cfg, err := FromEnviron(env)
		if err != nil {
			t.Fatalf("%q: %v", tc.url, err)
		}
		if cfg.SQLDatabaseURL != tc.want {
			t.Errorf("%q: got %q, want %q", tc.url, cfg.SQLDatabaseURL, tc.want)
		}
	}
}
