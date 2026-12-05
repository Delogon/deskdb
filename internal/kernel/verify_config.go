package kernel

import "os"

// verifyOwnerEnv names the connection the restore drill creates its scratch
// database with. M5-S09 splits the database roles: the owner role
// (deskdb_owner) may create databases, the runtime role does not. Until
// integration reads the variable into Config, this accessor is the one place
// that does, so that the drill follows the role split without another change.
const verifyOwnerEnv = "DESKDB_OWNER_DATABASE_URL"

// VerifyDatabaseURL is the connection for restore verification (M5-S06):
// DESKDB_OWNER_DATABASE_URL when it is set, else the runtime connection
// (DESKDB_DATABASE_URL), which works when one role owns everything. getenv
// replaces os.Getenv, for callers that hold their own environment.
func VerifyDatabaseURL(cfg *Config, getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if v := getenv(verifyOwnerEnv); v != "" {
		return v
	}
	if cfg == nil {
		return ""
	}
	return cfg.DatabaseURL
}
