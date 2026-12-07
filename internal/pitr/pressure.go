package pitr

import (
	"fmt"

	"github.com/Delogon/deskdb/internal/diskguard"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Backpressure (docs/PITR.md, "Deliberate chain break"): availability wins
// over the recovery point. When the spool fills up or a disk runs low, the
// app writes PAUSED and the archive command drops WAL segments instead of
// keeping them, so that PostgreSQL never stops for a full disk because of
// archiving. The chain breaks; the next verified base backup starts a new one.
const (
	// pauseShare of the spool cap pauses archiving.
	pauseShare = 0.75
	// resumeShare: archiving resumes below it, and only when no disk is low.
	resumeShare = 0.50
	// spoolVolumeShare caps the spool at this share of its volume.
	spoolVolumeShare = 0.05
)

// PressureInput is what the decision looks at.
type PressureInput struct {
	// SpoolBytes is what the spool holds; Cap its limit.
	SpoolBytes, Cap int64
	// SpoolLevel is the disk guard's level of the spool's volume, and
	// DatabaseLevel of PostgreSQL's (LevelOK when it cannot be seen).
	SpoolLevel, DatabaseLevel diskguard.Level
	// Paused is true while PAUSED exists.
	Paused bool
}

// Decision is what to do.
type Decision struct {
	Pause  bool
	Reason string
}

// EffectiveCap is the spool's limit: the configured cap, but at most a
// twentieth of the volume it lives on (when that is known).
func EffectiveCap(configured, volumeTotal int64) int64 {
	if volumeTotal > 0 {
		if v := int64(float64(volumeTotal) * spoolVolumeShare); v < configured {
			return max(v, SegmentSize*4)
		}
	}
	return configured
}

// Decide applies the rule: pause at 75% of the cap or when a disk is at
// warning or worse; resume only when the spool is under half the cap and the
// disks are fine again.
func Decide(in PressureInput) Decision {
	low := max(in.SpoolLevel, in.DatabaseLevel)
	if !in.Paused {
		switch {
		case in.Cap > 0 && float64(in.SpoolBytes) >= pauseShare*float64(in.Cap):
			return Decision{Pause: true, Reason: fmt.Sprintf("spool at %s of %s", kernel.HumanBytes(in.SpoolBytes), kernel.HumanBytes(in.Cap))}
		case in.SpoolLevel >= diskguard.LevelWarning:
			return Decision{Pause: true, Reason: "disk guard " + in.SpoolLevel.String() + " for the WAL spool's volume"}
		case in.DatabaseLevel >= diskguard.LevelWarning:
			return Decision{Pause: true, Reason: "disk guard " + in.DatabaseLevel.String() + " for PostgreSQL's volume"}
		}
		return Decision{}
	}
	if low == diskguard.LevelOK && (in.Cap <= 0 || float64(in.SpoolBytes) < resumeShare*float64(in.Cap)) {
		return Decision{}
	}
	return Decision{Pause: true, Reason: "still under pressure"}
}
