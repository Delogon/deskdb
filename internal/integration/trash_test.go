package integration

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

func TestARecordInTheTrashComesBackAsItWas(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	created := addRecords(admin, table, "Gone")[0]

	// Deleting moves the record to the trash, under its name.
	if n := deleteRecords(admin, table.ID, created.ID); n != 1 {
		t.Fatalf("%d records deleted, want 1", n)
	}
	getRecord(admin, table.ID, created.ID).refused(http.StatusNotFound, "record not found")
	if got := query(admin, table.ID, api.RecordsQuery{}).Records; len(got) != 0 {
		t.Fatalf("the table still holds %+v", got)
	}
	item := trashItem(admin, ws.ID, "record", created.ID)
	if item.Label != "Gone" || item.ParentID == nil || *item.ParentID != table.ID {
		t.Fatalf("the trash entry is %+v", item)
	}

	// Restoring brings it back exactly as it was.
	restore(admin, item).wantStatus(http.StatusOK)
	var back api.Record
	getRecord(admin, table.ID, created.ID).into(&back)
	if back.ID != created.ID || !back.CreatedAt.Equal(created.CreatedAt) || !sameJSON(back.Values, created.Values) {
		t.Fatalf("the record came back as %+v, want %+v", back, created)
	}
	for _, left := range listTrash(admin, ws.ID) {
		if left.Kind == "record" {
			t.Fatalf("the restored record is still in the trash: %+v", left)
		}
	}

	// Purged, it is gone for good: nothing is left to restore.
	deleteRecords(admin, table.ID, created.ID)
	item = trashItem(admin, ws.ID, "record", created.ID)
	purge(admin, item).wantStatus(http.StatusNoContent)
	getRecord(admin, table.ID, created.ID).wantStatus(http.StatusNotFound)
	restore(admin, item).wantStatus(http.StatusNotFound)
	if got := listTrash(admin, ws.ID); len(got) != 0 {
		t.Fatalf("the trash still holds %+v", got)
	}
	// Both steps are in the audit log.
	for _, action := range []string{"trash.restore", "trash.purge"} {
		if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1`, action); n != 1 {
			t.Fatalf("the audit log holds %d rows for %s, want 1", n, action)
		}
	}
}

func TestRestoreRecordBatchIsAtomic(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	other := createTable(admin, base.ID, "Another table")
	rows := addRecords(admin, table, "First", "Second")
	name := primary(admin, table)
	admin.send(http.MethodPatch, apiPrefix+"/fields/"+name.ID.String(), map[string]any{"unique": true}).wantStatus(http.StatusOK)
	ids := []uuid.UUID{rows[0].ID, rows[1].ID}
	var deleted struct {
		Deleted  int         `json:"deleted"`
		TrashIDs []uuid.UUID `json:"trashIds"`
	}
	path := apiPrefix + "/tables/" + table.ID.String()
	admin.ok(http.MethodPost, path+"/records/delete", map[string]any{"ids": ids}, &deleted)
	if deleted.Deleted != 2 || len(deleted.TrashIDs) != 2 {
		t.Fatalf("expected two deleted records with their trash IDs, got %+v", deleted)
	}

	body := map[string]any{"trashIds": deleted.TrashIDs}
	admin.send(http.MethodPost, apiPrefix+"/tables/"+other.ID.String()+"/trash/restore-records", body).wantStatus(http.StatusNotFound)
	missing := uuid.MustParse("ffffffff-ffff-ffff-ffff-ffffffffffff")
	admin.send(http.MethodPost, path+"/trash/restore-records", map[string]any{
		"trashIds": []uuid.UUID{deleted.TrashIDs[0], missing},
	}).wantStatus(http.StatusNotFound)
	if got := query(admin, table.ID, api.RecordsQuery{}).Records; len(got) != 0 {
		t.Fatalf("failed batch restored records: %+v", got)
	}
	entries := listTrash(admin, ws.ID)
	slices.SortFunc(entries, func(a, b api.TrashItem) int { return strings.Compare(a.ID.String(), b.ID.String()) })
	// The last entry conflicts with a live record. The earlier insert must also roll back.
	blocker := addRecords(admin, table, entries[1].Label)[0]
	admin.send(http.MethodPost, path+"/trash/restore-records", body).wantStatus(http.StatusConflict)
	if got := query(admin, table.ID, api.RecordsQuery{}).Records; len(got) != 1 || got[0].ID != blocker.ID {
		t.Fatalf("the failed batch changed the live records: %+v", got)
	}
	admin.send(http.MethodPatch, path+"/records", api.RecordsUpdate{Records: []api.RecordPatch{{
		ID: blocker.ID, Values: map[string]any{name.ID.String(): "Different name"},
	}}}).wantStatus(http.StatusOK)

	var restored []api.TrashItem
	admin.ok(http.MethodPost, path+"/trash/restore-records", body, &restored)
	if len(restored) != 2 || len(listTrash(admin, ws.ID)) != 0 {
		t.Fatalf("expected both records to leave the trash, restored %+v", restored)
	}
	for _, want := range rows {
		var got api.Record
		getRecord(admin, table.ID, want.ID).into(&got)
		if got.ID != want.ID || !got.CreatedAt.Equal(want.CreatedAt) || !sameJSON(got.Values, want.Values) {
			t.Fatalf("restored %+v, want %+v", got, want)
		}
	}
}

func TestAFieldKeepsItsColumnUntilItIsPurged(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	scratch := addField(admin, table.ID, "Scratch", "text", nil)
	trashField := func() {
		admin.send(http.MethodDelete, apiPrefix+"/fields/"+scratch.ID.String(), nil).wantStatus(http.StatusNoContent)
	}

	// In the trash, the field is gone from the table. Its column stays, so
	// nothing is lost while the field can still come back.
	scratchColumn := s.columnOf(scratch)
	notesColumn := s.columnOf(fieldNamed(admin, getTable(admin, table.ID), "Notes"))
	trashField()
	for _, f := range getTable(admin, table.ID).Fields {
		if f.ID == scratch.ID {
			t.Fatal("a field in the trash is still listed")
		}
	}
	if _, has := s.columns(table.ID)[scratchColumn]; !has {
		t.Fatal("the column was dropped before the field was purged")
	}
	item := trashItem(admin, ws.ID, "field", scratch.ID)

	// Back, with the same id.
	restore(admin, item).wantStatus(http.StatusOK)
	if got := fieldNamed(admin, getTable(admin, table.ID), "Scratch"); got.ID != scratch.ID {
		t.Fatalf("the field came back as %s", got.ID)
	}

	// Purged, the column goes with it.
	trashField()
	purge(admin, trashItem(admin, ws.ID, "field", scratch.ID)).wantStatus(http.StatusNoContent)
	if _, has := s.columns(table.ID)[scratchColumn]; has {
		t.Fatal("the column is still there after the purge")
	}
	if n := s.count(`SELECT count(*) FROM deskdb.fields WHERE id = $1`, scratch.ID); n != 0 {
		t.Fatalf("%d rows of the field are left", n)
	}
	// The other fields lost nothing.
	if _, has := s.columns(table.ID)[notesColumn]; !has {
		t.Fatalf("the Notes field lost its column; the columns are %v", s.columns(table.ID))
	}
}

func TestATableKeepsItsRowsUntilItIsPurged(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Scratch")
	addRecords(admin, table, "Kept", "While trashed")
	schema, physical := s.physical(table.ID)
	trashTable := func() {
		admin.send(http.MethodDelete, apiPrefix+"/tables/"+table.ID.String(), nil).wantStatus(http.StatusNoContent)
	}
	listed := func() bool {
		return slices.ContainsFunc(listTables(admin, base.ID), func(t api.TableSummary) bool { return t.ID == table.ID })
	}

	trashTable()
	if listed() {
		t.Fatal("a table in the trash is still listed")
	}
	admin.send(http.MethodGet, apiPrefix+"/tables/"+table.ID.String(), nil).refused(http.StatusNotFound, "table not found")
	if !s.sqlTableExists(schema, physical) {
		t.Fatal("the rows were dropped before the table was purged")
	}
	item := trashItem(admin, ws.ID, "table", table.ID)

	// Back, with its rows.
	restore(admin, item).wantStatus(http.StatusOK)
	if !listed() {
		t.Fatal("the restored table is not listed")
	}
	if got := len(query(admin, table.ID, api.RecordsQuery{}).Records); got != 2 {
		t.Fatalf("the restored table holds %d records, want 2", got)
	}

	// Purged, the table goes, and so do the trash entries of what was inside.
	lost := addField(admin, table.ID, "Lost", "text", nil)
	addRecords(admin, table, "Also gone")
	admin.send(http.MethodDelete, apiPrefix+"/fields/"+lost.ID.String(), nil).wantStatus(http.StatusNoContent)
	trashTable()
	if got := len(listTrash(admin, ws.ID)); got != 2 {
		t.Fatalf("the trash holds %d items, want the field and the table", got)
	}
	purge(admin, trashItem(admin, ws.ID, "table", table.ID)).wantStatus(http.StatusNoContent)
	if s.sqlTableExists(schema, physical) {
		t.Fatal("the table is still in PostgreSQL after the purge")
	}
	if n := s.count(`SELECT count(*) FROM deskdb.tables WHERE id = $1`, table.ID); n != 0 {
		t.Fatalf("%d rows of the table are left", n)
	}
	if got := listTrash(admin, ws.ID); len(got) != 0 {
		t.Fatalf("the trash still holds %+v", got)
	}
}

func TestABaseKeepsItsSchemaUntilItIsPurged(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Scratch")
	table := firstTable(admin, base.ID)
	addRecords(admin, getTable(admin, table.ID), "Kept")
	schema := s.schemaOf(base.ID)
	baseURL := apiPrefix + "/bases/" + base.ID.String()
	trashBase := func() {
		admin.send(http.MethodDelete, baseURL, nil).wantStatus(http.StatusNoContent)
	}

	trashBase()
	admin.send(http.MethodGet, baseURL, nil).refused(http.StatusNotFound, "base not found")
	if !s.schemaExists(schema) {
		t.Fatal("the schema was dropped before the base was purged")
	}
	item := trashItem(admin, ws.ID, "base", base.ID)

	// Back, with its tables and rows.
	restore(admin, item).wantStatus(http.StatusOK)
	if got := listTables(admin, base.ID); len(got) != 1 || got[0].ID != table.ID {
		t.Fatalf("the restored base holds %+v", got)
	}
	if got := len(query(admin, table.ID, api.RecordsQuery{}).Records); got != 1 {
		t.Fatalf("the restored base holds %d records, want 1", got)
	}

	// Purged, the schema goes with everything in it, and so does the trash
	// entry of a table that was trashed on its own first.
	other := createTable(admin, base.ID, "Trashed first")
	admin.send(http.MethodDelete, apiPrefix+"/tables/"+other.ID.String(), nil).wantStatus(http.StatusNoContent)
	trashBase()
	if got := len(listTrash(admin, ws.ID)); got != 2 {
		t.Fatalf("the trash holds %d items, want the table and the base", got)
	}
	purge(admin, trashItem(admin, ws.ID, "base", base.ID)).wantStatus(http.StatusNoContent)
	if s.schemaExists(schema) {
		t.Fatal("the schema is still in PostgreSQL after the purge")
	}
	if n := s.count(`SELECT count(*) FROM deskdb.bases WHERE id = $1`, base.ID); n != 0 {
		t.Fatalf("%d rows of the base are left", n)
	}
	if got := listTrash(admin, ws.ID); len(got) != 0 {
		t.Fatalf("the trash still holds %+v", got)
	}
}

func TestThingsComeBackFromTheOutsideIn(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	field := addField(admin, table.ID, "Scratch", "text", nil)
	record := addRecords(admin, table, "Buried")[0]

	// A field and a record are trashed, then the table they are in, then
	// the base the table is in.
	deleteRecords(admin, table.ID, record.ID)
	admin.send(http.MethodDelete, apiPrefix+"/fields/"+field.ID.String(), nil).wantStatus(http.StatusNoContent)
	admin.send(http.MethodDelete, apiPrefix+"/tables/"+table.ID.String(), nil).wantStatus(http.StatusNoContent)
	admin.send(http.MethodDelete, apiPrefix+"/bases/"+base.ID.String(), nil).wantStatus(http.StatusNoContent)
	entry := func(kind string, id uuid.UUID) api.TrashItem { return trashItem(admin, ws.ID, kind, id) }
	baseItem := entry("base", base.ID)
	tableItem := entry("table", table.ID)
	fieldItem := entry("field", field.ID)
	recordItem := entry("record", record.ID)

	// Nothing inside can come back before what it is inside.
	restore(admin, fieldItem).refused(http.StatusUnprocessableEntity, "Restore the field's table before the field itself.")
	restore(admin, recordItem).refused(http.StatusUnprocessableEntity, "Restore the record's table before the record itself.")
	restore(admin, tableItem).refused(http.StatusUnprocessableEntity, "Restore the table's base before the table itself.")

	// In order: the base, the table, then what is in the table.
	restore(admin, baseItem).wantStatus(http.StatusOK)
	if listed := len(listTables(admin, base.ID)); listed != 1 {
		t.Fatalf("the restored base lists %d tables, want only the one that was never trashed", listed)
	}
	restore(admin, tableItem).wantStatus(http.StatusOK)
	for _, f := range getTable(admin, table.ID).Fields {
		if f.ID == field.ID {
			t.Fatal("the field came back with its table")
		}
	}
	getRecord(admin, table.ID, record.ID).wantStatus(http.StatusNotFound)

	restore(admin, fieldItem).wantStatus(http.StatusOK)
	restore(admin, recordItem).wantStatus(http.StatusOK)
	if got := fieldNamed(admin, getTable(admin, table.ID), "Scratch"); got.ID != field.ID {
		t.Fatalf("the field came back as %s", got.ID)
	}
	getRecord(admin, table.ID, record.ID).wantStatus(http.StatusOK)
	if got := listTrash(admin, ws.ID); len(got) != 0 {
		t.Fatalf("the trash still holds %+v", got)
	}
}

func TestAFieldWaitsForItsTablesBase(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Notes")
	table := createTable(admin, base.ID, "Drafts")
	field := addField(admin, table.ID, "Draft", "text", nil)

	// The table itself is not in the trash. Only its base is.
	admin.send(http.MethodDelete, apiPrefix+"/fields/"+field.ID.String(), nil).wantStatus(http.StatusNoContent)
	admin.send(http.MethodDelete, apiPrefix+"/bases/"+base.ID.String(), nil).wantStatus(http.StatusNoContent)
	fieldItem := trashItem(admin, ws.ID, "field", field.ID)
	baseItem := trashItem(admin, ws.ID, "base", base.ID)

	// The field waits for the base, and says so.
	restore(admin, fieldItem).refused(http.StatusUnprocessableEntity, "Restore the table's base before the field itself.")
	restore(admin, baseItem).wantStatus(http.StatusOK)
	restore(admin, fieldItem).wantStatus(http.StatusOK)
	if got := fieldNamed(admin, getTable(admin, table.ID), "Draft"); got.ID != field.ID {
		t.Fatalf("the field came back as %s", got.ID)
	}
}

func TestTheTrashIsListedMostRecentFirst(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	second := createTable(admin, base.ID, "Trashed second")
	first := createTable(admin, base.ID, "Trashed first")
	admin.send(http.MethodDelete, apiPrefix+"/tables/"+first.ID.String(), nil).wantStatus(http.StatusNoContent)
	admin.send(http.MethodDelete, apiPrefix+"/tables/"+second.ID.String(), nil).wantStatus(http.StatusNoContent)

	items := listTrash(admin, ws.ID)
	if len(items) != 2 || items[0].ObjectID != second.ID || items[1].ObjectID != first.ID {
		t.Fatalf("the trash lists %+v, want the second table first", items)
	}
	for _, item := range items {
		if item.Kind != "table" || item.Label == "" || item.ParentID == nil || *item.ParentID != base.ID || item.DeletedAt.IsZero() {
			t.Fatalf("a trash entry is incomplete: %+v", item)
		}
	}
}

func TestARecordWithAutoNumberRestoresWithItsNumber(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tickets")
	num := addField(admin, table.ID, "Ticket #", "autoNumber", nil)

	created := addRecords(admin, table, "First", "Second")
	first := created[0]
	deleteRecords(admin, table.ID, first.ID)

	item := trashItem(admin, ws.ID, "record", first.ID)
	restore(admin, item).wantStatus(http.StatusOK)

	var back api.Record
	getRecord(admin, table.ID, first.ID).into(&back)
	if !sameJSON(back.Values[num.ID.String()], first.Values[num.ID.String()]) {
		t.Fatalf("restored autoNumber = %v, want %v", back.Values[num.ID.String()], first.Values[num.ID.String()])
	}

	// New records continue from the next sequence number.
	third := addRecords(admin, table, "Third")[0]
	if !sameJSON(third.Values[num.ID.String()], 3) {
		t.Fatalf("next autoNumber = %v, want 3", third.Values[num.ID.String()])
	}
}

// A link field has no column of its own: purging it from the trash drops
// nothing in PostgreSQL and must not fail.
func TestALinkFieldCanBePurged(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Links")
	people := createTable(admin, base.ID, "People")
	tasks := createTable(admin, base.ID, "Tasks")
	owners := addField(admin, tasks.ID, "Owners", "link", linkBody(people.ID, "", ""))
	admin.send(http.MethodDelete, apiPrefix+"/fields/"+owners.ID.String(), nil).wantStatus(http.StatusNoContent)
	purge(admin, trashItem(admin, ws.ID, "field", owners.ID)).wantStatus(http.StatusNoContent)
	if n := s.count(`SELECT count(*) FROM deskdb.fields WHERE id = $1`, owners.ID); n != 0 {
		t.Fatalf("%d rows of the field are left", n)
	}
}
