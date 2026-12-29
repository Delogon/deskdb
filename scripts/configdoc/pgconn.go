package main

// The network endpoint of PostgreSQL for other programs (docs/POSTGRES.md).
func init() {
	for key, s := range map[string]setting{
		"DESKDB_POSTGRES_PORT":     {gCore, "none (PostgreSQL not on the network)", false, "All-in-one image: makes PostgreSQL listen on the network on this port, with TLS 1.3, for database logins only. Compose: the host port of `compose.postgres-port.yml` (default 5432). Also the port that connection strings show. See [POSTGRES.md](../POSTGRES.md)."},
		"DESKDB_POSTGRES_CA_FILE":  {gCore, "none", false, "CA certificate of PostgreSQL's server certificate, offered for download to programs that connect. The compose overlay and the all-in-one image set it."},
		"DESKDB_PGCONN_HBA_FILE":   {gCore, "none (written by hand)", false, "Include file of `pg_hba.conf` that `deskdb maintain` writes, one line per app database. The compose file and the all-in-one image set it. See [POSTGRES.md](../POSTGRES.md)."},
		"DESKDB_POSTGRES_TLS_CERT": {gCore, "own CA", false, "All-in-one image: your own PEM certificate chain for PostgreSQL's port, a file in the container. Set together with `DESKDB_POSTGRES_TLS_KEY`."},
		"DESKDB_POSTGRES_TLS_KEY":  {gCore, "none", false, "All-in-one image: the PEM private key for `DESKDB_POSTGRES_TLS_CERT`."},
		"DESKDB_PG_TLS_HOSTS":      {gCore, "none", false, "Comma-separated names and addresses that other machines use to reach PostgreSQL, added to the certificate that DeskDB makes."},
		"DESKDB_PG_SSL_GROUPS":     {gCore, "`X25519MLKEM768`", false, "Key exchange groups PostgreSQL accepts in the compose file and the all-in-one image. `X25519MLKEM768:X25519` also admits programs without the hybrid post-quantum group."},
	} {
		settings[key] = s
	}
}
