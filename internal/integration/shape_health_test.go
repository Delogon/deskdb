package integration

// M7-D17: the health sources of shape detection.

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

func findingsOf(c *client, baseID, tableID uuid.UUID) []tablehealth.FindingView {
	c.t.Helper()
	var h tablehealth.TableHealth
	c.ok(http.MethodGet, url("bases", baseID.String(), "tables", tableID.String(), "health"), nil, &h)
	return h.Findings
}

func findingOfKind(fs []tablehealth.FindingView, kind string) *tablehealth.FindingView {
	for i := range fs {
		if fs[i].Kind == kind {
			return &fs[i]
		}
	}
	return nil
}

func TestHealthSuggestsAHierarchyAndPersonalData(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Org")
	table := createTable(admin, base.ID, "Units")
	up := addField(admin, table.ID, "Up", "link", linkBody(table.ID, "", ""))
	contact := addField(admin, table.ID, "Contact", "text", nil)
	addField(admin, table.ID, "Remarks", "text", nil)
	main := primary(admin, table)

	emails := []string{"a@example.org", "b@example.org", "c@example.org", "d@example.org"}
	var inputs []api.RecordInput
	for i, e := range emails {
		inputs = append(inputs, api.RecordInput{Values: map[string]any{main.ID.String(): "unit " + e[:1], contact.ID.String(): e}})
		_ = i
	}
	recs := addRecordsWith(admin, table.ID, inputs)
	for i := 1; i < len(recs); i++ {
		updateRecords(admin, table.ID, api.RecordPatch{ID: recs[i].ID, Values: map[string]any{up.ID.String(): []string{recs[i-1].ID.String()}}})
	}

	fs := findingsOf(admin, base.ID, table.ID)
	h := findingOfKind(fs, "links.hierarchy_candidate")
	if h == nil || h.Action == nil || len(h.Fields) != 1 || h.Fields[0].ID != up.ID {
		t.Fatalf("no hierarchy candidate: %+v", fs)
	}
	var p *tablehealth.FindingView
	for i := range fs {
		if fs[i].Kind == "personal.candidate" && fs[i].Fields[0].ID == contact.ID {
			p = &fs[i]
		}
	}
	if p == nil || p.Evidence["kind"] != "email" || p.Evidence["by"] != "content" {
		t.Fatalf("no personal candidate for the e-mail column: %+v", fs)
	}
	for _, f := range fs {
		for _, v := range f.Evidence {
			if str, ok := v.(string); ok && (str == "a@example.org" || str == "unit a") {
				t.Fatalf("a finding carries a value: %+v", f)
			}
		}
	}
	if findingOfKind(fs, "embedding.candidate") != nil {
		t.Fatal("search by meaning was advised without a provider")
	}

	// One click turns the option on, and the finding is gone.
	admin.ok(http.MethodPost, url("bases", base.ID.String(), "tables", table.ID.String(), "health", "actions"),
		map[string]any{"kind": "links.hierarchy_candidate", "fieldIds": []string{up.ID.String()}}, nil)
	if f := fieldNamed(admin, getTable(admin, table.ID), "Up"); f.Link == nil || !f.Link.Hierarchy {
		t.Fatalf("the field is no hierarchy: %+v", f)
	}
}

func TestHealthDoesNotSuggestAHierarchyForALoop(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Org")
	table := createTable(admin, base.ID, "Units")
	up := addField(admin, table.ID, "Up", "link", linkBody(table.ID, "", ""))
	recs := addRecords(admin, table, "a", "b", "c")
	for i := range recs {
		next := recs[(i+1)%3]
		updateRecords(admin, table.ID, api.RecordPatch{ID: recs[i].ID, Values: map[string]any{up.ID.String(): []string{next.ID.String()}}})
	}
	if h := findingOfKind(findingsOf(admin, base.ID, table.ID), "links.hierarchy_candidate"); h != nil {
		t.Fatalf("a loop was proposed as a hierarchy: %+v", h)
	}
}
