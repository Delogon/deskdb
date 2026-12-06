package pitr

import (
	"slices"
	"time"
)

// Base is a verified base backup, as the catalogue or a listing knows it.
type Base struct {
	// Prefix is the common start of its object names.
	Prefix   string
	SysID    string
	Timeline uint32
	// StartSeg is the segment the backup starts in.
	StartSeg uint64
	// End is when the backup ended: the earliest moment it restores to.
	End  time.Time
	Size int64
}

// Segment is a shipped WAL segment.
type Segment struct {
	Timeline   uint32
	SegNo      uint64
	ArchivedAt time.Time
}

// Chain is a base backup and the WAL after it without a hole: a restore
// reaches every moment from From to To.
type Chain struct {
	Base Base `json:"-"`
	From time.Time
	To   time.Time
	// LastSeg is the last segment of the unbroken run after the base.
	LastSeg uint64
	// Segments counts the segments of the run.
	Segments int
	// Broken is true when segments exist after a hole: the WAL goes on, but
	// this chain cannot reach it.
	Broken bool
}

// BuildChains makes one chain per base backup of the given cluster. A chain
// stays on its base's timeline. Chains are ordered by From.
func BuildChains(bases []Base, segs []Segment) []Chain {
	byTL := map[uint32]map[uint64]time.Time{}
	maxSeg := map[uint32]uint64{}
	for _, s := range segs {
		m := byTL[s.Timeline]
		if m == nil {
			m = map[uint64]time.Time{}
			byTL[s.Timeline] = m
		}
		if old, ok := m[s.SegNo]; !ok || s.ArchivedAt.Before(old) {
			m[s.SegNo] = s.ArchivedAt
		}
		maxSeg[s.Timeline] = max(maxSeg[s.Timeline], s.SegNo)
	}
	out := make([]Chain, 0, len(bases))
	for _, b := range bases {
		c := Chain{Base: b, From: b.End, To: b.End}
		m := byTL[b.Timeline]
		n := b.StartSeg
		for {
			at, ok := m[n]
			if !ok {
				break
			}
			c.Segments++
			c.LastSeg = n
			if at.After(c.To) {
				c.To = at
			}
			n++
		}
		c.Broken = maxSeg[b.Timeline] > n && hasAfter(m, n)
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Chain) int { return a.From.Compare(b.From) })
	return out
}

func hasAfter(m map[uint64]time.Time, n uint64) bool {
	for k := range m {
		if k > n {
			return true
		}
	}
	return false
}

// Range is a span of time a restore reaches.
type Range struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// Ranges merges the chains into the spans a restore can reach, oldest first.
// Two chains that overlap or touch make one span.
func Ranges(chains []Chain) []Range {
	var out []Range
	for _, c := range chains {
		if c.To.Before(c.From) {
			continue
		}
		if n := len(out); n > 0 && !c.From.After(out[n-1].To) {
			if c.To.After(out[n-1].To) {
				out[n-1].To = c.To
			}
			continue
		}
		out = append(out, Range{From: c.From, To: c.To})
	}
	return out
}

// ChainFor picks the chain that restores to t: of those whose span holds t,
// the one with the newest base backup (the least WAL to replay). It returns
// false when no chain reaches t.
func ChainFor(chains []Chain, t time.Time) (Chain, bool) {
	var best Chain
	found := false
	for _, c := range chains {
		if t.Before(c.From) || t.After(c.To) {
			continue
		}
		if !found || c.From.After(best.From) {
			best, found = c, true
		}
	}
	return best, found
}

// Nearest returns the reachable moments closest to t on either side, for an
// error message: the end of the last span before t and the start of the
// first span after it. Either may be zero.
func Nearest(ranges []Range, t time.Time) (before, after time.Time) {
	for _, r := range ranges {
		if !r.To.After(t) {
			before = r.To
		}
		if r.From.After(t) && after.IsZero() {
			after = r.From
		}
	}
	return before, after
}
