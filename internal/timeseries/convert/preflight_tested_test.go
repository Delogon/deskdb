package convert

import (
	"testing"

	"github.com/Delogon/deskdb/internal/kernel"
)

// M7 review S10: the "beyond tested" note follows the sizes verified on the
// server's profile: 10 million standard records on standard, 1 million on pi.
func TestBeyondTestedFollowsTheProfile(t *testing.T) {
	for _, c := range []struct {
		p       kernel.Profile
		records int64
		want    bool
	}{
		{kernel.ProfileStandard, 10_000_000, false},
		{kernel.ProfileStandard, 10_000_001, true},
		{kernel.ProfilePi, 1_000_000, false},
		{kernel.ProfilePi, 1_000_001, true},
		{kernel.ProfilePi, 5_000_000, true},
		{kernel.ProfileMini, 2_000_000, true},
	} {
		if _, got := beyondTested(c.records, c.p); got != c.want {
			t.Errorf("%s, %d records: note %v, want %v", c.p, c.records, got, c.want)
		}
	}
	if n, _ := beyondTested(2_000_000, kernel.ProfilePi); n.Kind != "beyond_tested" {
		t.Errorf("note %+v", n)
	}
	if s := (&Service{}); s.profile() != kernel.ProfileStandard {
		t.Errorf("no profile: %s", s.profile())
	}
}
