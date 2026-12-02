package kernel

import "testing"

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
