package db

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// A base restored from an archive of an older layout runs the layout steps on
// that base only; a newer one is refused (M4 review D9).
func TestUpgradeBaseLayout(t *testing.T) {
	scope := LayoutScope{Base: uuid.New(), Schema: "b_test"}
	var ran []int
	steps := []layoutStep{
		func(_ context.Context, _ pgx.Tx, s LayoutScope) error {
			if s != scope {
				t.Errorf("step 2 got scope %+v", s)
			}
			ran = append(ran, 2)
			return nil
		},
		func(_ context.Context, _ pgx.Tx, s LayoutScope) error {
			ran = append(ran, 3)
			return nil
		},
	}
	for _, tc := range []struct {
		from int
		want []int
	}{{0, []int{2, 3}}, {1, []int{2, 3}}, {2, []int{3}}, {3, nil}} {
		ran = nil
		if err := upgradeBaseLayout(context.Background(), nil, steps, 3, tc.from, scope); err != nil {
			t.Fatalf("from %d: %v", tc.from, err)
		}
		if len(ran) != len(tc.want) {
			t.Fatalf("from %d ran steps %v, want %v", tc.from, ran, tc.want)
		}
		for i := range ran {
			if ran[i] != tc.want[i] {
				t.Fatalf("from %d ran steps %v, want %v", tc.from, ran, tc.want)
			}
		}
	}
	if err := upgradeBaseLayout(context.Background(), nil, steps, 3, 4, scope); !errors.Is(err, ErrLayoutNewer) {
		t.Fatalf("a newer archive layout: %v", err)
	}
	boom := errors.New("boom")
	steps[1] = func(context.Context, pgx.Tx, LayoutScope) error { return boom }
	if err := upgradeBaseLayout(context.Background(), nil, steps, 3, 1, scope); !errors.Is(err, boom) {
		t.Fatalf("a failing step: %v", err)
	}
}
