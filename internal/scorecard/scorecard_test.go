package scorecard

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestAddKeepsOrderAndRefusesDuplicates(t *testing.T) {
	sc := New()
	sc.Add(Check{ID: "mine", Title: "Mine", Why: "w", Run: func(context.Context, *CheckEnv) (Result, error) {
		return Result{Status: StatusPass, Detail: "ok"}, nil
	}})
	sc.Add(Check{ID: "broken", Title: "Broken", Why: "w", Run: func(context.Context, *CheckEnv) (Result, error) {
		return Result{}, errors.New("boom")
	}})
	rows := sc.Evaluate(context.Background(), &CheckEnv{})
	if len(rows) != 2 || rows[0].ID != "mine" || rows[0].Status != StatusPass ||
		rows[1].Status != StatusWarning || rows[1].Code != "error" || !strings.Contains(rows[1].Detail, "boom") {
		t.Fatalf("rows: %+v", rows)
	}
	for _, c := range []Check{
		{ID: "mine", Run: func(context.Context, *CheckEnv) (Result, error) { return Result{}, nil }},
		{ID: "", Run: func(context.Context, *CheckEnv) (Result, error) { return Result{}, nil }},
		{ID: "norun"},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("Add(%q) did not panic", c.ID)
				}
			}()
			sc.Add(c)
		}()
	}
}

// translated is a check with German words, as a module defines one.
func translated() Check {
	return Check{
		ID: "jobs", Title: "No dead jobs", Why: "w", TitleDE: "Keine toten Aufgaben", WhyDE: "wd",
		FindingsDE: map[string]Finding{
			"ok":   Plain("Keine Aufgabe ist tot."),
			"dead": Format("%d Aufgaben sind tot."),
		},
		Run: func(context.Context, *CheckEnv) (Result, error) {
			return Found(StatusFailing, "dead", "3 jobs are dead.", 3)
		},
	}
}

func TestLocalizeTranslatesWithTheFindingsValues(t *testing.T) {
	sc := New()
	sc.Add(translated())
	rows := sc.Evaluate(context.Background(), &CheckEnv{})
	rows = append(rows,
		ScorecardRow{ID: "jobs", Code: "ok", Title: "No dead jobs", Detail: "No job is dead."},
		ScorecardRow{ID: "module_x", Code: "ok", Title: "Module X is ready", Detail: "Module X works."},
		ScorecardRow{ID: "jobs", Code: "error", Title: "No dead jobs", Detail: "english", Args: []any{"boom"}},
	)
	got := sc.Localize(rows, "de-DE,de;q=0.9")
	if got[0].Title != "Keine toten Aufgaben" || got[0].Why != "wd" || got[0].Detail != "3 Aufgaben sind tot." {
		t.Errorf("dead: %+v", got[0])
	}
	if got[1].Detail != "Keine Aufgabe ist tot." {
		t.Errorf("ok: %q", got[1].Detail)
	}
	// A check without German keeps its English words.
	if got[2].Title != "Module X is ready" || got[2].Detail != "Module X works." {
		t.Errorf("module row: %+v", got[2])
	}
	if got[3].Detail != "Die Prüfung konnte nicht ausgeführt werden: boom" {
		t.Errorf("error row: %q", got[3].Detail)
	}
	// The input is not changed.
	if rows[0].Detail != "3 jobs are dead." {
		t.Errorf("the English rows were modified: %+v", rows[0])
	}
}

func TestLocalizeKeepsEnglishWhenAskedOrWhenValuesDoNotFit(t *testing.T) {
	sc := New()
	sc.Add(translated())
	rows := []ScorecardRow{{ID: "jobs", Code: "dead", Title: "No dead jobs", Detail: "3 jobs are dead."}}
	for _, header := range []string{"", "en-US,en;q=0.9", "fr-FR", "en,de;q=0.5"} {
		if got := sc.Localize(rows, header); got[0].Title != rows[0].Title || got[0].Detail != rows[0].Detail {
			t.Errorf("Accept-Language %q changed the row: %+v", header, got[0])
		}
	}
	// A check that changed its values without the table following keeps its
	// English sentence instead of printing a broken one.
	if got := sc.Localize(rows, "de"); got[0].Detail != rows[0].Detail {
		t.Errorf("a finding without its values = %q, want the English sentence", got[0].Detail)
	}
}
