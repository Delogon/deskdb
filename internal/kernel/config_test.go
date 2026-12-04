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

func TestAuditRetentionConfig(t *testing.T) {
	base := []string{
		"DESKDB_DATABASE_URL=postgres://user:pass@127.0.0.1:5432/db",
		"DESKDB_PUBLIC_ORIGIN=https://db.example.org",
	}
	cfg, err := FromEnviron(base)
	if err != nil || cfg.AuditRetention != DefaultAuditRetention {
		t.Fatalf("default retention = %v, %v; want one year", cfg.AuditRetention, err)
	}
	for value, want := range map[string]float64{"0": 0, "720h": 720} {
		cfg, err = FromEnviron(append(base, "DESKDB_AUDIT_RETENTION="+value))
		if err != nil || cfg.AuditRetention.Hours() != want {
			t.Fatalf("DESKDB_AUDIT_RETENTION=%s: %v, %v", value, cfg.AuditRetention, err)
		}
	}
	for _, bad := range []string{"soon", "-1h", "1h"} {
		if _, err := FromEnviron(append(base, "DESKDB_AUDIT_RETENTION="+bad)); err == nil {
			t.Errorf("DESKDB_AUDIT_RETENTION=%s was accepted", bad)
		}
	}
}

func TestSMTPConfig(t *testing.T) {
	base := []string{
		"DESKDB_DATABASE_URL=postgres://user:pass@127.0.0.1:5432/db",
		"DESKDB_PUBLIC_ORIGIN=https://db.example.org",
	}

	cfg, err := FromEnviron(base)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SMTP.Configured() {
		t.Fatal("mail is configured without DESKDB_SMTP_HOST")
	}

	cfg, err = FromEnviron(append(base,
		"DESKDB_SMTP_HOST=smtp.example.org", "DESKDB_SMTP_USER=db", "DESKDB_SMTP_PASSWORD=pw",
		"DESKDB_SMTP_FROM=deskdb <db@example.org>"))
	if err != nil {
		t.Fatal(err)
	}
	want := SMTPConfig{Host: "smtp.example.org", Port: 587, TLS: "starttls", User: "db", Password: "pw", From: `"deskdb" <db@example.org>`}
	if cfg.SMTP != want {
		t.Fatalf("got %+v, want %+v", cfg.SMTP, want)
	}

	cfg, err = FromEnviron(append(base, "DESKDB_SMTP_HOST=10.0.0.5", "DESKDB_SMTP_TLS=tls", "DESKDB_SMTP_FROM=db@example.org"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SMTP.Port != 465 {
		t.Fatalf("implicit TLS port %d, want 465", cfg.SMTP.Port)
	}

	for name, env := range map[string][]string{
		"no host":             {"DESKDB_SMTP_FROM=db@example.org"},
		"no from":             {"DESKDB_SMTP_HOST=smtp.example.org"},
		"bad from":            {"DESKDB_SMTP_HOST=smtp.example.org", "DESKDB_SMTP_FROM=not an address"},
		"host with port":      {"DESKDB_SMTP_HOST=smtp.example.org:25", "DESKDB_SMTP_FROM=db@example.org"},
		"bad port":            {"DESKDB_SMTP_HOST=smtp.example.org", "DESKDB_SMTP_PORT=0", "DESKDB_SMTP_FROM=db@example.org"},
		"bad tls":             {"DESKDB_SMTP_HOST=smtp.example.org", "DESKDB_SMTP_TLS=ssl", "DESKDB_SMTP_FROM=db@example.org"},
		"user only":           {"DESKDB_SMTP_HOST=smtp.example.org", "DESKDB_SMTP_USER=db", "DESKDB_SMTP_FROM=db@example.org"},
		"password only":       {"DESKDB_SMTP_HOST=smtp.example.org", "DESKDB_SMTP_PASSWORD=pw", "DESKDB_SMTP_FROM=db@example.org"},
		"password over plain": {"DESKDB_SMTP_HOST=smtp.example.org", "DESKDB_SMTP_TLS=none", "DESKDB_SMTP_USER=db", "DESKDB_SMTP_PASSWORD=pw", "DESKDB_SMTP_FROM=db@example.org"},
		"workers":             {"DESKDB_JOB_WORKERS=0"},
		"workers over pool":   {"DESKDB_PROFILE=pi", "DESKDB_JOB_WORKERS=5"},
	} {
		if _, err := FromEnviron(append(base, env...)); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestAutomationLimitsConfig(t *testing.T) {
	base := []string{
		"DESKDB_DATABASE_URL=postgres://user:pass@127.0.0.1:5432/db",
		"DESKDB_PUBLIC_ORIGIN=https://db.example.org",
	}
	cfg, err := FromEnviron(base)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Automations.ChainBudget != 1000 || cfg.Automations.EmailHourly != 200 {
		t.Fatalf("defaults: %+v", cfg.Automations)
	}
	cfg, err = FromEnviron(append(base, "DESKDB_AUTOMATION_CHAIN_BUDGET=50", "DESKDB_AUTOMATION_EMAIL_HOURLY=5"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Automations.ChainBudget != 50 || cfg.Automations.EmailHourly != 5 {
		t.Fatalf("parsed: %+v", cfg.Automations)
	}
	for _, bad := range []string{"DESKDB_AUTOMATION_CHAIN_BUDGET=0", "DESKDB_AUTOMATION_EMAIL_HOURLY=many"} {
		if _, err := FromEnviron(append(base, bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}
