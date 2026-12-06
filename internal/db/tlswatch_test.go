package db

import (
	"crypto/tls"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/tlsseen"
)

// M5-S15: every TLS configuration of the pool, the fallbacks of sslmode=prefer
// included, reports its handshake to tlsseen and obeys the policy; and the
// groups the client offers are left alone.
func TestWatchTLSCoversEveryConfig(t *testing.T) {
	cfg, err := pgxpool.ParseConfig("postgres://u@db.example.org/x?sslmode=prefer")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ConnConfig.TLSConfig == nil || len(cfg.ConnConfig.Fallbacks) == 0 {
		t.Fatalf("sslmode=prefer should have a TLS config and a plain fallback: %+v", cfg.ConnConfig)
	}
	watchTLS(cfg)
	if cfg.ConnConfig.TLSConfig.VerifyConnection == nil || cfg.ConnConfig.TLSConfig.CurvePreferences != nil {
		t.Fatalf("the primary config: %+v", cfg.ConnConfig.TLSConfig)
	}
	for _, f := range cfg.ConnConfig.Fallbacks {
		if f.TLSConfig != nil && f.TLSConfig.VerifyConnection == nil {
			t.Fatal("a fallback with TLS is not watched")
		}
	}

	// With the policy on, the handshake's verification refuses a classical group.
	tlsseen.Default.SetRequire(tlsseen.ClassDatabase, func() bool { return true })
	t.Cleanup(func() { tlsseen.Default.SetRequire(tlsseen.ClassDatabase, nil) })
	err = cfg.ConnConfig.TLSConfig.VerifyConnection(tls.ConnectionState{Version: tls.VersionTLS13, CurveID: tls.X25519})
	if !tlsseen.IsRequireError(err) || !strings.Contains(err.Error(), tlsseen.DatabaseEnv) {
		t.Fatalf("classical group with the policy on: %v", err)
	}
	if err := cfg.ConnConfig.TLSConfig.VerifyConnection(tls.ConnectionState{Version: tls.VersionTLS13, CurveID: tls.X25519MLKEM768}); err != nil {
		t.Fatalf("hybrid group: %v", err)
	}
}
