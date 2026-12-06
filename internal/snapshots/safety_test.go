package snapshots

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/history"
)

func TestSafetySlotsLimitTheDumpsOfTheInstance(t *testing.T) {
	s := &Service{safetySlots: 1, safetyWaitFor: 50 * time.Millisecond}
	release, err := s.acquireSafetySlot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.acquireSafetySlot(context.Background())
	var safety *history.SafetyError
	if !errors.As(err, &safety) {
		t.Fatalf("a second dump got a place: %v", err)
	}
	release()
	again, err := s.acquireSafetySlot(context.Background())
	if err != nil {
		t.Fatalf("no place after the first dump ended: %v", err)
	}
	again()
}
