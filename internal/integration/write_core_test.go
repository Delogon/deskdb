package integration

// The writes of records through an import or an undo do what a request does
// (review D1, bugs 1-3), and the trash takes labels cut inside a character
// (X1).

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

// seriesWithTarget is a time series with a reference field "Target" to a
// table of devices, and the devices A and B.
func seriesWithTarget(t *testing.T, storage map[string]any) (*server, *client, series, api.Field, api.Table, []api.Record) {
	t.Helper()
	s, c, _, base := timeSeriesStart(t)
	devices := createTable(c, base.ID, "Devices")
	recs := addRecords(c, devices, "A", "B")
	ts := createSeries(c, s, base.ID, "Readings", storage)
	target := addField(c, ts.table.ID, "Target", "reference", map[string]any{"tableId": devices.ID})
	return s, c, ts, target, devices, recs
}

func TestImportUpsertOnATimeSeriesChecksReferences(t *testing.T) {
	_, c, ts, target, _, _ := seriesWithTarget(t, nil)
	reading := addRecordsWith(c, ts.table.ID, []api.RecordInput{ts.reading(time.Now().Add(-time.Minute), "a", 1)})[0]

	plan, _ := json.Marshal(api.ImportPlan{
		Mode: "upsert", MatchField: &ts.device.ID, HasHeader: true,
		Columns: []api.ImportColumnMap{
			{Index: 0, Action: "map", FieldID: &ts.device.ID},
			{Index: 1, Action: "map", FieldID: &target.ID},
		},
	})
	text := "Device,Target\na," + uuid.NewString() + "\n"
	r := sendMultipart(c, url("tables", ts.table.ID.String(), "import"), map[string]string{"text": text, "plan": string(plan)}, "", "", nil)
	if r.status == http.StatusOK {
		var res api.ImportResult
		r.into(&res)
		if res.Applied {
			t.Fatalf("an upsert naming a record that does not exist was applied: %+v", res)
		}
	} else {
		r.refused(http.StatusUnprocessableEntity, "does not exist")
	}
	var after api.Record
	getRecord(c, ts.table.ID, reading.ID).into(&after)
	if v := after.Values[target.ID.String()]; v != nil {
		t.Fatalf("the reading points at %v after a refused upsert", v)
	}
}

func TestUndoOnATimeSeriesChecksReferences(t *testing.T) {
	_, c, ts, target, table, devices := seriesWithTarget(t, map[string]any{"historyPerRecord": true})
	in := ts.reading(time.Now().Add(-time.Minute), "a", 1)
	in.Values[target.ID.String()] = devices[0].ID.String()
	reading := addRecordsWith(c, ts.table.ID, []api.RecordInput{in})[0]

	r := c.send(http.MethodPatch, apiPrefix+"/tables/"+ts.table.ID.String()+"/records", api.RecordsUpdate{Records: []api.RecordPatch{
		{ID: reading.ID, Values: map[string]any{target.ID.String(): devices[1].ID.String()}},
	}})
	r.wantStatus(http.StatusOK)
	change := changeOfResponse(t, r)
	// The record the undo would point the reading back at is gone.
	if deleteRecords(c, table.ID, devices[0].ID) != 1 {
		t.Fatal("delete device A")
	}
	res := c.send(http.MethodPost, undoPath(change), api.UndoRequest{})
	if res.status == http.StatusOK {
		t.Fatalf("the undo pointed the reading at a deleted record: %s", res.body)
	}
	var after api.Record
	getRecord(c, ts.table.ID, reading.ID).into(&after)
	if v := after.Values[target.ID.String()]; v != devices[1].ID.String() {
		t.Fatalf("the reading points at %v after a refused undo, want B", v)
	}
}

func TestADedupeImportThatReplacesReadingsCannotBeUndone(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", map[string]any{"dedupe": true, "historyPerRecord": true})
	plan, _ := json.Marshal(api.ImportPlan{
		Mode: "append", HasHeader: true,
		Columns: []api.ImportColumnMap{
			{Index: 0, Action: "map", FieldID: &ts.time.ID},
			{Index: 1, Action: "map", FieldID: &ts.device.ID},
			{Index: 2, Action: "map", FieldID: &ts.value.ID},
		},
	})
	day := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	importOnce := func(value string) api.ImportResult {
		t.Helper()
		var out api.ImportResult
		r := sendMultipart(c, url("tables", ts.table.ID.String(), "import"),
			map[string]string{"text": "At,Device,Value\n" + day + ",a," + value + "\n", "plan": string(plan)}, "", "", nil)
		r.wantStatus(http.StatusOK)
		r.into(&out)
		if !out.Applied || out.ChangeID == nil {
			t.Fatalf("import: %+v", out)
		}
		return out
	}
	first := importOnce("1")
	if d := readChange(c, *first.ChangeID); !d.Change.CanUndo {
		t.Fatalf("an import of new readings cannot be undone: %q", d.Change.WhyNot)
	}
	again := importOnce("2")
	if d := readChange(c, *again.ChangeID); d.Change.CanUndo {
		t.Fatalf("the change view offers an undo of an import that replaced a reading: %+v", d.Change)
	}
	c.send(http.MethodPost, undoPath(*again.ChangeID), api.UndoRequest{}).refused(http.StatusConflict, "replaced")
	if n := readingCount(s, ts); n != 1 {
		t.Fatalf("%d readings, want 1", n)
	}
}

func TestAReplaceImportAnnouncesRecordsThatLostALink(t *testing.T) {
	s, admin, _, _, tasks, people := oneToManyBase(t)
	owners := addField(admin, tasks.ID, "Owners", "link", linkBody(people.ID, "manyToMany", ""))
	person := addRecords(admin, people, "Ada")[0]
	task := addRecords(admin, tasks, "Write")[0]
	updateRecords(admin, tasks.ID, api.RecordPatch{ID: task.ID, Values: map[string]any{owners.ID.String(): []string{person.ID.String()}}})

	conn := openLive(t, s, ticket(t, admin).Ticket)
	conn.expect(api.MsgReady)
	conn.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceTable, ID: tasks.ID.String()})
	conn.expect(api.MsgSubscribed)

	name := primary(admin, people)
	plan, _ := json.Marshal(api.ImportPlan{
		Mode: "replace", HasHeader: true,
		Columns: []api.ImportColumnMap{{Index: 0, Action: "map", FieldID: &name.ID}},
	})
	var res api.ImportResult
	r := sendMultipart(admin, url("tables", people.ID.String(), "import"), map[string]string{"text": "Name\nGrace\n", "plan": string(plan)}, "", "", nil)
	r.wantStatus(http.StatusOK)
	r.into(&res)
	if !res.Applied || res.Deleted != 1 {
		t.Fatalf("replace import: %+v", res)
	}
	for {
		m := conn.expect(api.MsgEvent)
		var p struct {
			TableID uuid.UUID   `json:"tableId"`
			IDs     []uuid.UUID `json:"ids"`
		}
		_ = json.Unmarshal(m.Payload, &p)
		if m.Name == "records.changed" && p.TableID == tasks.ID && slices.Contains(p.IDs, task.ID) {
			break
		}
	}
}

func TestTheTrashTakesLongNamesCutInsideACharacter(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	// 120 characters of three bytes: the trash's 256 bytes end inside one.
	table := createTable(admin, base.ID, strings.Repeat("表", 120))
	admin.send(http.MethodDelete, apiPrefix+"/tables/"+table.ID.String(), nil).wantStatus(http.StatusNoContent)

	other := createTable(admin, base.ID, "Notes")
	// One byte, then characters of two bytes: byte 256 is inside one.
	long := "x" + strings.Repeat("ä", 200)
	record := addRecords(admin, other, long)[0]
	if deleteRecords(admin, other.ID, record.ID) != 1 {
		t.Fatal("delete the record")
	}

	labels := map[uuid.UUID]string{}
	for _, item := range listTrash(admin, ws.ID) {
		labels[item.ObjectID] = item.Label
	}
	for id, want := range map[uuid.UUID]string{table.ID: strings.Repeat("表", 85), record.ID: "x" + strings.Repeat("ä", 127)} {
		got, ok := labels[id]
		if !ok || !utf8.ValidString(got) || got != want {
			t.Fatalf("trash label of %s = %q (%d bytes), want %q", id, got, len(got), want)
		}
	}
}
