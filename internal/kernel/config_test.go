package kernel

import (
	"testing"
	"time"
)

func TestMetricsConfig(t *testing.T) {
	base := []string{
		"DESKDB_DATABASE_URL=postgres://user:pass@127.0.0.1:5432/db",
		"DESKDB_PUBLIC_ORIGIN=https://db.example.org",
	}

	cfg, err := FromEnviron(base)
	if err != nil {
		t.Fatalf("FromEnviron default prod: %v", err)
	}
	if cfg.MetricsOnMain() {
		t.Fatal("MetricsOnMain should be false in production without token")
	}

	cfg, err = FromEnviron(append(base, "DESKDB_METRICS_TOKEN=secret"))
	if err != nil {
		t.Fatalf("FromEnviron prod with token: %v", err)
	}
	if !cfg.MetricsOnMain() || cfg.MetricsToken != "secret" {
		t.Fatalf("expected MetricsOnMain=true with token, got %+v", cfg)
	}

	cfg, err = FromEnviron(append(base, "DESKDB_METRICS_ADDR=127.0.0.1:9090", "DESKDB_METRICS_TOKEN=secret"))
	if err != nil {
		t.Fatalf("FromEnviron prod with dedicated addr: %v", err)
	}
	if cfg.MetricsOnMain() || cfg.MetricsAddr != "127.0.0.1:9090" {
		t.Fatalf("expected MetricsOnMain=false with dedicated MetricsAddr, got %+v", cfg)
	}

	cfg, err = FromEnviron([]string{
		"DESKDB_ENV=development",
		"DESKDB_DATABASE_URL=postgres://user:pass@127.0.0.1:5432/db",
	})
	if err != nil {
		t.Fatalf("FromEnviron dev: %v", err)
	}
	if !cfg.MetricsOnMain() {
		t.Fatal("MetricsOnMain should be true in development")
	}

	if _, err := FromEnviron(append(base, "DESKDB_METRICS_ADDR=not-an-addr")); err == nil {
		t.Fatal("expected error for invalid DESKDB_METRICS_ADDR")
	}
}

func TestSecretAndOutboundConfig(t *testing.T) {
	base := []string{
		"DESKDB_DATABASE_URL=postgres://user:pass@127.0.0.1:5432/db",
		"DESKDB_PUBLIC_ORIGIN=https://db.example.org",
	}
	cfg, err := FromEnviron(base)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Outbound.Timeout != 15*time.Second || cfg.Outbound.MaxBytes != 5<<20 || len(cfg.Outbound.AllowedNetworks) != 0 {
		t.Fatalf("defaults: %+v", cfg.Outbound)
	}

	cfg, err = FromEnviron(append(base,
		"DESKDB_SECRET_KEY=abc",
		"DESKDB_OUTBOUND_ALLOWED_NETWORKS=192.168.1.0/24, 10.0.0.5,fd00::1/64",
		"DESKDB_OUTBOUND_TIMEOUT=30s",
		"DESKDB_OUTBOUND_MAX_BYTES=1024",
	))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SecretKey != "abc" || cfg.Outbound.Timeout != 30*time.Second || cfg.Outbound.MaxBytes != 1024 {
		t.Fatalf("parsed: %+v", cfg)
	}
	want := []string{"192.168.1.0/24", "10.0.0.5/32", "fd00::/64"}
	for i, p := range cfg.Outbound.AllowedNetworks {
		if p.String() != want[i] {
			t.Fatalf("allowed network %d = %s, want %s", i, p, want[i])
		}
	}

	for _, bad := range [][]string{
		{"DESKDB_SECRET_KEY=a", "DESKDB_SECRET_KEY_FILE=/run/secrets/key"},
		{"DESKDB_OUTBOUND_ALLOWED_NETWORKS=not-a-network"},
		{"DESKDB_OUTBOUND_TIMEOUT=-1s"},
		{"DESKDB_OUTBOUND_TIMEOUT=1h"},
		{"DESKDB_OUTBOUND_MAX_BYTES=0"},
	} {
		if _, err := FromEnviron(append(base, bad...)); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestHistoryRetentionConfig(t *testing.T) {
	base := []string{
		"DESKDB_DATABASE_URL=postgres://user:pass@127.0.0.1:5432/db",
		"DESKDB_PUBLIC_ORIGIN=https://db.example.org",
	}
	cfg, err := FromEnviron(base)
	if err != nil || cfg.HistoryRetention != 0 {
		t.Fatalf("default retention = %v, %v; want forever", cfg, err)
	}
	cfg, err = FromEnviron(append(base, "DESKDB_HISTORY_RETENTION=8760h"))
	if err != nil || cfg.HistoryRetention.Hours() != 8760 {
		t.Fatalf("retention = %v, %v", cfg, err)
	}
	for _, bad := range []string{"soon", "-1h", "30m"} {
		if _, err := FromEnviron(append(base, "DESKDB_HISTORY_RETENTION="+bad)); err == nil {
			t.Errorf("DESKDB_HISTORY_RETENTION=%s was accepted", bad)
		}
	}
}
