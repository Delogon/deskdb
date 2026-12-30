package blocks

import "testing"

func TestPeriodsAcrossBoundaries(t *testing.T) {
	for _, c := range []struct {
		today, period     string
		current, previous [2]string
	}{
		{"2026-03-01", "day", [2]string{"2026-03-01", "2026-03-01"}, [2]string{"2026-02-28", "2026-02-28"}},
		// A Sunday belongs to the week that began in the month before.
		{"2026-03-01", "week", [2]string{"2026-02-23", "2026-03-01"}, [2]string{"2026-02-16", "2026-02-22"}},
		{"2026-03-31", "month", [2]string{"2026-03-01", "2026-03-31"}, [2]string{"2026-02-01", "2026-02-28"}},
		{"2026-01-15", "month", [2]string{"2026-01-01", "2026-01-31"}, [2]string{"2025-12-01", "2025-12-31"}},
		{"2026-02-10", "quarter", [2]string{"2026-01-01", "2026-03-31"}, [2]string{"2025-10-01", "2025-12-31"}},
		{"2024-12-31", "year", [2]string{"2024-01-01", "2024-12-31"}, [2]string{"2023-01-01", "2023-12-31"}},
	} {
		current, previous, err := periods(c.today, c.period)
		if err != nil || current != c.current || previous != c.previous {
			t.Errorf("%s %s: %v %v %v, want %v %v", c.today, c.period, current, previous, err, c.current, c.previous)
		}
	}
}
