package tablehealth

import "math"

// Thresholds of disk.growth. Variables so that tests can move them.
var (
	// diskAdviceDays and diskAttentionDays are the days to the disk guard
	// below which the finding is advice and attention.
	diskAdviceDays     = 90.0
	diskAttentionDays  = 14.0
	diskMinBytesPerDay = int64(1 << 20)
)

// diskGrowthSource is disk.growth: at the rate this table has grown over the
// last weeks, the database volume reaches the disk guard's critical line
// (below which the instance turns read-only) in n days. Each table is judged
// by its own growth against all the room there is, so several tables may
// name the same room.
type diskGrowthSource struct{}

func (diskGrowthSource) Kind() string { return "disk.growth" }

func (diskGrowthSource) Check(s Snapshot, f Facts) []Finding {
	if !f.HasHistory || !f.DiskRoomKnown || f.BytesPerDay < diskMinBytesPerDay {
		return nil
	}
	days := float64(max(f.DiskRoom, 0)) / float64(f.BytesPerDay)
	if days >= diskAdviceDays {
		return nil
	}
	sev := Advice
	if days < diskAttentionDays {
		sev = Attention
	}
	return []Finding{{Kind: "disk.growth", Severity: sev, Evidence: map[string]any{
		"bytesPerDay": f.BytesPerDay,
		"roomBytes":   max(f.DiskRoom, 0),
		"days":        int64(math.Floor(days)),
		"basedOnDays": int64(f.DaysOfHistory),
	}}}
}
