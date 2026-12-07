package admin

import (
	"testing"

	"github.com/Delogon/deskdb/internal/scorecard"
)

func TestLocalizeTranslatesWithTheFindingsValues(t *testing.T) {
	rows := []scorecard.ScorecardRow{
		{ID: "disk", Code: "low", Title: "Disk space for data and backups", Detail: "english",
			Args: []any{[]diskShare{{"data", "/srv/deskdb", 0.052}, {"backups", "/srv/backups", 0.4}}}},
		{ID: "https_requests", Code: "plain", Detail: "english", Args: []any{12, true}},
	}
	got := adminScorecard().Localize(rows, "de-DE,de;q=0.9")
	if got[0].Title != "Speicherplatz für Daten und Backups" ||
		got[0].Detail != "Daten (/srv/deskdb) hat 5,2% frei; Backups (/srv/backups) hat 40,0% frei, unter 10 %." {
		t.Errorf("disk: %+v", got[0])
	}
	want := "Alle 12 Anfragen seit dem Serverstart kamen als unverschlüsseltes HTTP an. " +
		"Ein vertrauenswürdiger Proxy ist eingerichtet, stellen Sie sicher, dass er X-Forwarded-Proto: https sendet."
	if got[1].Detail != want {
		t.Errorf("https: %q", got[1].Detail)
	}
}
