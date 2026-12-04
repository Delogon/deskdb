package notifications

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
)

func TestEveryKindHasAValidDefault(t *testing.T) {
	if len(Kinds) != len(kindDefaults) {
		t.Fatalf("%d kinds are listed, %d have defaults", len(Kinds), len(kindDefaults))
	}
	for _, k := range Kinds {
		if !k.Valid() || !k.Default().Valid() {
			t.Fatalf("kind %q has default %q", k, k.Default())
		}
	}
	if Kind("gossip").Valid() || Channel("pigeon").Valid() {
		t.Fatal("an unknown kind or channel is valid")
	}
}

func TestClip(t *testing.T) {
	if got := clip("  short  ", 10); got != "short" {
		t.Fatalf("clip trims to %q", got)
	}
	long := strings.Repeat("ä", 600)
	got := clip(long, maxExcerpt)
	if utf8.RuneCountInString(got) != maxExcerpt || !strings.HasSuffix(got, "…") || !utf8.ValidString(got) {
		t.Fatalf("clip cut %d runes to %d", 600, utf8.RuneCountInString(got))
	}
}

func TestLinksAndGroups(t *testing.T) {
	ws, base, table, record, comment, automation := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	cases := []struct {
		target Target
		link   string
		group  string
	}{
		{Target{WorkspaceID: ws, BaseID: base, TableID: table, RecordID: record, CommentID: comment},
			"/bases/" + base.String() + "/tables/" + table.String() + "?record=" + record.String() + "&comment=" + comment.String(),
			"record:" + record.String()},
		{Target{WorkspaceID: ws, BaseID: base, TableID: table},
			"/bases/" + base.String() + "/tables/" + table.String(), "table:" + table.String()},
		{Target{WorkspaceID: ws, BaseID: base, AutomationID: automation},
			"/bases/" + base.String() + "?automation=" + automation.String(), "automation:" + automation.String()},
		{Target{WorkspaceID: ws}, "/?workspace=" + ws.String(), "workspace:" + ws.String()},
	}
	for _, c := range cases {
		if got := linkTo(c.target); got != c.link {
			t.Errorf("link %q, want %q", got, c.link)
		}
		if got := groupOf(c.target); got != c.group {
			t.Errorf("group %q, want %q", got, c.group)
		}
	}
}

func TestAnUnavailableEntryShowsNothing(t *testing.T) {
	actor, name := uuid.New(), "Ada"
	n := stored{
		id: uuid.New(), kind: "mention", workspaceID: uuid.New(), workspaceName: "Home",
		actorID: &actor, actorName: &name, title: "Launch", excerpt: "secret",
	}
	n.target = Target{WorkspaceID: n.workspaceID, BaseID: uuid.New(), TableID: uuid.New(), RecordID: uuid.New()}
	got := present(n, false)
	if got.Available || got.Title != "" || got.Excerpt != "" || got.Link != "" || got.Actor != nil ||
		got.Workspace != nil || got.Target != nil || got.Group != "notification:"+n.id.String() {
		t.Fatalf("an unavailable entry shows %+v", got)
	}
	if shown := present(n, true); !shown.Available || shown.Title != "Launch" || shown.Target == nil || shown.Actor == nil {
		t.Fatalf("an available entry shows %+v", shown)
	}
}
