package kernel

import "strings"

// M5-S15: post-quantum policy of the database link.

// PostQuantumConfig holds the settings of the post-quantum policy that cannot
// live in the database, because the database is the connection they apply to.
type PostQuantumConfig struct {
	// DatabaseRequireHybrid is DESKDB_DATABASE_REQUIRE_HYBRID=on: a database
	// connection over TLS fails unless it negotiated a post-quantum hybrid
	// key exchange group (such as X25519MLKEM768). Off by default: PostgreSQL
	// 18 and 19 offer only classical groups until `ssl_groups` names a hybrid
	// one, so turning it on without that would stop the server from starting.
	// The compose files set it, together with ssl_groups on the database.
	DatabaseRequireHybrid bool
}

var postQuantumKeys = []string{"DESKDB_DATABASE_REQUIRE_HYBRID"}

func readPostQuantumConfig(cfg *Config, get func(string) (string, bool), bad func(string, string)) {
	v, ok := get("DESKDB_DATABASE_REQUIRE_HYBRID")
	if !ok {
		return
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "off", "false", "0":
	case "on", "true", "1":
		cfg.PostQuantum.DatabaseRequireHybrid = true
	default:
		bad("DESKDB_DATABASE_REQUIRE_HYBRID", `must be "on" or "off"`)
	}
}
