package kernel

import "strconv"

// The network endpoint of PostgreSQL for other programs (docs/POSTGRES.md).
// The deploy files set these; they are registered here so that a server, a
// command or the maintenance process that has them in its environment starts.
var pgconnEndpointKeys = []string{
	"DESKDB_POSTGRES_PORT", "DESKDB_POSTGRES_CA_FILE", "DESKDB_PGCONN_HBA_FILE",
	"DESKDB_POSTGRES_TLS_CERT", "DESKDB_POSTGRES_TLS_KEY",
	"DESKDB_PG_TLS_HOSTS", "DESKDB_PG_SSL_GROUPS",
}

func init() { coreKeys = append(coreKeys, pgconnEndpointKeys...) }

func readPGConnConfig(cfg *Config, get func(string) (string, bool), bad func(string, string)) {
	if v, ok := get("DESKDB_POSTGRES_PORT"); ok {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 65535 {
			bad("DESKDB_POSTGRES_PORT", "must be a port number from 1 to 65535")
		} else {
			cfg.PostgresPort = n
		}
	}
	cfg.PGHBAFile, _ = get("DESKDB_PGCONN_HBA_FILE")
	cfg.PostgresCAFile, _ = get("DESKDB_POSTGRES_CA_FILE")
}
