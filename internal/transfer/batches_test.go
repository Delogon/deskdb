package transfer

import (
	"errors"
	"slices"
	"testing"
)

func TestInBatches(t *testing.T) {
	items := []int{1, 2, 3, 4, 5}
	var calls [][]int
	record := func(b []int) (int, error) {
		calls = append(calls, slices.Clone(b))
		return len(b), nil
	}

	n, err := inBatches(items, 2, record)
	if err != nil || n != 5 || len(calls) != 3 || !slices.Equal(calls[2], []int{5}) {
		t.Fatalf("size 2: n=%d err=%v calls=%v", n, err, calls)
	}
	for _, size := range []int{0, -1, 5, 9} {
		calls = nil
		n, err = inBatches(items, size, record)
		if err != nil || n != 5 || len(calls) != 1 {
			t.Fatalf("size %d: n=%d err=%v calls=%v", size, n, err, calls)
		}
	}
	calls = nil
	if n, err = inBatches(nil, 2, record); err != nil || n != 0 || len(calls) != 0 {
		t.Fatalf("no items: n=%d err=%v calls=%v", n, err, calls)
	}

	boom := errors.New("boom")
	calls = nil
	n, err = inBatches(items, 2, func(b []int) (int, error) {
		if len(calls) == 1 {
			return 0, boom
		}
		return record(b)
	})
	if !errors.Is(err, boom) || n != 2 {
		t.Fatalf("a failing batch stops the rest: n=%d err=%v", n, err)
	}
}
