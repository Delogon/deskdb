package audit

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Delogon/deskdb/internal/kernel"
)

// TestTheCatalogueIsDocumented keeps docs/AUDIT.md and the catalogue in step.
func TestTheCatalogueIsDocumented(t *testing.T) {
	doc, err := os.ReadFile("../../docs/AUDIT.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, def := range Catalogue() {
		if !strings.Contains(string(doc), "`"+string(def.Action)+"`") {
			t.Errorf("docs/AUDIT.md does not describe %s", def.Action)
		}
		if def.Scope != ScopeWorkspace && def.Scope != ScopeInstance {
			t.Errorf("%s has no scope", def.Action)
		}
	}
}

func TestScrubDropsCredentials(t *testing.T) {
	in := map[string]any{
		"name":         "CI",
		"token":        "abc",
		"apiToken":     "abc",
		"sessionId":    "abc",
		"password":     "hunter2",
		"clientSecret": "abc",
		"leaked":       "dsk_abcdef",
		"nested": map[string]any{
			"secret": "abc",
			"list":   []any{"dsk_x", "fine", map[string]any{"cookie": "c"}},
		},
		"strings": []string{"dsk_y", "ok"},
	}
	out, err := json.Marshal(Scrub(in))
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, bad := range []string{"hunter2", "dsk_", `"token"`, "apiToken", "sessionId", "clientSecret", `"secret"`, "cookie"} {
		if strings.Contains(got, bad) {
			t.Errorf("scrubbed details %s still hold %q", got, bad)
		}
	}
	for _, good := range []string{`"name":"CI"`, `"fine"`, `"ok"`, Redacted} {
		if !strings.Contains(got, good) {
			t.Errorf("scrubbed details %s lost %q", got, good)
		}
	}
}

func TestClipKeepsUTF8Whole(t *testing.T) {
	s := strings.Repeat("a", maxText-1) + "ü"
	got := kernel.ClipBytes(s, maxText)
	if !utf8.ValidString(got) || len(got) > maxText {
		t.Fatalf("clip cut a rune: %q", got[len(got)-3:])
	}
}

type recorder struct{ args []any }

func (r *recorder) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	r.args = args
	return pgconn.CommandTag{}, nil
}

func TestRecordChecksTheCatalogue(t *testing.T) {
	var r recorder
	ctx := context.Background()
	if err := Record(ctx, &r, Entry{Action: "made.up"}); err == nil {
		t.Fatal("an unknown action was recorded")
	}
	if err := Record(ctx, &r, Entry{Action: TableCreate}); err == nil {
		t.Fatal("a workspace event without a workspace was recorded")
	}
	ws := uuid.New()
	nobody := uuid.Nil
	if err := Record(ctx, &r, Entry{WorkspaceID: &ws, ActorID: &nobody, Action: TableCreate,
		Details: map[string]any{"name": "Tasks", "token": "x"}}); err != nil {
		t.Fatal(err)
	}
	if actor := r.args[1].(*uuid.UUID); actor != nil {
		t.Fatalf("a nil actor id was stored as %v", actor)
	}
	if details := string(r.args[7].([]byte)); details != `{"name":"Tasks"}` {
		t.Fatalf("details = %s", details)
	}
	// A reserved action may be recorded by the feature it is reserved for.
	if err := Record(ctx, &r, Entry{WorkspaceID: &ws, Action: WebhookCreate}); err != nil {
		t.Fatal(err)
	}
}
