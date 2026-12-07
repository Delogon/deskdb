package destinations

import (
	"fmt"
	"time"
)

// Retention says which archives to keep: the newest Last, plus the newest of
// each of the last Daily days, Weekly ISO weeks and Monthly months that have
// an archive (UTC). An archive that any rule keeps is kept. All four zero
// keeps everything.
type Retention struct {
	Last, Daily, Weekly, Monthly int
}

// Unlimited reports whether nothing is ever pruned.
func (r Retention) Unlimited() bool {
	return r.Last <= 0 && r.Daily <= 0 && r.Weekly <= 0 && r.Monthly <= 0
}

// Keep returns, for archives made at the given times, newest first, which
// ones to keep. The newest archive is always kept: pruning never leaves a
// target without a backup.
func (r Retention) Keep(times []time.Time) []bool {
	keep := make([]bool, len(times))
	if r.Unlimited() {
		for i := range keep {
			keep[i] = true
		}
		return keep
	}
	if len(keep) > 0 {
		keep[0] = true
	}
	for i := 0; i < len(times) && i < r.Last; i++ {
		keep[i] = true
	}
	bucket := func(limit int, key func(time.Time) string) {
		seen := map[string]bool{}
		for i, t := range times {
			if len(seen) >= limit {
				return
			}
			k := key(t.UTC())
			if !seen[k] {
				seen[k] = true
				keep[i] = true // the newest of its bucket, as the list is newest first
			}
		}
	}
	bucket(r.Daily, func(t time.Time) string { return t.Format("2006-01-02") })
	bucket(r.Weekly, func(t time.Time) string {
		y, w := t.ISOWeek()
		return fmt.Sprintf("%d-W%02d", y, w)
	})
	bucket(r.Monthly, func(t time.Time) string { return t.Format("2006-01") })
	return keep
}
