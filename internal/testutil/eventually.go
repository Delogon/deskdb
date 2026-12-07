package testutil

import (
	"testing"
	"time"
)

// Eventually calls cond until it returns true and fails the test when timeout
// passes first. what completes "timed out after 10s waiting for ...". cond
// runs on the test's goroutine, so it may fail the test itself (to give up
// early) and may do the work that hurries the wait along.
func Eventually(t testing.TB, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	EventuallyState(t, timeout, what, func() (bool, string) { return cond(), "" })
}

// EventuallyState is Eventually for a condition that can say what it saw: the
// text of the last call is part of the failure message.
func EventuallyState(t testing.TB, timeout time.Duration, what string, cond func() (bool, string)) {
	t.Helper()
	// Long waits poll less often; the interval is a share of the timeout.
	every := min(max(timeout/300, 10*time.Millisecond), 200*time.Millisecond)
	deadline := time.Now().Add(timeout)
	for {
		ok, state := cond()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			if state != "" {
				state = ": " + state
			}
			t.Fatalf("timed out after %s waiting for %s%s", timeout, what, state)
		}
		time.Sleep(every)
	}
}
