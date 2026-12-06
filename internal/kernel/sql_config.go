package kernel

import (
	"net/url"
	"strings"
)

// M6-A15: read-only SQL for agents (docs/SQL.md).

var sqlKeys = []string{"DESKDB_SQL_DATABASE_URL"}

// readSQLConfig reads DESKDB_SQL_DATABASE_URL, the connection of the
// deskdb_sql role that agent statements run as. Unset, SQL access is not
// available on this instance. It runs after the transport settings, because
// the URL is held to the same TLS rule as the other database URLs.
func readSQLConfig(cfg *Config, get func(string) (string, bool), bad func(string, string)) {
	v, ok := get("DESKDB_SQL_DATABASE_URL")
	if !ok || v == "" {
		return
	}
	if !strings.HasPrefix(v, "postgres://") && !strings.HasPrefix(v, "postgresql://") {
		bad("DESKDB_SQL_DATABASE_URL", "must start with postgres://")
		return
	}
	u, err := url.Parse(v)
	if err != nil {
		bad("DESKDB_SQL_DATABASE_URL", "cannot be parsed as a URL")
		return
	}
	// A URL with an empty password ("deskdb_sql:@host") counts as not set,
	// so the compose file can name the role while the compose password variable is
	// unset, as it does for the replication role.
	if u.User != nil {
		if pw, has := u.User.Password(); has && pw == "" {
			return
		}
	}
	pg := func(name string) string { s, _ := get(name); return s }
	if err := CheckDatabaseTransport(v, pg, cfg.Transport.DatabaseInsecureTLS); err != nil {
		bad("DESKDB_SQL_DATABASE_URL", err.Error())
		return
	}
	cfg.SQLDatabaseURL = v
}
