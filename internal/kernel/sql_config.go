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
	if _, err := url.Parse(v); err != nil {
		bad("DESKDB_SQL_DATABASE_URL", "cannot be parsed as a URL")
		return
	}
	pg := func(name string) string { s, _ := get(name); return s }
	if err := CheckDatabaseTransport(v, pg, cfg.Transport.DatabaseInsecureTLS); err != nil {
		bad("DESKDB_SQL_DATABASE_URL", err.Error())
		return
	}
	cfg.SQLDatabaseURL = v
}
