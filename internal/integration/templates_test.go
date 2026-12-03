package integration

import (
	"github.com/Delogon/deskdb/internal/api"
	"net/http"
	"testing"
)

func TestStarterBases(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	stranger := s.stranger("stranger@example.org", "Stranger")
	path := apiPrefix + "/workspaces/" + ws.ID.String() + "/bases"
	for template, want := range map[string]int{"project-tracker": 2, "crm": 3, "inventory": 2, "content-calendar": 2} {
		var base api.Base
		admin.ok(http.MethodPost, path, map[string]string{"name": template, "template": template}, &base)
		tables := listTables(admin, base.ID)
		if len(tables) != want {
			t.Fatalf("%s: %d tables, want %d", template, len(tables), want)
		}
		links := 0
		for _, summary := range tables {
			table := getTable(admin, summary.ID)
			for _, f := range table.Fields {
				if f.Type == "link" {
					links++
				}
			}
			if len(table.Views) == 0 {
				t.Fatal("missing default view")
			}
			if n := len(query(admin, table.ID, api.RecordsQuery{}).Records); n != 0 {
				t.Fatalf("starter contains %d records", n)
			}
		}
		if links != want-1 {
			t.Fatalf("%s: %d links", template, links)
		}
	}
	before := len(listBases(admin, ws.ID))
	admin.send(http.MethodPost, path, map[string]string{"name": "invalid", "template": "nope"}).wantStatus(http.StatusUnprocessableEntity)
	stranger.send(http.MethodPost, path, map[string]string{"name": "forbidden", "template": "crm"}).wantStatus(http.StatusNotFound)
	if n := len(listBases(admin, ws.ID)); n != before {
		t.Fatalf("failed requests created a base: %d to %d", before, n)
	}
}
