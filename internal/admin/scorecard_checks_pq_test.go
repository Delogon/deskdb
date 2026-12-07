package admin

import (
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/scorecard"
)

func TestPostQuantumCheckIsRegisteredAndTranslated(t *testing.T) {
	checks := PostQuantumChecks()
	if len(checks) != 1 || checks[0].ID != "post_quantum_transport" {
		t.Fatalf("checks: %+v", checks)
	}
	if _, ok := germanTitle(checks[0].ID); !ok {
		t.Fatal("no German title")
	}
	for _, code := range []string{"offline", "none_seen", "refused", "classical", "ok"} {
		if !hasGermanFinding("post_quantum_transport/" + code) {
			t.Errorf("no German text for %s", code)
		}
	}
	// An offline evaluation (no database) is skipped, not an error.
	r, err := checkPostQuantum(t.Context(), &scorecard.CheckEnv{})
	if err != nil || r.Status != scorecard.StatusSkipped {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestInboundCheckCommandNamesTheHostAndTheGroup(t *testing.T) {
	got := InboundCheckCommand("https://desk.example.org:8443")
	for _, want := range []string{"desk.example.org:8443", "-servername desk.example.org", "-groups X25519MLKEM768"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
}
