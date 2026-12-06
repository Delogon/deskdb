package tablehealth

import "time"

// Thresholds of table.bloat. Variables so that tests can move them.
var (
	// bloatMinDead is the fewest dead rows worth a word.
	bloatMinDead int64 = 1000
	// bloatAdviceRatio and bloatAttentionRatio are the dead shares from which
	// the finding is advice and attention. PostgreSQL's autovacuum starts at
	// a fifth of the rows by default, so a table above that has been waiting.
	bloatAdviceRatio    = 0.2
	bloatAttentionRatio = 0.5
	// bloatAutovacuumFresh is how recently an autovacuum must have finished
	// for the table to count as being looked after.
	bloatAutovacuumFresh = time.Hour
)

// bloatSource is table.bloat: many dead rows (deleted or replaced versions
// of records not yet cleaned up) and autovacuum not keeping up. Dead rows
// make scans slower and the table bigger than its records need.
type bloatSource struct{}

func (bloatSource) Kind() string { return "table.bloat" }

func (bloatSource) Check(s Snapshot, f Facts) []Finding {
	live, dead := s.Rows, f.DeadRows
	if dead < bloatMinDead || s.DeadRatio < bloatAdviceRatio {
		return nil
	}
	if f.LastAutovacuum != nil && f.Now.Sub(*f.LastAutovacuum) < bloatAutovacuumFresh {
		return nil // autovacuum is working on it
	}
	sev := Advice
	if s.DeadRatio >= bloatAttentionRatio {
		sev = Attention
	}
	ev := map[string]any{
		"deadRows":  dead,
		"liveRows":  live,
		"deadRatio": round3(s.DeadRatio),
		"bytes":     f.TotalBytes,
	}
	if f.LastAutovacuum != nil {
		ev["lastAutovacuum"] = f.LastAutovacuum.UTC().Format(time.RFC3339)
	} else {
		ev["lastAutovacuum"] = nil
	}
	return []Finding{{Kind: "table.bloat", Severity: sev, Evidence: ev}}
}

func round3(v float64) float64 { return float64(int64(v*1000+0.5)) / 1000 }
