package search

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/auth"
)

// Making room in the token map must not reset the hourly cap of a token that
// searched in the current hour.
func TestMeaningTokenMapKeepsTheCurrentHour(t *testing.T) {
	now := time.Unix(10*3600+5, 0)
	m := NewMeaning(MeaningOptions{Now: func() time.Time { return now }})
	m.SetLimits(1000, 2)
	tok := auth.Actor{UserID: uuid.New(), TokenID: uuid.New()}
	ctx := context.Background()
	for range 2 {
		if _, ok := m.allow(ctx, tok); !ok {
			t.Fatal("refused below the cap")
		}
	}
	for range 10_001 {
		m.tokens[uuid.New()] = &tokenHour{hour: 3}
	}
	other := auth.Actor{UserID: uuid.New(), TokenID: uuid.New()}
	if _, ok := m.allow(ctx, other); !ok {
		t.Fatal("a new token was refused")
	}
	if len(m.tokens) > 3 {
		t.Fatalf("%d entries left; the ones of past hours should be gone", len(m.tokens))
	}
	if _, ok := m.allow(ctx, tok); ok {
		t.Fatal("the hourly cap of a token that searched this hour was reset")
	}
}
