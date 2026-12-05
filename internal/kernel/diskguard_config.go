package kernel

import (
	"strconv"
)

// DiskGuardConfig holds the disk-full guard's settings (M5-S08,
// docs/OPERATIONS.md "Disk full").
//
// A volume is "below a line" when its free space is smaller than the line's
// size. A line is given twice, as a share of the volume and as a number of
// bytes, and the SMALLER of the two applies: a large volume is judged by the
// byte figure (a 2 TB disk is not "low" at 200 GB free), a small one by the
// percentage (a 4 GB card is not in trouble from the first byte because the
// byte figure is larger than the card itself). The critical line is never
// above the warning line.
type DiskGuardConfig struct {
	// Enabled is DESKDB_DISK_GUARD. On by default.
	Enabled bool
	// WarnPercent and WarnBytes make the warning line: below it an alert is
	// raised. Defaults 10 and 2 GiB.
	WarnPercent float64
	WarnBytes   int64
	// CriticalPercent and CriticalBytes make the critical line: below it the
	// instance is read-only. Defaults 5 and 500 MiB.
	CriticalPercent float64
	CriticalBytes   int64
	// BallastBytes is DESKDB_DISK_BALLAST_BYTES: the size of the ballast
	// file. Zero means none. When unset, the profile decides (256 MiB on pi,
	// 1 GiB otherwise); the size never exceeds 5% of the volume either way.
	BallastBytes int64
	// BallastSet is true when DESKDB_DISK_BALLAST_BYTES was given.
	BallastSet bool
}

// Disk guard defaults.
const (
	DefaultDiskWarnPercent     = 10
	DefaultDiskWarnBytes       = 2 << 30
	DefaultDiskCriticalPercent = 5
	DefaultDiskCriticalBytes   = 500 << 20
	// BallastMaxShare is the largest part of a volume the ballast may take.
	BallastMaxShare = 0.05
)

// DefaultDiskGuard is the guard's configuration when nothing is set.
func DefaultDiskGuard() DiskGuardConfig {
	return DiskGuardConfig{
		Enabled:     true,
		WarnPercent: DefaultDiskWarnPercent, WarnBytes: DefaultDiskWarnBytes,
		CriticalPercent: DefaultDiskCriticalPercent, CriticalBytes: DefaultDiskCriticalBytes,
	}
}

// BallastTarget is the wanted size of the ballast for a profile, before the
// share of the volume is applied.
func (c DiskGuardConfig) BallastTarget(p Profile) int64 {
	if c.BallastSet {
		return c.BallastBytes
	}
	if p == ProfilePi {
		return 256 << 20
	}
	return 1 << 30
}

var diskGuardKeys = []string{
	"DESKDB_DISK_GUARD", "DESKDB_DISK_WARN_PERCENT", "DESKDB_DISK_WARN_BYTES",
	"DESKDB_DISK_CRITICAL_PERCENT", "DESKDB_DISK_CRITICAL_BYTES", "DESKDB_DISK_BALLAST_BYTES",
}

func readDiskGuardConfig(cfg *DiskGuardConfig, get func(string) (string, bool), bad func(string, string)) {
	*cfg = DefaultDiskGuard()
	if v, ok := get("DESKDB_DISK_GUARD"); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			bad("DESKDB_DISK_GUARD", "must be true or false")
		} else {
			cfg.Enabled = b
		}
	}
	percent := func(key string, into *float64) {
		v, ok := get(key)
		if !ok {
			return
		}
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f <= 0 || f >= 50 {
			bad(key, "must be a percentage above 0 and below 50, such as 10")
			return
		}
		*into = f
	}
	size := func(key string, into *int64) {
		v, ok := get(key)
		if !ok {
			return
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1 {
			bad(key, "must be a number of bytes, 1 or more")
			return
		}
		*into = n
	}
	percent("DESKDB_DISK_WARN_PERCENT", &cfg.WarnPercent)
	size("DESKDB_DISK_WARN_BYTES", &cfg.WarnBytes)
	percent("DESKDB_DISK_CRITICAL_PERCENT", &cfg.CriticalPercent)
	size("DESKDB_DISK_CRITICAL_BYTES", &cfg.CriticalBytes)
	if v, ok := get("DESKDB_DISK_BALLAST_BYTES"); ok {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			bad("DESKDB_DISK_BALLAST_BYTES", "must be a number of bytes, 0 for no ballast")
		} else {
			cfg.BallastBytes, cfg.BallastSet = n, true
		}
	}
	if cfg.CriticalPercent > cfg.WarnPercent {
		bad("DESKDB_DISK_CRITICAL_PERCENT", "must not be larger than DESKDB_DISK_WARN_PERCENT")
	}
	if cfg.CriticalBytes > cfg.WarnBytes {
		bad("DESKDB_DISK_CRITICAL_BYTES", "must not be larger than DESKDB_DISK_WARN_BYTES")
	}
}
