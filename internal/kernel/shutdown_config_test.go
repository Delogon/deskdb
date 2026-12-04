package kernel

import (
	"testing"
	"time"
)

func TestShutdownDelayConfig(t *testing.T) {
	base := []string{
		"DESKDB_DATABASE_URL=postgres://user:pass@127.0.0.1:5432/db",
		"DESKDB_PUBLIC_ORIGIN=https://db.example.org",
	}
	cfg, err := FromEnviron(base)
	if err != nil || cfg.ShutdownDelay != 5*time.Second {
		t.Fatalf("default delay %v, err %v, want 5s", cfg.ShutdownDelay, err)
	}
	cfg, err = FromEnviron(append(base, "DESKDB_SHUTDOWN_DELAY=0"))
	if err != nil || cfg.ShutdownDelay != 0 {
		t.Fatalf("delay 0: %v, err %v", cfg.ShutdownDelay, err)
	}
	cfg, err = FromEnviron(append(base, "DESKDB_SHUTDOWN_DELAY=2s"))
	if err != nil || cfg.ShutdownDelay != 2*time.Second {
		t.Fatalf("delay 2s: %v, err %v", cfg.ShutdownDelay, err)
	}
	for _, bad := range []string{"DESKDB_SHUTDOWN_DELAY=-1s", "DESKDB_SHUTDOWN_DELAY=soon"} {
		if _, err := FromEnviron(append(base, bad)); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}
