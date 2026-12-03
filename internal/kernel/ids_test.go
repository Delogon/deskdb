package kernel

import (
	"bytes"
	"testing"

	"github.com/google/uuid"
)

func TestNewIDsAreInIncreasingOrderAndWellFormed(t *testing.T) {
	// Far more than fit in a millisecond, so many pairs are made in the same
	// one and have to be put in order by counting on.
	const n = 5000
	ids := NewIDs(n)
	seen := make(map[uuid.UUID]bool, n)
	for i, id := range ids {
		if id.Version() != 7 {
			t.Fatalf("id %d is of version %d, want 7", i, id.Version())
		}
		if seen[id] {
			t.Fatalf("id %d was handed out twice: %s", i, id)
		}
		seen[id] = true
		if i > 0 && bytes.Compare(ids[i-1][:], id[:]) >= 0 {
			t.Fatalf("id %d (%s) does not sort after id %d (%s)", i, id, i-1, ids[i-1])
		}
	}
}

func TestCountOnKeepsTheVersionAndTheVariant(t *testing.T) {
	// The last id of a millisecond: the random part is all ones below the
	// variant bit, so counting on moves into the next millisecond and keeps
	// the version nibble and the variant bits.
	last := uuid.MustParse("0192f0d0-7a1f-7fff-bfff-ffffffffffff")
	next := countOn(last)
	if got, want := next.String(), "0192f0d0-7a20-7000-8000-000000000000"; got != want {
		t.Fatalf("the id after %s is %s, want %s", last, got, want)
	}
	if next.Version() != 7 || next[8]&0xc0 != 0x80 {
		t.Fatalf("counting on changed the version or the variant: %s", next)
	}
	// Any other id counts on in its last byte only.
	id := uuid.MustParse("0192f0d0-7a1f-7f2e-9d43-1b4f8de0c6a1")
	if got := countOn(id).String(); got != "0192f0d0-7a1f-7f2e-9d43-1b4f8de0c6a2" {
		t.Fatalf("the id after %s is %s", id, got)
	}
	// Counting on carries through the random part: the low six bits of byte 8
	// are all ones here, so byte 7 takes the carry and the variant stays.
	id = uuid.MustParse("0192f0d0-7a1f-7f00-bfff-ffffffffffff")
	if got := countOn(id).String(); got != "0192f0d0-7a1f-7f01-8000-000000000000" {
		t.Fatalf("the id after %s is %s", id, got)
	}
}
