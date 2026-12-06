package tablehealth

import "time"

// Thresholds of table.stale_statistics. Variables so that tests can move them.
var (
	// staleMinRows is the smallest table whose statistics matter.
	staleMinRows int64 = 1000
	// staleChangeShare is the share of rows changed since the last analyze
	// from which the statistics are out of date, with staleMinChanged as the
	// least number of changes and staleAge as the least age of the analyze.
	staleChangeShare       = 0.5
	staleMinChanged  int64 = 10_000
	staleAge               = 7 * 24 * time.Hour
)

// staleStatisticsSource is table.stale_statistics: the planner's statistics
// of the table were never gathered, or most of the table changed since. The
// planner then guesses wrong, and views that filter or sort get slow for no
// visible reason.
type staleStatisticsSource struct{}

func (staleStatisticsSource) Kind() string { return "table.stale_statistics" }

func (staleStatisticsSource) Check(s Snapshot, f Facts) []Finding {
	if s.Rows < staleMinRows {
		return nil
	}
	ev := map[string]any{"rows": s.Rows, "changedSinceAnalyze": f.ModSinceAnalyze}
	switch {
	case f.LastAnalyze == nil:
		ev["lastAnalyze"] = nil
		ev["reason"] = "never"
	case float64(f.ModSinceAnalyze) >= staleChangeShare*float64(s.Rows) &&
		f.ModSinceAnalyze >= staleMinChanged && f.Now.Sub(*f.LastAnalyze) >= staleAge:
		ev["lastAnalyze"] = f.LastAnalyze.UTC().Format(time.RFC3339)
		ev["reason"] = "changed"
	default:
		return nil
	}
	return []Finding{{Kind: "table.stale_statistics", Severity: Advice, Evidence: ev}}
}
