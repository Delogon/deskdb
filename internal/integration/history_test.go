package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/kernel"
)

// recordHistory reads a record's history, all of it when limit is 0.
func recordHistory(c *client, tableID, recordID uuid.UUID) []api.RecordHistoryEntry {
	c.t.Helper()
	var page api.RecordHistoryPage
	c.ok(http.MethodGet, url("tables", tableID.String(), "records", recordID.String(), "history")+"?limit=200", nil, &page)
	return page.Entries
}

// changeOf returns the change an entry made to a field.
func changeOf(t *testing.T, e api.RecordHistoryEntry, fieldID uuid.UUID) api.RecordHistoryChange {
	t.Helper()
	for _, c := range e.Changes {
		if c.FieldID == fieldID {
			return c
		}
	}
	t.Fatalf("entry %s (%s) did not change field %s: %+v", e.ID, e.Action, fieldID, e.Changes)
	return api.RecordHistoryChange{}
}

func labels(v api.RecordHistoryValue) []string {
	out := make([]string, 0, len(v.Items))
	for _, item := range v.Items {
		out = append(out, item.Label)
	}
	return out
}

func rawValue(v api.RecordHistoryValue) string {
	if v.Value == nil {
		return "null"
	}
	raw, _ := json.Marshal(v.Value)
	return string(raw)
}

func TestRecordHistoryFollowsEveryWrite(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	people := createTable(admin, base.ID, "People")
	tasks := createTable(admin, base.ID, "Tasks")
	name := primary(admin, tasks)
	stage := addField(admin, tasks.ID, "Stage", "singleSelect", map[string]any{
		"options": []map[string]string{{"name": "Open", "color": "#2457e6"}, {"name": "Done", "color": "#1a7f37"}},
	})
	open, done := optionIDs(stage)["Open"], optionIDs(stage)["Done"]
	owners := addField(admin, tasks.ID, "Owners", "link", linkBody(people.ID, "", ""))
	ada := addRecords(admin, people, "Ada")[0]
	grace := addRecords(admin, people, "Grace")[0]

	// Creating a record names every value it was created with.
	task := addRecordsWith(admin, tasks.ID, []api.RecordInput{{Values: map[string]any{
		name.ID.String(): "Launch", stage.ID.String(): open,
	}}})[0]
	entries := recordHistory(admin, tasks.ID, task.ID)
	if len(entries) != 1 || entries[0].Action != "create" || entries[0].Source != "web" {
		t.Fatalf("history after create = %+v", entries)
	}
	if entries[0].Actor == nil || entries[0].Actor.ID != admin.session().User.ID || entries[0].Actor.Name == "" {
		t.Fatalf("create entry actor = %+v", entries[0].Actor)
	}
	created := changeOf(t, entries[0], stage.ID)
	if rawValue(created.Old) != "null" || !slices.Equal(labels(created.New), []string{"Open"}) || created.New.Items[0].Color != "#2457e6" {
		t.Fatalf("created stage = %+v", created)
	}

	// An update records old and new values of what it changed, and nothing
	// for a value it wrote again unchanged.
	update := func(values map[string]any) {
		t.Helper()
		admin.ok(http.MethodPatch, url("tables", tasks.ID.String(), "records"),
			api.RecordsUpdate{Records: []api.RecordPatch{{ID: task.ID, Values: values}}}, nil)
	}
	update(map[string]any{name.ID.String(): "Launch v2", stage.ID.String(): done})
	update(map[string]any{name.ID.String(): "Launch v2"})
	entries = recordHistory(admin, tasks.ID, task.ID)
	if len(entries) != 2 || entries[0].Action != "update" {
		t.Fatalf("history after updates = %+v", entries)
	}
	renamed := changeOf(t, entries[0], name.ID)
	if rawValue(renamed.Old) != `"Launch"` || rawValue(renamed.New) != `"Launch v2"` || renamed.FieldName != "Name" {
		t.Fatalf("name change = %+v", renamed)
	}
	if c := changeOf(t, entries[0], stage.ID); !slices.Equal(labels(c.Old), []string{"Open"}) || !slices.Equal(labels(c.New), []string{"Done"}) {
		t.Fatalf("stage change = %+v", c)
	}

	// Linking and unlinking are named as such, and the linked records by
	// their primary value.
	update(map[string]any{owners.ID.String(): []string{ada.ID.String(), grace.ID.String()}})
	update(map[string]any{owners.ID.String(): []string{ada.ID.String()}})
	entries = recordHistory(admin, tasks.ID, task.ID)
	if entries[1].Action != "link" || entries[0].Action != "unlink" {
		t.Fatalf("link actions = %s, %s", entries[1].Action, entries[0].Action)
	}
	if c := changeOf(t, entries[1], owners.ID); !slices.Equal(labels(c.New), []string{"Ada", "Grace"}) || c.FieldType != "link" {
		t.Fatalf("link change = %+v", c)
	}

	// Deleting a linked record unlinks it, and the record that lost the link
	// remembers it.
	if n := deleteRecords(admin, people.ID, ada.ID); n != 1 {
		t.Fatalf("deleted %d people", n)
	}
	entries = recordHistory(admin, tasks.ID, task.ID)
	if c := changeOf(t, entries[0], owners.ID); entries[0].Action != "unlink" ||
		rawValue(c.Old) != `["`+ada.ID.String()+`"]` || rawValue(c.New) != "null" {
		t.Fatalf("unlink by delete = %+v", entries[0])
	}

	// A renamed field shows its new name; a field whose type changed keeps
	// reading its old values the way they were written.
	updateField(admin, stage.ID, map[string]any{"name": "Phase"}).wantStatus(http.StatusOK)
	var preview api.FieldConversionPreview
	admin.ok(http.MethodPost, url("fields", stage.ID.String(), "conversion", "preview"), map[string]any{"type": "text"}, &preview)
	admin.ok(http.MethodPost, url("fields", stage.ID.String(), "conversion"), map[string]any{"type": "text", "token": preview.Token}, nil)
	entries = recordHistory(admin, tasks.ID, task.ID)
	old := entries[len(entries)-2]
	if c := changeOf(t, old, stage.ID); c.FieldName != "Phase" || c.FieldType != "singleSelect" ||
		!slices.Equal(labels(c.New), []string{"Done"}) {
		t.Fatalf("stage change after rename and conversion = %+v", c)
	}

	// Paging walks back through the history without repeats.
	var seen []string
	cursor := ""
	for {
		var page api.RecordHistoryPage
		path := url("tables", tasks.ID.String(), "records", task.ID.String(), "history") + "?limit=2"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		admin.ok(http.MethodGet, path, nil, &page)
		for _, e := range page.Entries {
			seen = append(seen, e.ID)
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	want := make([]string, 0, len(entries))
	for _, e := range entries {
		want = append(want, e.ID)
	}
	if !slices.Equal(seen, want) {
		t.Fatalf("paged ids = %v, want %v", seen, want)
	}
	admin.send(http.MethodGet, url("tables", tasks.ID.String(), "records", task.ID.String(), "history")+"?cursor=x", nil).
		refused(http.StatusUnprocessableEntity, "cursor")

	// The history of a trashed record comes back with it, and goes when the
	// record is purged.
	if n := deleteRecords(admin, tasks.ID, task.ID); n != 1 {
		t.Fatalf("deleted %d tasks", n)
	}
	restore(admin, trashItem(admin, ws.ID, "record", task.ID)).wantStatus(http.StatusOK)
	entries = recordHistory(admin, tasks.ID, task.ID)
	if entries[0].Action != "restore" || entries[1].Action != "delete" || entries[len(entries)-1].Action != "create" {
		t.Fatalf("history after delete and restore = %+v", entries)
	}
	if c := changeOf(t, entries[1], name.ID); rawValue(c.Old) != `"Launch v2"` || rawValue(c.New) != "null" {
		t.Fatalf("delete change = %+v", c)
	}
	deleteRecords(admin, tasks.ID, task.ID)
	purge(admin, trashItem(admin, ws.ID, "record", task.ID)).wantStatus(http.StatusNoContent)
	if n := s.count(`SELECT count(*) FROM deskdb.record_history WHERE record_id = $1`, task.ID); n != 0 {
		t.Fatalf("purged record left %d history entries", n)
	}

	// A purged table takes the history of its records with it.
	addRecords(admin, tasks, "Another")
	if n := s.count(`SELECT count(*) FROM deskdb.record_history WHERE table_id = $1`, tasks.ID); n == 0 {
		t.Fatal("tasks have no history")
	}
	admin.send(http.MethodDelete, url("tables", tasks.ID.String()), nil).wantStatus(http.StatusNoContent)
	purge(admin, trashItem(admin, ws.ID, "table", tasks.ID)).wantStatus(http.StatusNoContent)
	if n := s.count(`SELECT count(*) FROM deskdb.record_history WHERE table_id = $1`, tasks.ID); n != 0 {
		t.Fatalf("purged table left %d history entries", n)
	}
}

func TestRecordHistoryNamesItsSource(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.DataDir = t.TempDir() })
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	name := primary(admin, table)
	files := addField(admin, table.ID, "Files", "attachment", nil)

	// An import.
	plan, _ := json.Marshal(api.ImportPlan{Mode: "append", HasHeader: true, Columns: []api.ImportColumnMap{
		{Index: 0, Action: "map", FieldID: &name.ID},
	}})
	sendMultipart(admin, url("tables", table.ID.String(), "import"), map[string]string{"plan": string(plan)},
		"file", "tasks.csv", []byte("Name\nImported\n")).wantStatus(http.StatusOK)
	var page api.RecordsPage
	admin.ok(http.MethodPost, url("tables", table.ID.String(), "records", "query"), api.RecordsQuery{}, &page)
	if len(page.Records) != 1 {
		t.Fatalf("imported records = %+v", page.Records)
	}
	imported := page.Records[0]
	if e := recordHistory(admin, table.ID, imported.ID); len(e) != 1 || e[0].Source != "import" || e[0].Action != "create" {
		t.Fatalf("history of an imported record = %+v", e)
	}

	// A form.
	var form api.View
	admin.ok(http.MethodPost, url("tables", table.ID.String(), "views"), map[string]any{"name": "Intake", "kind": "form"}, &form)
	admin.send(http.MethodPatch, url("views", form.ID.String()), map[string]any{"config": map[string]any{
		"form": map[string]any{"fields": []any{map[string]any{"fieldId": name.ID}}},
	}}).wantStatus(http.StatusOK)
	var submitted []api.Record
	admin.ok(http.MethodPost, url("tables", table.ID.String(), "records"), api.RecordsCreate{
		FormViewID: &form.ID, Records: []api.RecordInput{{Values: map[string]any{name.ID.String(): "Requested"}}},
	}, &submitted)
	if e := recordHistory(admin, table.ID, submitted[0].ID); len(e) != 1 || e[0].Source != "form" {
		t.Fatalf("history of a form submission = %+v", e)
	}

	// Files are named by their name.
	path := url("tables", table.ID.String(), "records", imported.ID.String(), "fields", files.ID.String(), "attachments")
	uploadAttachment(admin, path, "notes.txt", []byte("hello")).wantStatus(http.StatusCreated)
	e := recordHistory(admin, table.ID, imported.ID)
	if c := changeOf(t, e[0], files.ID); e[0].Action != "update" || !slices.Equal(labels(c.New), []string{"notes.txt"}) {
		t.Fatalf("attachment history = %+v", e[0])
	}

	// An API token.
	bot := s.withToken(createToken(admin, "Sync", accessWrite, ws.ID).Secret)
	viaAPI := addRecords(bot, table, "From the API")[0]
	if e := recordHistory(admin, table.ID, viaAPI.ID); len(e) != 1 || e[0].Source != "api" {
		t.Fatalf("history of a record written with a token = %+v", e)
	}

	// The source travels with the context, for automations and API tokens.
	if got := history.SourceFrom(history.WithSource(context.Background(), history.SourceAutomation)); got != history.SourceAutomation {
		t.Fatalf("source = %s", got)
	}
	if got := history.SourceFrom(context.Background()); got != history.SourceWeb {
		t.Fatalf("default source = %s", got)
	}
}

func TestRecordHistoryRetention(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	records := addRecords(admin, table, "Old", "New")
	ensureHistoryBack(t, s, 401) // M7-D03: the history is partitioned by month
	if _, err := s.pool.Exec(context.Background(),
		`UPDATE deskdb.record_history SET created_at = now() - interval '400 days' WHERE record_id = $1`, records[0].ID); err != nil {
		t.Fatal(err)
	}
	if n, err := history.Prune(context.Background(), s.pool, 0); err != nil || n != 0 {
		t.Fatalf("pruning with no retention removed %d: %v", n, err)
	}
	n, err := history.Prune(context.Background(), s.pool, 365*24*time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("pruned %d entries: %v", n, err)
	}
	if e := recordHistory(admin, table.ID, records[0].ID); len(e) != 0 {
		t.Fatalf("old history kept: %+v", e)
	}
	if e := recordHistory(admin, table.ID, records[1].ID); len(e) != 1 {
		t.Fatalf("recent history = %+v", e)
	}
}
