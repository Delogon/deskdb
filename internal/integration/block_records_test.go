package integration

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/testutil"
)

// The list, board, record and gallery blocks (M8-P06).

// phase adds a select field, the columns of a board.
func (f *pageFixture) phase() api.Field {
	return addField(f.ada, f.tasks.ID, "Phase", "singleSelect", map[string]any{"options": []map[string]string{{"name": "New"}, {"name": "Done"}}})
}

// fromPage is the headers of the web app while it shows a page.
func fromPage() http.Header {
	return http.Header{"Origin": {testutil.PublicOrigin}, "Sec-Fetch-Site": {"same-origin"}, "DeskDB-Source": {"page"}}
}

func TestTheBlocksOfRecordsAreChecked(t *testing.T) {
	f := newPageFixture(t)
	variables := []pages.Variable{{Name: "pick", Type: pages.VarRecord, TableID: &f.tasks.ID},
		{Name: "other", Type: pages.VarRecord, TableID: &f.log.ID}}
	send := func(kind string, props map[string]any) response {
		props["tableId"] = f.tasks.ID
		return f.ada.send(http.MethodPost, url("bases", f.base.ID.String(), "pages"), pages.CreateInput{Name: "Bad",
			Document: &pages.Document{Version: 1, Variables: variables, Blocks: []pages.Block{pageBlock("b1", kind, 0, props)}}})
	}
	title := []uuid.UUID{f.title.ID}
	five := []uuid.UUID{f.title.ID, f.count.ID, f.status.ID, f.title.ID, f.count.ID}

	wantProblems(t, send("list", map[string]any{}), pages.CodeInvalid, pages.CodeProps)
	wantProblems(t, send("list", map[string]any{"fieldIds": []uuid.UUID{f.title.ID, f.title.ID}, "pageSize": 101}), pages.CodeInvalid)
	wantProblems(t, send("list", map[string]any{"fieldIds": title, "select": "other"}), pages.CodeVarType)
	wantProblems(t, send("list", map[string]any{"fieldIds": []uuid.UUID{uuid.New()}}), pages.CodeUnknownField)
	wantProblems(t, send("board", map[string]any{}), pages.CodeProps)
	wantProblems(t, send("board", map[string]any{"groupFieldId": f.title.ID, "coverFieldId": f.count.ID}), pages.CodeFieldType)
	wantProblems(t, send("gallery", map[string]any{"imageFieldId": f.title.ID}), pages.CodeFieldType)
	wantProblems(t, send("gallery", map[string]any{"fieldIds": five, "fit": "stretch"}), pages.CodeInvalid)
	wantProblems(t, send("record", map[string]any{"fieldIds": title}), pages.CodeProps)
	wantProblems(t, send("record", map[string]any{"fieldIds": title, "record": "other", "columns": 3, "layout": "below"}),
		pages.CodeInvalid, pages.CodeVarType)

	send("list", map[string]any{"fieldIds": title, "select": "pick", "editable": true}).wantStatus(http.StatusCreated)
}

func TestTheDataOfTheBlocksOfRecords(t *testing.T) {
	f := newPageFixture(t)
	phase := f.phase()
	made := addRecordsWith(f.ada, f.tasks.ID, []api.RecordInput{
		{Values: map[string]any{f.title.ID.String(): "one", f.count.ID.String(): 1}},
		{Values: map[string]any{f.title.ID.String(): "two", f.count.ID.String(): 2}},
		{Values: map[string]any{f.title.ID.String(): "three", f.count.ID.String(): 3}},
	})
	// The primary field is read also when it is not chosen: it names a record.
	chosen := []uuid.UUID{f.count.ID}
	page := createPageWith(f.ada, f.base.ID, []pages.Variable{{Name: "pick", Type: pages.VarRecord, TableID: &f.tasks.ID},
		{Name: "second", Type: pages.VarRecord, TableID: &f.tasks.ID, Default: json.RawMessage(`"` + made[1].ID.String() + `"`)}},
		pageBlock("list", "list", 0, map[string]any{"tableId": f.tasks.ID, "fieldIds": chosen, "pageSize": 2,
			"sort": []api.Sort{{FieldID: f.count.ID, Direction: api.Descending}}}),
		pageBlock("board", "board", 1, map[string]any{"tableId": f.tasks.ID, "groupFieldId": phase.ID}),
		pageBlock("gallery", "gallery", 2, map[string]any{"tableId": f.tasks.ID, "filter": fieldIs(f.count, "gt", 2)}),
		pageBlock("record", "record", 3, map[string]any{"tableId": f.tasks.ID, "record": "pick", "fieldIds": chosen}),
		pageBlock("fixed", "record", 4, map[string]any{"tableId": f.tasks.ID, "record": "second", "fieldIds": chosen}),
	)

	got := pageData(f.ada, page.ID, nil)
	list := got.good(t, "list")
	if list.TableID != f.tasks.ID || len(list.Records) != 2 || list.Next == "" || list.Records[0].Values[f.title.ID.String()] != "three" ||
		!slices.Equal(list.FieldIDs, []uuid.UUID{f.title.ID, f.count.ID}) {
		t.Errorf("the list: %s", got.Blocks["list"])
	}
	if board := got.good(t, "board"); len(board.Records) != 3 || !slices.Contains(board.FieldIDs, phase.ID) {
		t.Errorf("the board: %s", got.Blocks["board"])
	}
	if gallery := got.good(t, "gallery"); len(gallery.Records) != 1 {
		t.Errorf("the gallery: %s", got.Blocks["gallery"])
	}
	if record := got.good(t, "record"); len(record.Records) != 0 {
		t.Errorf("no record is chosen: %s", got.Blocks["record"])
	}
	if record := got.good(t, "fixed"); len(record.Records) != 1 || record.Records[0].ID != made[1].ID {
		t.Errorf("the fixed record: %s", got.Blocks["fixed"])
	}
	picked := pageData(f.ada, page.ID, map[string]any{"pick": made[0].ID}, "record").good(t, "record")
	if len(picked.Records) != 1 || picked.Records[0].Values[f.title.ID.String()] != "one" {
		t.Errorf("the chosen record: %+v", picked)
	}
	deleteRecords(f.ada, f.tasks.ID, made[1].ID)
	if fixed := pageData(f.ada, page.ID, nil, "fixed").block(t, "fixed"); !fixed.OK || len(fixed.Records) != 0 {
		t.Errorf("a record that is gone: %+v", fixed)
	}
}

// Editing on a page is the normal record API: the history says that it came
// from a page, the version of a page edited there too, and a token cannot say so.
func TestAWriteOnAPageSaysSoInTheHistory(t *testing.T) {
	f := newPageFixture(t)
	record := addRecords(f.ada, f.tasks, "one")[0]
	write := func(title string) map[string]any {
		return map[string]any{"records": []map[string]any{{"id": record.ID, "values": map[string]any{f.title.ID.String(): title}}}}
	}
	path := url("tables", f.tasks.ID.String(), "records")
	f.ada.sendWith(http.MethodPatch, path, write("two"), fromPage()).wantStatus(http.StatusOK)
	token := createToken(f.ada, "script", accessWrite, f.ws.ID).Secret
	bearer := http.Header{"Authorization": {"Bearer " + token}, "DeskDB-Source": {"page"}}
	f.s.withToken(token).sendWith(http.MethodPatch, path, write("three"), bearer).wantStatus(http.StatusOK)

	var history api.RecordHistoryPage
	f.ada.ok(http.MethodGet, url("tables", f.tasks.ID.String(), "records", record.ID.String(), "history"), nil, &history)
	sources := []string{}
	for _, e := range history.Entries {
		sources = append(sources, e.Source)
	}
	if strings.Join(sources, " ") != "api page web" {
		t.Errorf("sources %v", sources)
	}

	page := createPage(f.ada, f.base.ID, "Edited here")
	f.ada.sendWith(http.MethodPatch, pagePath(page.ID), map[string]any{"name": "Renamed"}, fromPage()).wantStatus(http.StatusOK)
}

// A board moves a card by writing the record: somebody who may not write
// records is refused, whatever the board says.
func TestABoardDoesNotLetAViewerMoveCards(t *testing.T) {
	f := newPageFixture(t)
	phase := f.phase()
	record := addRecords(f.ada, f.tasks, "one")[0]
	viewer := f.s.member(f.ws.ID, "bob@example.org", "Bob", authz.RoleViewer)
	page := createPageWith(f.ada, f.base.ID, nil,
		pageBlock("b1", "board", 0, map[string]any{"tableId": f.tasks.ID, "groupFieldId": phase.ID, "editable": true}))
	pageData(viewer, page.ID, nil).good(t, "b1")
	var option struct{ Options []struct{ ID string } }
	options, err := json.Marshal(phase.Options)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(options, &option); err != nil {
		t.Fatal(err)
	}
	viewer.sendWith(http.MethodPatch, url("tables", f.tasks.ID.String(), "records"),
		map[string]any{"records": []map[string]any{{"id": record.ID, "values": map[string]any{phase.ID.String(): option.Options[0].ID}}}},
		fromPage()).wantStatus(http.StatusForbidden)
}

// A field that a block names and the viewer does not see is left out. Only
// somebody who may edit the page hears that it is missing.
func TestABlockLeavesOutAHiddenField(t *testing.T) {
	h := newHRBase(t)
	page := createPageWith(h.ada, h.base.ID, []pages.Variable{{Name: "person", Type: pages.VarRecord, TableID: &h.people.ID,
		Default: json.RawMessage(`"` + h.person.ID.String() + `"`)}},
		pageBlock("list", "list", 0, map[string]any{"tableId": h.people.ID, "fieldIds": []uuid.UUID{h.salary.ID, h.email.ID}}),
		pageBlock("record", "record", 1, map[string]any{"tableId": h.people.ID, "record": "person",
			"fieldIds": []uuid.UUID{h.salary.ID, h.email.ID}}),
		pageBlock("board", "gallery", 2, map[string]any{"tableId": h.people.ID, "titleFieldId": h.salary.ID}),
	)
	for role, c := range h.restricted() {
		got := pageData(c, page.ID, nil)
		h.noSecret(t, "the blocks", got.body)
		canEdit := getPage(c, page.ID).CanEdit
		for _, id := range []string{"list", "record", "board"} {
			b := got.good(t, id)
			if slices.Contains(b.FieldIDs, h.salary.ID) {
				t.Errorf("%s: %s gets the hidden field: %s", role, id, got.Blocks[id])
			}
			if told := len(b.Dropped) > 0; told != canEdit {
				t.Errorf("%s: %s, may edit %v, told %v: %s", role, id, canEdit, told, got.Blocks[id])
			}
		}
	}
}
