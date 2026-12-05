package integration

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/fieldtypes"
)

// M5-S10: text sorts follow the workspace's sort locale; paging through a
// text sort is stable; equality is unchanged.
func TestWorkspaceSortLocale(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Sorting")
	table := createTable(admin, base.ID, "People")
	name := primary(admin, table)
	words := []string{"Zebra", "apfel", "Äpfel", "Apfel", "Ärger", "zahl", "Österreich", "Oz"}
	addRecords(admin, table, words...)
	sortByName := api.RecordsQuery{Sorts: []api.Sort{{FieldID: name.ID}}}
	path := apiPrefix + "/workspaces/" + ws.ID.String() + "/sort-locale"

	var info api.WorkspaceSortInfo
	admin.ok(http.MethodGet, path, nil, &info)
	if info.Locale != "und" {
		t.Fatalf("default locale %q, want und", info.Locale)
	}
	if !info.ICU {
		t.Skipf("the server has no ICU collations; the fallback %q sorts by code point", info.Collation)
	}

	got := strings.Join(names(admin, table, query(admin, table.ID, sortByName)), " ")
	if want := "apfel Apfel Äpfel Ärger Österreich Oz zahl Zebra"; got != want {
		t.Errorf("root order:\n got  %s\n want %s", got, want)
	}

	// Swedish puts Ä and Ö after Z.
	admin.ok(http.MethodPut, path, api.WorkspaceSortLocale{Locale: "sv"}, &info)
	if info.Locale != "sv" || info.Collation != "sv-x-icu" {
		t.Fatalf("after the change: %+v", info)
	}
	got = strings.Join(names(admin, table, query(admin, table.ID, sortByName)), " ")
	if want := "apfel Apfel Oz zahl Zebra Äpfel Ärger Österreich"; got != want {
		t.Errorf("Swedish order:\n got  %s\n want %s", got, want)
	}

	// Paging with a cursor continues in the same order, without a repeat.
	var paged []string
	q := sortByName
	q.Limit = 3
	for range 10 {
		page := query(admin, table.ID, q)
		paged = append(paged, names(admin, table, page)...)
		if page.NextCursor == "" {
			break
		}
		q.Cursor = page.NextCursor
	}
	if strings.Join(paged, " ") != got {
		t.Errorf("paged order\n got  %s\n want %s", strings.Join(paged, " "), got)
	}

	// Equality does not follow the collation: "apfel" is not "Apfel".
	filter := condition(fieldtypes.OpEq, name, "apfel")
	if page := query(admin, table.ID, api.RecordsQuery{Filter: &filter}); len(page.Records) != 1 {
		t.Errorf("an equality filter matched %d records, want 1", len(page.Records))
	}

	// A language the server has no collation for is refused, a malformed tag too.
	admin.send(http.MethodPut, path, api.WorkspaceSortLocale{Locale: "zz"}).wantStatus(http.StatusUnprocessableEntity)
	admin.send(http.MethodPut, path, api.WorkspaceSortLocale{Locale: `de"; DROP TABLE x; --`}).wantStatus(http.StatusUnprocessableEntity)

	// Someone outside the workspace cannot read it.
	stranger := s.stranger("other@example.org", "Other")
	stranger.send(http.MethodGet, path, nil).wantStatus(http.StatusNotFound)
}

// The scorecard's fix for a collation change starts a background job and
// records who asked.
func TestCollationReindexStartsAJob(t *testing.T) {
	s := start(t)
	admin, _ := s.admin()
	var started struct {
		JobID           string `json:"jobId"`
		OwnerConnection bool   `json:"ownerConnection"`
	}
	admin.ok(http.MethodPost, apiPrefix+"/admin/database/reindex-collations", nil, &started)
	if started.JobID == "" {
		t.Fatal("no job id")
	}
	if n := s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind = 'admin.reindex_collation'`); n != 1 {
		t.Errorf("%d reindex jobs, want 1", n)
	}
	if n := auditCount(s, audit.AdminCollationReindex); n != 1 {
		t.Errorf("%d audit events, want 1", n)
	}
	// The scorecard row offers the button.
	var card struct {
		Checks []struct {
			ID  string `json:"id"`
			Fix struct {
				Action string `json:"action"`
			} `json:"fix"`
		} `json:"checks"`
	}
	admin.ok(http.MethodGet, apiPrefix+"/admin/scorecard", nil, &card)
	for _, c := range card.Checks {
		if c.ID == "db_collation" && c.Fix.Action != "reindex_collation" {
			t.Errorf("the db_collation row offers %q", c.Fix.Action)
		}
	}
}
