package cli

import (
	"testing"
	"time"
)

func TestRetryAfterUsesTheHeaderOfAnAnswer429(t *testing.T) {
	d, ok := retryAfter(&ProblemError{Status: 429, Detail: "Too many readings for this token. Try again later.", RetryAfter: 7 * time.Second}, time.Second)
	if !ok || d != 7*time.Second {
		t.Fatalf("%v %v", d, ok)
	}
}
