package partition

import (
	"bytes"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestFloorIsTheLowestUUIDv7OfItsMillisecond(t *testing.T) {
	at := time.Date(2026, 3, 1, 12, 30, 15, 123_456_789, time.UTC)
	f := Floor(at)
	if f.Version() != 7 || f.Variant() != uuid.RFC4122 {
		t.Fatalf("version %d variant %v", f.Version(), f.Variant())
	}
	if got := TimeOf(f); !got.Equal(at.Truncate(time.Millisecond)) {
		t.Fatalf("TimeOf(Floor) = %s", got)
	}
	if f.String() != "019ca960-bc53-7000-8000-000000000000" {
		t.Fatalf("Floor = %s", f)
	}
	// Every UUIDv7 of that millisecond sorts at or after it, and before the
	// floor of the next millisecond.
	next := Floor(at.Add(time.Millisecond))
	for range 1000 {
		u := uuid.Must(uuid.NewV7())
		u[0], u[1], u[2], u[3], u[4], u[5] = f[0], f[1], f[2], f[3], f[4], f[5]
		if bytes.Compare(u[:], f[:]) < 0 || bytes.Compare(u[:], next[:]) >= 0 {
			t.Fatalf("%s is outside [%s, %s)", u, f, next)
		}
	}
}

func TestFloorOrderIsTimeOrder(t *testing.T) {
	base := time.Date(1999, 12, 31, 23, 59, 59, 0, time.UTC)
	prev := Floor(base)
	for _, step := range []time.Duration{time.Millisecond, time.Second, time.Hour, 24 * time.Hour, 40 * 24 * time.Hour, 10 * 365 * 24 * time.Hour} {
		base = base.Add(step)
		cur := Floor(base)
		if bytes.Compare(prev[:], cur[:]) >= 0 {
			t.Fatalf("Floor(%s) = %s does not sort after %s", base, cur, prev)
		}
		prev = cur
	}
	now := time.Now()
	u := uuid.Must(uuid.NewV7())
	if d := TimeOf(u).Sub(now); d < -time.Second || d > time.Second {
		t.Fatalf("TimeOf(a new UUIDv7) is %s away from now", d)
	}
}
