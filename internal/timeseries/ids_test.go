package timeseries

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestIDOrderFollowsTime(t *testing.T) {
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	var prev uuid.UUID
	for i := 0; i < 1000; i++ {
		at := base.Add(time.Duration(i) * time.Millisecond)
		id := NewID(at)
		if id.Version() != 7 || id.Variant() != uuid.RFC4122 {
			t.Fatalf("id %s is not a UUIDv7", id)
		}
		if !TimeOf(id).Equal(at) {
			t.Fatalf("TimeOf(%s) = %s, want %s", id, TimeOf(id), at)
		}
		if floor := Floor(at); bytes.Compare(floor[:], id[:]) > 0 {
			t.Fatalf("Floor(%s) sorts after the id %s", at, id)
		}
		if next := Floor(at.Add(time.Millisecond)); bytes.Compare(id[:], next[:]) >= 0 {
			t.Fatalf("the id %s sorts at or after the next millisecond", id)
		}
		if i > 0 && bytes.Compare(prev[:], id[:]) >= 0 {
			t.Fatalf("ids out of time order: %s then %s", prev, id)
		}
		prev = id
	}
	// Microseconds are dropped: the id carries milliseconds.
	at := base.Add(1500 * time.Microsecond)
	if got := TimeOf(NewID(at)); !got.Equal(base.Add(time.Millisecond)) {
		t.Fatalf("TimeOf = %s", got)
	}
}

func TestIDForUsesSeventyFourBits(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var ones [10]byte
	for i := range ones {
		ones[i] = 0xff
	}
	id := IDFor(at, ones)
	if id.Version() != 7 || id.Variant() != uuid.RFC4122 {
		t.Fatalf("version and variant bits were overwritten: %s", id)
	}
	if IDFor(at, [10]byte{}) != Floor(at) {
		t.Fatal("zero random bits are not the floor")
	}
}

func TestIDForSeriesIsDeterministic(t *testing.T) {
	at := time.Date(2026, 5, 4, 3, 2, 1, 0, time.UTC)
	a := IDForSeries(at, []any{json.RawMessage(`"device-1"`), nil})
	if b := IDForSeries(at.Add(300*time.Microsecond), []any{json.RawMessage(`"device-1"`), json.RawMessage(`null`)}); a != b {
		t.Fatal("the same millisecond and series give different ids")
	}
	if !TimeOf(a).Equal(at) {
		t.Fatalf("TimeOf = %s", TimeOf(a))
	}
	for _, other := range [][]any{
		{json.RawMessage(`"device-2"`), nil},
		{nil, json.RawMessage(`"device-1"`)},
		{json.RawMessage(`"device-1"`)},
		{"device-1", nil},
	} {
		if IDForSeries(at, other) == a {
			t.Fatalf("series %v gives the same id", other)
		}
	}
	if IDForSeries(at.Add(time.Millisecond), []any{json.RawMessage(`"device-1"`), nil}) == a {
		t.Fatal("another millisecond gives the same id")
	}
}

func TestCheckTimeRange(t *testing.T) {
	now := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		at time.Time
		ok bool
	}{
		{time.Unix(0, 0), true},
		{time.Unix(0, 0).Add(-time.Millisecond), false},
		{now.AddDate(0, 0, 730), true},
		{now.AddDate(0, 0, 731), false},
		{now.AddDate(-30, 0, 0), true},
	} {
		err := CheckTime(c.at, now, 730)
		if (err == nil) != c.ok {
			t.Fatalf("CheckTime(%s) = %v", c.at, err)
		}
		if err != nil && err.Error() != "The time must be between 1970 and 2028-12-05." {
			t.Fatalf("message %q", err)
		}
	}
}
