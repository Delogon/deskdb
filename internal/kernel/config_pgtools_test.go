package kernel

import "testing"

func TestPgToolsConfig(t *testing.T) {
	base := []string{
		"DESKDB_DATABASE_URL=postgres://user:pass@127.0.0.1:5432/db",
		"DESKDB_PUBLIC_ORIGIN=https://db.example.org",
	}
	cfg, err := FromEnviron(base)
	if err != nil || cfg.PgDump != "" || cfg.PgRestore != "" {
		t.Fatalf("defaults: %q %q %v", cfg.PgDump, cfg.PgRestore, err)
	}
	cfg, err = FromEnviron(append(base, "DESKDB_PG_DUMP=/opt/pg19/bin/pg_dump", "DESKDB_PG_RESTORE=/opt/pg19/bin/pg_restore"))
	if err != nil || cfg.PgDump != "/opt/pg19/bin/pg_dump" || cfg.PgRestore != "/opt/pg19/bin/pg_restore" {
		t.Fatalf("set: %q %q %v", cfg.PgDump, cfg.PgRestore, err)
	}
}
