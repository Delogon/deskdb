package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/kernel"
)

func TestConfigPostgresFormats(t *testing.T) {
	env := []string{
		"DESKDB_DATABASE_URL=postgres://deskdb@127.0.0.1/deskdb",
		"DESKDB_PUBLIC_ORIGIN=https://db.example.org",
		"DESKDB_PROFILE=pi",
	}
	var conf, flags bytes.Buffer
	if err := printConfigArgs([]string{"--postgres"}, env, &conf); err != nil {
		t.Fatal(err)
	}
	if err := printConfigArgs([]string{"--postgres", "--format=flags"}, env, &flags); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"shared_buffers = 32MB", "work_mem = 2MB", "maintenance_work_mem = 16MB",
		"effective_cache_size = 256MB", "max_connections = 20", "max_wal_size = 256MB", "autovacuum = on"} {
		if !strings.Contains(conf.String(), want) {
			t.Errorf("conf lacks %q:\n%s", want, conf.String())
		}
	}
	if !strings.Contains(flags.String(), "-c shared_buffers=32MB\n") || strings.Contains(flags.String(), " = ") {
		t.Errorf("flags output:\n%s", flags.String())
	}
	if err := printConfigArgs([]string{"--postgres", "--format=x"}, env, &conf); err == nil {
		t.Error("unknown format accepted")
	}
}

func TestMaxConnectionsWarning(t *testing.T) {
	cfg, err := kernel.FromEnviron([]string{
		"DESKDB_DATABASE_URL=postgres://deskdb@127.0.0.1/deskdb",
		"DESKDB_PUBLIC_ORIGIN=https://db.example.org",
		"DESKDB_PROFILE=mini",
	})
	if err != nil {
		t.Fatal(err)
	}
	if maxConnectionsWarning(cfg, 100, 3) != "" {
		t.Error("warned with plenty of connections")
	}
	if maxConnectionsWarning(cfg, 12, 3) == "" {
		t.Error("no warning when max_connections is below pool plus headroom")
	}
}
