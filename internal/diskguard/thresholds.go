package diskguard

import "github.com/Delogon/deskdb/internal/kernel"

// Level is how much room a volume, or the instance, has left.
type Level int

// The levels, from best to worst.
const (
	LevelOK Level = iota
	// LevelWarning: below the warning line. An alert is raised.
	LevelWarning
	// LevelCritical: below the critical line. The instance is read-only.
	LevelCritical
)

// String is the level's name as the API shows it.
func (l Level) String() string {
	switch l {
	case LevelWarning:
		return "warning"
	case LevelCritical:
		return "critical"
	}
	return "ok"
}

// Lines are the two thresholds of one volume, in bytes of free space.
type Lines struct {
	Warning  int64
	Critical int64
}

// line is the smaller of a share of the volume and a byte figure: free space
// below it counts as "low". See kernel.DiskGuardConfig.
func line(total int64, percent float64, bytes int64) int64 {
	share := int64(float64(total) * percent / 100)
	return min(share, bytes)
}

// LinesFor computes the thresholds of a volume of the given size.
func LinesFor(c kernel.DiskGuardConfig, total int64) Lines {
	l := Lines{
		Warning:  line(total, c.WarnPercent, c.WarnBytes),
		Critical: line(total, c.CriticalPercent, c.CriticalBytes),
	}
	l.Critical = min(l.Critical, l.Warning)
	return l
}

// LevelOf judges free space against the lines.
func (l Lines) LevelOf(free int64) Level {
	switch {
	case free < l.Critical:
		return LevelCritical
	case free < l.Warning:
		return LevelWarning
	}
	return LevelOK
}

// BallastSize is the size of the ballast on a volume of the given size: what
// the profile and the setting ask for, but never more than 5% of the volume.
func BallastSize(c kernel.DiskGuardConfig, p kernel.Profile, total int64) int64 {
	want := c.BallastTarget(p)
	return max(0, min(want, int64(float64(total)*kernel.BallastMaxShare)))
}
