package kernel

import "testing"

func TestBackfillThresholdConfig(t *testing.T) {
	base := []string{
		"DESKDB_DATABASE_URL=postgres://user:pass@127.0.0.1:5432/db",
		"DESKDB_PUBLIC_ORIGIN=https://db.example.org",
	}
	cfg, err := FromEnviron(base)
	if err != nil || cfg.BackfillThreshold != DefaultBackfillThreshold {
		t.Fatalf("default threshold = %d, %v; want %d", cfg.BackfillThreshold, err, DefaultBackfillThreshold)
	}
	cfg, err = FromEnviron(append(base, "DESKDB_BACKFILL_THRESHOLD=250"))
	if err != nil || cfg.BackfillThreshold != 250 {
		t.Fatalf("threshold = %d, %v; want 250", cfg.BackfillThreshold, err)
	}
	for _, bad := range []string{"many", "0", "-5"} {
		if _, err := FromEnviron(append(base, "DESKDB_BACKFILL_THRESHOLD="+bad)); err == nil {
			t.Errorf("DESKDB_BACKFILL_THRESHOLD=%s was accepted", bad)
		}
	}
}
