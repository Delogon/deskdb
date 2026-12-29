package kernel

// The network endpoint of PostgreSQL for other programs (docs/POSTGRES.md).
// The deploy files set these; they are registered here so that a server, a
// command or the maintenance process that has them in its environment starts.
var pgconnEndpointKeys = []string{
	"DESKDB_POSTGRES_PORT", "DESKDB_POSTGRES_CA_FILE", "DESKDB_PGCONN_HBA_FILE",
	"DESKDB_POSTGRES_TLS_CERT", "DESKDB_POSTGRES_TLS_KEY",
	"DESKDB_PG_TLS_HOSTS", "DESKDB_PG_SSL_GROUPS",
}

func init() { coreKeys = append(coreKeys, pgconnEndpointKeys...) }
