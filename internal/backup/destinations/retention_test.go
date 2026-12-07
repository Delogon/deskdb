package destinations

import (
	"slices"
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		panic(err)
	}
	return t
}

func kept(r Retention, times ...string) []int {
	var ts []time.Time
	for _, s := range times {
		ts = append(ts, at(s))
	}
	var out []int
	for i, k := range r.Keep(ts) {
		if k {
			out = append(out, i)
		}
	}
	return out
}

func TestRetentionRules(t *testing.T) {
	// Newest first: two on Dec 4, one each on Dec 3, 2 and Nov 30, one on Nov 12, Oct 5.
	times := []string{
		"2026-12-04 20:00", "2026-12-04 08:00", "2026-12-03 08:00", "2026-12-02 08:00",
		"2026-11-30 08:00", "2026-11-12 08:00", "2026-10-05 08:00",
	}
	for name, tc := range map[string]struct {
		r    Retention
		want []int
	}{
		"nothing set keeps everything": {Retention{}, []int{0, 1, 2, 3, 4, 5, 6}},
		"last":                         {Retention{Last: 3}, []int{0, 1, 2}},
		"daily keeps one per day":      {Retention{Daily: 3}, []int{0, 2, 3}},
		"weekly keeps one per week":    {Retention{Weekly: 2}, []int{0, 5}},
		"monthly keeps one per month":  {Retention{Monthly: 3}, []int{0, 4, 6}},
		"rules add up":                 {Retention{Last: 1, Daily: 2, Monthly: 3}, []int{0, 2, 4, 6}},
	} {
		if got := kept(tc.r, times...); !slices.Equal(got, tc.want) {
			t.Errorf("%s: kept %v, want %v", name, got, tc.want)
		}
	}
	if got := kept(Retention{Weekly: 1}, times[2:]...); !slices.Equal(got, []int{0}) {
		t.Errorf("a single archive: %v", got)
	}
	if got := kept(Retention{Last: 2}); len(got) != 0 {
		t.Errorf("no archives: %v", got)
	}
}

func TestRetentionWeeksFollowISOWeeks(t *testing.T) {
	// Sunday Dec 6 and Monday Dec 7, 2026 are in different ISO weeks;
	// Mon Dec 7 and Sat Dec 12 are in the same one.
	got := kept(Retention{Weekly: 5}, "2026-12-12 08:00", "2026-12-07 08:00", "2026-12-06 08:00")
	if !slices.Equal(got, []int{0, 2}) {
		t.Fatalf("kept %v", got)
	}
}
