package testutil

import (
	"testing"
	"time"
)

func TestEventuallyReturnsWhenTheConditionHolds(t *testing.T) {
	calls := 0
	Eventually(t, time.Second, "three calls", func() bool { calls++; return calls == 3 })
	if calls != 3 {
		t.Fatalf("%d calls", calls)
	}
}

// failRecorder lets a test see what a failing Eventually would have said.
type failRecorder struct {
	testing.TB
	msg string
}

func (f *failRecorder) Helper() {}
func (f *failRecorder) Fatalf(format string, args ...any) {
	f.msg = format
	panic(f)
}

func TestEventuallyFailsAtTheTimeout(t *testing.T) {
	rec := &failRecorder{TB: t}
	defer func() {
		if recover() != rec || rec.msg == "" {
			t.Fatal("Eventually did not fail the test")
		}
	}()
	Eventually(rec, 30*time.Millisecond, "never", func() bool { return false })
}
