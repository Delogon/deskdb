package kernel

import "testing"

func TestLargeRowsByProfile(t *testing.T) {
	for p, want := range map[Profile]int64{
		ProfileStandard: 1_000_000,
		ProfileMini:     500_000,
		ProfilePi:       250_000,
		"unknown":       1_000_000,
	} {
		if got := LargeRows(p); got != want {
			t.Errorf("LargeRows(%q) = %d, want %d", p, got, want)
		}
	}
}
