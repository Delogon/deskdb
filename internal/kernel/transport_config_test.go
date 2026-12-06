package kernel

import (
	"strings"
	"testing"
)

func TestCheckDatabaseTransport(t *testing.T) {
	none := func(string) string { return "" }
	cases := []struct {
		name, url string
		env       map[string]string
		insecure  bool
		wantErr   bool
	}{
		{"loopback, no tls", "postgres://u@127.0.0.1/db?sslmode=disable", nil, false, false},
		{"ipv6 loopback", "postgres://u@[::1]:5432/db", nil, false, false},
		{"localhost", "postgres://u@localhost/db", nil, false, false},
		{"socket in query", "postgres://u@/db?host=/run/postgresql&sslmode=disable", nil, false, false},
		{"no host", "postgres://u@/db", nil, false, false},
		{"service name, disable", "postgres://u@postgres:5432/db?sslmode=disable", nil, false, true},
		{"service name, default prefer", "postgres://u@postgres/db", nil, false, true},
		{"service name, require", "postgres://u@postgres/db?sslmode=require", nil, false, true},
		{"service name, verify-ca", "postgres://u@postgres/db?sslmode=verify-ca", nil, false, true},
		{"service name, verify-full", "postgres://u@postgres/db?sslmode=verify-full&sslrootcert=/ca.crt", nil, false, false},
		{"lan address, disable, allowed", "postgres://u@10.0.0.5/db?sslmode=disable", nil, true, false},
		{"one remote of several", "postgres://u@127.0.0.1:5432,db.example.org:5432/db?sslmode=require", nil, false, true},
		{"PGHOST from the environment", "postgres:///db", map[string]string{"PGHOST": "db.example.org"}, false, true},
		{"PGSSLMODE from the environment", "postgres://u@db.example.org/db", map[string]string{"PGSSLMODE": "verify-full"}, false, false},
		{"loopback-looking name is not local", "postgres://u@localhost.example.org/db", nil, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			get := none
			if c.env != nil {
				get = func(k string) string { return c.env[k] }
			}
			err := CheckDatabaseTransport(c.url, get, c.insecure)
			if (err != nil) != c.wantErr {
				t.Fatalf("err = %v, want error: %v", err, c.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), "DESKDB_DATABASE_INSECURE_TLS=allow") {
				t.Errorf("the message does not name the way out: %v", err)
			}
		})
	}
}

func TestConfigRefusesRemoteDatabaseWithoutVerifyFull(t *testing.T) {
	base := []string{"DESKDB_ENV=development"}
	for _, key := range []string{"DESKDB_DATABASE_URL", "DESKDB_OWNER_DATABASE_URL"} {
		env := append([]string{"DESKDB_DATABASE_URL=postgres://u@127.0.0.1/db"}, base...)
		if key == "DESKDB_DATABASE_URL" {
			env = append([]string{key + "=postgres://u@db.example.org/db?sslmode=require"}, base...)
		} else {
			env = append(env, key+"=postgres://o@db.example.org/db?sslmode=disable")
		}
		_, err := FromEnviron(env)
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Fatalf("%s: err = %v, want a refusal naming it", key, err)
		}
		if _, err := FromEnviron(append(env, "DESKDB_DATABASE_INSECURE_TLS=allow")); err != nil {
			t.Fatalf("%s with the override: %v", key, err)
		}
	}
	if _, err := FromEnviron(append(base, "DESKDB_DATABASE_URL=postgres://u@127.0.0.1/db", "DESKDB_DATABASE_INSECURE_TLS=yes")); err == nil {
		t.Fatal("anything but allow must be refused")
	}
}

// M5-S15: DESKDB_DATABASE_REQUIRE_HYBRID.
func TestDatabaseRequireHybridSetting(t *testing.T) {
	for v, want := range map[string]bool{"": false, "off": false, "0": false, "on": true, "ON": true, "true": true, "1": true} {
		var cfg Config
		var bad []string
		readPostQuantumConfig(&cfg, func(string) (string, bool) { return v, true }, func(k, _ string) { bad = append(bad, k) })
		if cfg.PostQuantum.DatabaseRequireHybrid != want || len(bad) != 0 {
			t.Errorf("%q: %v %v", v, cfg.PostQuantum.DatabaseRequireHybrid, bad)
		}
	}
	var bad []string
	readPostQuantumConfig(&Config{}, func(string) (string, bool) { return "maybe", true }, func(k, _ string) { bad = append(bad, k) })
	if len(bad) != 1 {
		t.Fatalf("a bad value was accepted: %v", bad)
	}
}
