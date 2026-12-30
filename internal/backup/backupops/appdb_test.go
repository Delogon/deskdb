package backupops

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/targets"
)

func TestTheArchiveOfAnAppDatabaseIsKeptAsLongAsABackupCouldBe(t *testing.T) {
	const day = 24 * time.Hour
	r := destinations.Retention{Last: 3, Daily: 7, Weekly: 4}
	for _, c := range []struct {
		r     destinations.Retention
		age   time.Duration
		newer int
		want  bool
	}{
		{destinations.Retention{}, 1000 * day, 1000, true}, // everything is kept
		{r, 200 * day, 2, true},                            // among the newest three
		{r, 27 * day, 27, true},
		{r, 28 * day, 28, false},
		{destinations.Retention{Last: 1}, day, 0, true},
		{destinations.Retention{Last: 1}, day, 1, false},
		{destinations.Retention{Daily: 1, Monthly: 2}, 61 * day, 61, true},
		{destinations.Retention{Daily: 1, Monthly: 2}, 62 * day, 62, false},
	} {
		if got := keepApp(c.r, c.age, c.newer); got != c.want {
			t.Errorf("%+v, age %s, %d newer: %v", c.r, c.age, c.newer, got)
		}
	}
	name := appArchiveName("app_my_shop", time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC), uuid.MustParse("01234567-89ab-4cde-8f01-23456789abcd"), true)
	if name != "deskdb-backup-app-my-shop-20260304T050607Z-01234567.tar.gz.enc" || !targets.OwnArchive(name) {
		t.Error(name)
	}
}
