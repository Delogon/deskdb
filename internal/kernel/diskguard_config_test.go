package kernel

import (
	"strings"
	"testing"
)

func diskEnv(extra ...string) []string {
	return append([]string{"DESKDB_DATABASE_URL=postgres://x@localhost/x", "DESKDB_ENV=development"}, extra...)
}

func TestDiskGuardDefaults(t *testing.T) {
	cfg, err := FromEnviron(diskEnv())
	if err != nil {
		t.Fatal(err)
	}
	g := cfg.DiskGuard
	if !g.Enabled || g.WarnPercent != 10 || g.WarnBytes != 2<<30 || g.CriticalPercent != 5 || g.CriticalBytes != 500<<20 || g.BallastSet {
		t.Fatalf("defaults: %+v", g)
	}
	if g.BallastTarget(ProfilePi) != 256<<20 || g.BallastTarget(ProfileStandard) != 1<<30 || g.BallastTarget(ProfileMini) != 1<<30 {
		t.Fatal("ballast by profile")
	}
}

func TestDiskGuardSettings(t *testing.T) {
	cfg, err := FromEnviron(diskEnv("DESKDB_DISK_WARN_PERCENT=20", "DESKDB_DISK_WARN_BYTES=1000", "DESKDB_DISK_CRITICAL_PERCENT=2.5",
		"DESKDB_DISK_CRITICAL_BYTES=100", "DESKDB_DISK_BALLAST_BYTES=0", "DESKDB_DISK_GUARD=false"))
	if err != nil {
		t.Fatal(err)
	}
	g := cfg.DiskGuard
	if g.Enabled || g.WarnPercent != 20 || g.WarnBytes != 1000 || g.CriticalPercent != 2.5 || g.CriticalBytes != 100 || !g.BallastSet || g.BallastTarget(ProfileStandard) != 0 {
		t.Fatalf("settings: %+v", g)
	}
	for _, bad := range [][]string{
		{"DESKDB_DISK_WARN_PERCENT=0"}, {"DESKDB_DISK_WARN_PERCENT=60"}, {"DESKDB_DISK_WARN_BYTES=-1"}, {"DESKDB_DISK_BALLAST_BYTES=x"},
		{"DESKDB_DISK_GUARD=maybe"}, {"DESKDB_DISK_CRITICAL_PERCENT=20"}, {"DESKDB_DISK_CRITICAL_BYTES=999999999999"},
	} {
		if _, err := FromEnviron(diskEnv(bad...)); err == nil || !strings.Contains(err.Error(), "DESKDB_DISK_") {
			t.Errorf("%v: err %v", bad, err)
		}
	}
}
