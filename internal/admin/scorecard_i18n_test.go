package admin

import "testing"

func TestLocalizeTranslatesWithTheFindingsValues(t *testing.T) {
	rows := []ScorecardRow{
		{ID: "disk", Code: "low", Title: "Disk space for data and backups", Detail: "english",
			args: []any{[]diskShare{{"data", "/srv/deskdb", 0.052}, {"backups", "/srv/backups", 0.4}}}},
		{ID: "https_requests", Code: "plain", Detail: "english", args: []any{12, true}},
		{ID: "dead_jobs", Code: "dead", Detail: "english", args: []any{3}},
		{ID: "module_x", Code: "ok", Title: "Module X is ready", Detail: "Module X works."},
		{ID: "dead_jobs", Code: "ok", Detail: "No job has been dead for more than a day."},
	}
	got := NewScorecard().Localize(rows, "de-DE,de;q=0.9")
	if got[0].Title != "Speicherplatz für Daten und Backups" ||
		got[0].Detail != "Daten (/srv/deskdb) hat 5,2% frei; Backups (/srv/backups) hat 40,0% frei, unter 10 %." {
		t.Errorf("disk: %+v", got[0])
	}
	want := "Alle 12 Anfragen seit dem Serverstart kamen als unverschlüsseltes HTTP an. " +
		"Ein vertrauenswürdiger Proxy ist eingerichtet, stellen Sie sicher, dass er X-Forwarded-Proto: https sendet."
	if got[1].Detail != want {
		t.Errorf("https: %q", got[1].Detail)
	}
	if got[2].Detail != "3 Aufgaben sind seit mehr als einem Tag tot." {
		t.Errorf("dead jobs: %q", got[2].Detail)
	}
	// A check a module added keeps its own English words.
	if got[3].Title != "Module X is ready" || got[3].Detail != "Module X works." {
		t.Errorf("module row: %+v", got[3])
	}
	if got[4].Detail != "Keine Aufgabe ist seit mehr als einem Tag tot." {
		t.Errorf("ok row: %q", got[4].Detail)
	}
	// The input is not changed.
	if rows[2].Detail != "english" {
		t.Errorf("the English rows were modified: %+v", rows[2])
	}
}

func TestLocalizeKeepsEnglishWhenAskedOrWhenValuesDoNotFit(t *testing.T) {
	rows := []ScorecardRow{{ID: "dead_jobs", Code: "dead", Title: "No dead jobs older than a day", Detail: "3 jobs have been dead for more than a day."}}
	for _, header := range []string{"", "en-US,en;q=0.9", "fr-FR", "en,de;q=0.5"} {
		if got := NewScorecard().Localize(rows, header); got[0].Title != rows[0].Title || got[0].Detail != rows[0].Detail {
			t.Errorf("Accept-Language %q changed the row: %+v", header, got[0])
		}
	}
	// A check that changed its values without the table following keeps its
	// English sentence instead of printing a broken one.
	got := NewScorecard().Localize(rows, "de")
	if got[0].Detail != rows[0].Detail {
		t.Errorf("a finding without its values = %q, want the English sentence", got[0].Detail)
	}
}
