package webhooks

import (
	"testing"
	"time"
)

func TestWebhookSignatureVerification(t *testing.T) {
	body := []byte(`{"id":"x"}`)
	now := time.Unix(1_800_000_000, 0)
	sig := Sign("whsec_test", now.Unix(), body)
	ts := "1800000000"
	if err := Verify("whsec_test", sig, ts, body, now, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := Verify("whsec_test", "v1=00, "+sig, ts, body, now, time.Minute); err != nil {
		t.Fatalf("a second signature in the header: %v", err)
	}
	if Verify("whsec_other", sig, ts, body, now, time.Minute) == nil {
		t.Fatal("another secret verified")
	}
	if Verify("whsec_test", sig, "1800000001", body, now, time.Minute) == nil {
		t.Fatal("another timestamp verified")
	}
	if Verify("whsec_test", sig, ts, body, now.Add(10*time.Minute), 5*time.Minute) == nil {
		t.Fatal("a stale request verified")
	}
}
