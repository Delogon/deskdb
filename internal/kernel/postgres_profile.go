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
		// Most slots are for the logins of other programs (docs/POSTGRES.md). A
		// slot nobody uses costs a few kilobytes.
		{"max_connections", "60"},
		// The lock table holds max_locks_per_transaction x max_connections
		// slots. A restore runs in one transaction and locks every table,
		// index and partition it makes: up to about 1,700 for a time series
		// with years of partitions (docs/SCALE.md), more than the 1,280 slots
		// of 20 connections with the default 64. A slot costs a few hundred bytes of shared memory.
		{"max_locks_per_transaction", "128"},
		{"max_wal_size", "256MB"},
		{"min_wal_size", "64MB"},
		{"wal_buffers", "1MB"},
		{"autovacuum", "on"},
		{"autovacuum_max_workers", "2"},
		{"autovacuum_work_mem", "16MB"},
		{"autovacuum_naptime", "2min"},
		// A longer interval means fewer checkpoints, so fewer full-page writes and
		// less SD card wear; the price is a longer crash recovery (docs/PROFILES.md).
		{"checkpoint_timeout", "15min"},
		// M5-S12: a finished WAL file is handed to the archive at least this
		// often; it bounds what a disk loss costs (docs/PITR.md).
		{"archive_timeout", "5min"},
	},
	ProfileMini: {
		{"shared_buffers", "256MB"},
		{"work_mem", "4MB"},
		{"maintenance_work_mem", "64MB"},
		{"effective_cache_size", "1GB"},
		{"max_connections", "80"},
		{"max_locks_per_transaction", "128"}, // as on pi: room for a restore
		{"max_wal_size", "1GB"},
		{"min_wal_size", "128MB"},
		{"wal_buffers", "8MB"},
		{"autovacuum", "on"},
		{"autovacuum_max_workers", "3"},
		{"autovacuum_work_mem", "64MB"},
		{"autovacuum_naptime", "1min"},
		{"archive_timeout", "1min"}, // M5-S12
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
		{"archive_timeout", "1min"}, // M5-S12
	},
}

// WALCompressionFallback is the wal_compression value used when no server
// can be asked which methods its build supports. "on" means pglz, which every
// supported server accepts.
const WALCompressionFallback = "on"

// BestWALCompression picks the best wal_compression method out of the values
// the server lists in pg_settings.enumvals: zstd, then lz4, then pglz (or
// "on"). It returns WALCompressionFallback when the list holds none of them.
func BestWALCompression(enumvals []string) string {
	has := func(v string) bool {
		for _, e := range enumvals {
			if e == v {
				return true
			}
		}
		return false
	}
	switch {
	case has("zstd"):
		return "zstd"
	case has("lz4"):
		return "lz4"
	case has("pglz"):
		return "pglz"
	}
	return WALCompressionFallback
}

// ValidWALCompression reports whether v is a value `deskdb config --postgres`
// accepts for wal_compression.
func ValidWALCompression(v string) bool {
	switch v {
	case "on", "off", "pglz", "lz4", "zstd":
		return true
	}
	return false
}

// PostgresSettings returns the suggested Postgres settings for a profile, in
// a stable order, with wal_compression set to walCompression (empty means
// WALCompressionFallback). An unknown profile yields none.
func PostgresSettings(p Profile, walCompression string) []PostgresSetting {
	base := postgresSettings[p]
	if base == nil {
		return nil
	}
	if walCompression == "" {
		walCompression = WALCompressionFallback
	}
	out := append([]PostgresSetting(nil), base...)
	return append(out, PostgresSetting{"wal_compression", walCompression})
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

// MaintainPoolSize is the owner pool of `deskdb maintain`: five job workers,
// the queue's own polling, the server lock's connection, and up to three more
// connections of a job on a PostgreSQL login or an app database, whose first
// ones hold locks. Connections are opened when they are needed.
const MaintainPoolSize = 16

// PostgresConf renders the settings as a postgresql.conf snippet.
func PostgresConf(p Profile, walCompression string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# DeskDB suggested settings for the %q profile\n", p)
	for _, s := range PostgresSettings(p, walCompression) {
		fmt.Fprintf(&b, "%s = %s\n", s.Name, s.Value)
	}
	return b.String()
}

// PostgresFlags renders the settings as `-c name=value` arguments for the
// postgres server command, one per line.
func PostgresFlags(p Profile, walCompression string) string {
	var b strings.Builder
	for _, s := range PostgresSettings(p, walCompression) {
		fmt.Fprintf(&b, "-c %s=%s\n", s.Name, s.Value)
	}
	return b.String()
}
