package alerts

import (
	"strings"
	"testing"
)

func TestEveryKeyTheServerRaisesHasAnEnglishAndAGermanMessage(t *testing.T) {
	args := map[string]any{"count": 2, "items": "* A: b", "items_de": "* A: b (de)", "trigger": "manual", "started": "now", "attempts": 3, "target": "/x", "error": "boom"}
	for _, key := range []string{KeyBackupFailed, KeyScorecardFailing, KeyJobsDead, KeyTest} {
		en, de := Describe(key, "en", args), Describe(key, "de", args)
		if en.Title == "" || de.Title == "" || en.Title == de.Title || len(en.Lines) == 0 || len(de.Lines) == 0 || en.Path == "" {
			t.Errorf("%s: en %+v, de %+v", key, en, de)
		}
		for _, m := range []Message{en, de} {
			if strings.Contains(m.Title+m.Body, "{") {
				t.Errorf("%s: an argument is left unfilled: %+v", key, m)
			}
		}
	}
}

func TestDescribeUsesTheGermanArgAndFallsBackToTheKey(t *testing.T) {
	args := map[string]any{"count": 1, "items": "english", "items_de": "deutsch"}
	if m := Describe(KeyScorecardFailing, "de", args); !strings.Contains(m.Body, "deutsch") {
		t.Errorf("German body: %q", m.Body)
	}
	if m := Describe(KeyScorecardFailing, "en", args); !strings.Contains(m.Body, "english") || strings.Contains(m.Body, "deutsch") {
		t.Errorf("English body: %q", m.Body)
	}
	if m := Describe(KeyScorecardFailing, "fr", args); !strings.Contains(m.Title, "Setup checks") {
		t.Errorf("an unknown language is English: %q", m.Title)
	}
	m := Describe("never.defined", "de", map[string]any{"b": 2, "a": 1})
	if m.Title != "never.defined" || m.Body != "a: 1\nb: 2" || m.Path != "" {
		t.Errorf("an undefined key: %+v", m)
	}
}

func TestDefineLetsAModuleAddItsKeys(t *testing.T) {
	Define(Def{Key: "test.module", Path: "/admin/x", EN: Text{Title: "Hi {who}"}, DE: Text{Title: "Hallo {who}"}})
	if m := Describe("test.module", "de", map[string]any{"who": "Ada"}); m.Title != "Hallo Ada" || m.Path != "/admin/x" {
		t.Errorf("%+v", m)
	}
}

func TestLangFromAccept(t *testing.T) {
	for in, want := range map[string]string{"": "en", "de": "de", "de-DE,de;q=0.9,en;q=0.8": "de", "en-US,de;q=0.5": "en", "fr, de": "de", "fr": "en"} {
		if got := LangFromAccept(in); got != want {
			t.Errorf("LangFromAccept(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestANilStoreIsANoOp(t *testing.T) {
	var s *Store // a nil store is a no-op for everybody who has none
	if err := s.Raise(t.Context(), "x", SeverityInfo, nil); err != nil {
		t.Error(err)
	}
	if err := s.Clear(t.Context(), "x"); err != nil {
		t.Error(err)
	}
	s.Heartbeat(t.Context())
}
