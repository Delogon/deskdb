package kernel

import (
	"fmt"
	"strconv"
	"strings"
)

// PostgresSetting is one server setting with its value as postgresql.conf
// writes it.
type PostgresSetting struct {
	Name  string
	Value string
}

// postgresSettings are the suggested server settings per profile (#81).
//
// They follow the usual guidance (PostgreSQL documentation, "Resource
// Consumption"): shared_buffers about a quarter of the memory given to
// Postgres, effective_cache_size about half to three quarters of the
// memory of the host, a small work_mem because every sort or hash in every
// connection may take that much, and max_wal_size sized so checkpoints stay
// rare on small disks without filling them. On the pi profile the sum has
// to fit in about 150 MB resident: 32 MB of buffers, a handful of backends
// at a few MB each, plus autovacuum.
var postgresSettings = map[Profile][]PostgresSetting{
	ProfilePi: {
		{"shared_buffers", "32MB"},
		{"work_mem", "2MB"},
		{"maintenance_work_mem", "16MB"},
		{"effective_cache_size", "256MB"},
		{"max_connections", "20"},
		{"max_wal_size", "256MB"},
		{"min_wal_size", "64MB"},
		{"wal_buffers", "1MB"},
		{"autovacuum", "on"},
		{"autovacuum_max_workers", "2"},
		{"autovacuum_work_mem", "16MB"},
		{"autovacuum_naptime", "2min"},
	},
	ProfileMini: {
		{"shared_buffers", "256MB"},
		{"work_mem", "4MB"},
		{"maintenance_work_mem", "64MB"},
		{"effective_cache_size", "1GB"},
		{"max_connections", "40"},
		{"max_wal_size", "1GB"},
		{"min_wal_size", "128MB"},
		{"wal_buffers", "8MB"},
		{"autovacuum", "on"},
		{"autovacuum_max_workers", "3"},
		{"autovacuum_work_mem", "64MB"},
		{"autovacuum_naptime", "1min"},
	},
	ProfileStandard: {
		{"shared_buffers", "2GB"},
		{"work_mem", "16MB"},
		{"maintenance_work_mem", "512MB"},
		{"effective_cache_size", "6GB"},
		{"max_connections", "100"},
		{"max_wal_size", "4GB"},
		{"min_wal_size", "512MB"},
		{"wal_buffers", "16MB"},
		{"autovacuum", "on"},
		{"autovacuum_max_workers", "3"},
		{"autovacuum_work_mem", "256MB"},
		{"autovacuum_naptime", "1min"},
	},
}

// PostgresSettings returns the suggested Postgres settings for a profile, in
// a stable order. An unknown profile yields none.
func PostgresSettings(p Profile) []PostgresSetting {
	return append([]PostgresSetting(nil), postgresSettings[p]...)
}

// PostgresMaxConnections is the suggested max_connections of a profile, or 0.
func PostgresMaxConnections(p Profile) int {
	for _, s := range postgresSettings[p] {
		if s.Name == "max_connections" {
			n, _ := strconv.Atoi(s.Value)
			return n
		}
	}
	return 0
}

// ConnectionHeadroom is how many connections beyond the pool the server
// wants available for migrations, `deskdb` subcommands, backups and an
// administrator's psql.
const ConnectionHeadroom = 5

// PostgresConf renders the settings as a postgresql.conf snippet.
func PostgresConf(p Profile) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# DeskDB suggested settings for the %q profile\n", p)
	for _, s := range postgresSettings[p] {
		fmt.Fprintf(&b, "%s = %s\n", s.Name, s.Value)
	}
	return b.String()
}

// PostgresFlags renders the settings as `-c name=value` arguments for the
// postgres server command, one per line.
func PostgresFlags(p Profile) string {
	var b strings.Builder
	for _, s := range postgresSettings[p] {
		fmt.Fprintf(&b, "-c %s=%s\n", s.Name, s.Value)
	}
	return b.String()
}
