package main

import (
	"bytes"
	"context"
	"os"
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

func TestConfigPostgresWALCompressionAndCheckpoint(t *testing.T) {
	env := func(profile string) []string {
		return []string{
			"DESKDB_DATABASE_URL=postgres://deskdb@127.0.0.1:1/deskdb", // nothing listens: the fallback path
			"DESKDB_PUBLIC_ORIGIN=https://db.example.org",
			"DESKDB_PROFILE=" + profile,
		}
	}
	var out bytes.Buffer
	if err := printConfigArgs([]string{"--postgres", "--format=flags"}, env("pi"), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"-c wal_compression=on\n", "-c checkpoint_timeout=15min\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("unreachable server, pi: lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := printConfigArgs([]string{"--postgres", "--wal-compression=zstd"}, env("pi"), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "wal_compression = zstd\n") {
		t.Errorf("explicit method not used:\n%s", out.String())
	}
	out.Reset()
	if err := printConfigArgs([]string{"--postgres"}, env("standard"), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "checkpoint_timeout") {
		t.Errorf("standard profile sets checkpoint_timeout:\n%s", out.String())
	}
	if err := printConfigArgs([]string{"--postgres", "--wal-compression=gzip"}, env("pi"), &out); err == nil {
		t.Error("unknown wal compression accepted")
	}
}

func TestConfigPostgresAsksTheServerForWALCompression(t *testing.T) {
	url := os.Getenv("DESKDB_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("DESKDB_TEST_DATABASE_URL is not set")
	}
	vals, err := serverWALCompressionValues(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	want := kernel.BestWALCompression(vals)
	var out bytes.Buffer
	err = printConfigArgs([]string{"--postgres", "--format=flags"},
		[]string{"DESKDB_DATABASE_URL=" + url, "DESKDB_PUBLIC_ORIGIN=https://db.example.org", "DESKDB_PROFILE=pi"}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "-c wal_compression="+want+"\n") {
		t.Errorf("want wal_compression=%s (server offers %v):\n%s", want, vals, out.String())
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
