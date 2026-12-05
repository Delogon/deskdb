package kernel

import "strings"

// M5-S09: least-privilege database roles (docs/INSTALL.md, "Database roles").

// rolesKeys are the settings that name the owner connection.
var rolesKeys = []string{"DESKDB_OWNER_DATABASE_URL", "DESKDB_APP_PASSWORD", "DESKDB_OWNER_PASSWORD"}

// readRolesConfig reads DESKDB_OWNER_DATABASE_URL, the connection of the
// database owner role that `deskdb migrate`, `deskdb backup`, `deskdb restore`
// and the like use. Unset, those commands use DESKDB_DATABASE_URL, as a
// single-role setup does; `deskdb doctor` reports it.
func readRolesConfig(cfg *Config, get func(string) (string, bool), bad func(string, string)) {
	cfg.AppPassword, _ = get("DESKDB_APP_PASSWORD")
	cfg.OwnerPassword, _ = get("DESKDB_OWNER_PASSWORD")
	v, ok := get("DESKDB_OWNER_DATABASE_URL")
	if !ok || v == "" {
		return
	}
	if !strings.HasPrefix(v, "postgres://") && !strings.HasPrefix(v, "postgresql://") {
		bad("DESKDB_OWNER_DATABASE_URL", "must start with postgres://")
		return
	}
	cfg.OwnerDatabaseURL = v
}

// AdminDatabaseURL is the connection for the commands that change the
// schema or read and write the whole database: the owner's when one is
// configured, else the server's own.
func (c *Config) AdminDatabaseURL() string {
	if c.OwnerDatabaseURL != "" {
		return c.OwnerDatabaseURL
	}
	return c.DatabaseURL
}
