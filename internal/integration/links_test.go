package integration

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/fieldtypes"
)

// linkBody is the options of a link field, as a client sends them.
func linkBody(targetTableID uuid.UUID, relation, deleteBehavior string) map[string]any {
	body := map[string]any{"targetTableId": targetTableID.String()}
	if relation != "" {
		body["relation"] = relation
	}
	if deleteBehavior != "" {
		body["deleteBehavior"] = deleteBehavior
	}
	return body
}

// linked reads the linked record ids of one record's link field.
func linked(t *testing.T, record api.Record, field api.Field) []uuid.UUID {
	t.Helper()
	raw, ok := record.Values[field.ID.String()]
	if !ok {
		return nil
	}
	list, ok := raw.([]any)
	if !ok {
		t.Fatalf("the value of %q is %#v, want a list", field.Name, raw)
	}
	out := make([]uuid.UUID, 0, len(list))
	for _, entry := range list {
		text, ok := entry.(string)
		if !ok {
			t.Fatalf("a linked record id is %#v, want text", entry)
		}
		id, err := uuid.Parse(text)
		if err != nil {
			t.Fatalf("linked record id %q: %v", text, err)
		}
		out = append(out, id)
	}
	return out
}

// oneToManyBase returns two tables of one base, ready for a link.
func oneToManyBase(t *testing.T) (*server, *client, api.WorkspaceInfo, api.Base, api.Table, api.Table) {
	t.Helper()
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	tasks := createTable(admin, base.ID, "Tasks")
	people := createTable(admin, base.ID, "People")
	return s, admin, ws, base, tasks, people
}

func TestALinkFieldIsConfiguredByTableIDAndKeepsNoColumn(t *testing.T) {
	s, admin, _, base, tasks, people := oneToManyBase(t)
	before := s.columns(tasks.ID)

	// One-to-many: a task lists the people it involves; each person belongs to
	// one task only.
	owners := addField(admin, tasks.ID, "Owners", "link", linkBody(people.ID, "oneToMany", "blockDelete"))
	if owners.Link == nil {
		t.Fatalf("the field carries no link configuration: %+v", owners)
	}
	if owners.Link.TargetTableID != people.ID || owners.Link.Relation != fieldtypes.RelationOneToMany ||
		owners.Link.DeleteBehavior != fieldtypes.DeleteBlockDelete || owners.Link.SelfLink {
		t.Fatalf("the link configuration is %+v", owners.Link)
	}
	if !owners.Virtual || owners.Sortable || owners.ReadOnly {
		t.Fatalf("a link is a virtual, unsortable, writable field: %+v", owners)
	}
	if !slices.Equal(owners.FilterOperators, []string{"eq", "neq", "isEmpty", "isNotEmpty", "descendant_of", "ancestor_of", "within_links_of"}) {
		t.Fatalf("the link offers %v", owners.FilterOperators)
	}

	// Many-to-many, and a link from the same table to itself.
	tags := createTable(admin, base.ID, "Tags")
	addField(admin, tasks.ID, "Tags", "link", linkBody(tags.ID, "manyToMany", "clearReference"))
	related := addField(admin, tasks.ID, "Related", "link", linkBody(tasks.ID, "", ""))
	if related.Link == nil || !related.Link.SelfLink || related.Link.Relation != fieldtypes.RelationManyToMany ||
		related.Link.DeleteBehavior != fieldtypes.DeleteClearReference {
		t.Fatalf("a self-link is %+v, want many to many with cleared references", related.Link)
	}

	// The base table keeps exactly the columns it had: a link adds none.
	if after := s.columns(tasks.ID); !sameJSON(before, after) {
		t.Fatalf("the table columns changed from %v to %v", before, after)
	}
	// A reload from the server reports the same configuration.
	fresh := fieldNamed(admin, getTable(admin, tasks.ID), "Owners")
	if fresh.Link == nil || *fresh.Link != *owners.Link {
		t.Fatalf("the stored link is %+v, want %+v", fresh.Link, owners.Link)
	}
}

func TestALinkCannotPointAtAnotherBaseAndNamesWhatItNeeds(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	first := createBase(admin, ws.ID, "First")
	second := createBase(admin, ws.ID, "Second")
	tasks := createTable(admin, first.ID, "Tasks")
	other := createTable(admin, second.ID, "Elsewhere")

	// Cross-base is refused, naming the rule.
	admin.send(http.MethodPost, apiPrefix+"/tables/"+tasks.ID.String()+"/fields", map[string]any{
		"name": "Elsewhere", "type": "link", "options": linkBody(other.ID, "", ""),
	}).refused(http.StatusUnprocessableEntity, "same base")

	// So is a table that does not exist, and a link without a table.
	admin.send(http.MethodPost, apiPrefix+"/tables/"+tasks.ID.String()+"/fields", map[string]any{
		"name": "Nowhere", "type": "link", "options": linkBody(uuid.New(), "", ""),
	}).refused(http.StatusUnprocessableEntity, "does not exist")
	admin.send(http.MethodPost, apiPrefix+"/tables/"+tasks.ID.String()+"/fields", map[string]any{
		"name": "Nothing", "type": "link",
	}).refused(http.StatusUnprocessableEntity, "links to")

	// A table in the trash cannot be linked either.
	trashed := createTable(admin, first.ID, "Trashed")
	admin.send(http.MethodDelete, apiPrefix+"/tables/"+trashed.ID.String(), nil).wantStatus(http.StatusNoContent)
	admin.send(http.MethodPost, apiPrefix+"/tables/"+tasks.ID.String()+"/fields", map[string]any{
		"name": "Trashed", "type": "link", "options": linkBody(trashed.ID, "", ""),
	}).refused(http.StatusUnprocessableEntity, "trash")
}

func TestLinkedRecordIDsAreReadAndWrittenInOrder(t *testing.T) {
	s, admin, _, _, tasks, _ := oneToManyBase(t)
	tags := createTable(admin, tasks.BaseID, "Tags")
	tagField := addField(admin, tasks.ID, "Tags", "link", linkBody(tags.ID, "manyToMany", ""))
	task := addRecords(admin, tasks, "Write the brief")[0]
	tagRecords := addRecords(admin, tags, "red", "green", "blue")

	// The order the client writes is the order it reads back.
	wanted := []uuid.UUID{tagRecords[2].ID, tagRecords[0].ID}
	updated := updateRecords(admin, tasks.ID, api.RecordPatch{ID: task.ID, Values: map[string]any{
		tagField.ID.String(): []string{wanted[0].String(), wanted[1].String()},
	}})
	if got := linked(t, updated[0], tagField); !slices.Equal(got, wanted) {
		t.Fatalf("the links read back as %v, want %v", got, wanted)
	}
	// A page read returns them in the same order, and a single read too.
	page := query(admin, tasks.ID, api.RecordsQuery{})
	if got := linked(t, page.Records[0], tagField); !slices.Equal(got, wanted) {
		t.Fatalf("the page reports %v, want %v", got, wanted)
	}
	var one api.Record
	getRecord(admin, tasks.ID, task.ID).into(&one)
	if got := linked(t, one, tagField); !slices.Equal(got, wanted) {
		t.Fatalf("one record reports %v, want %v", got, wanted)
	}

	// An empty list clears the field, and an absent value stays empty.
	cleared := updateRecords(admin, tasks.ID, api.RecordPatch{ID: task.ID, Values: map[string]any{
		tagField.ID.String(): []string{},
	}})
	if got := linked(t, cleared[0], tagField); len(got) != 0 {
		t.Fatalf("a cleared link still holds %v", got)
	}
	wrongTable := []api.RecordInput{{Values: map[string]any{
		primary(admin, tasks).ID.String(): "Grows up",
		tagField.ID.String():              []string{task.ID.String()},
	}}}
	admin.send(http.MethodPost, apiPrefix+"/tables/"+tasks.ID.String()+"/records",
		api.RecordsCreate{Records: wrongTable}).refused(http.StatusUnprocessableEntity, "does not exist")

	// The same record twice in one value is refused rather than silently merged.
	dup := api.RecordPatch{ID: task.ID, Values: map[string]any{
		tagField.ID.String(): []string{tagRecords[0].ID.String(), tagRecords[0].ID.String()},
	}}
	admin.send(http.MethodPatch, apiPrefix+"/tables/"+tasks.ID.String()+"/records",
		api.RecordsUpdate{Records: []api.RecordPatch{dup}}).refused(http.StatusUnprocessableEntity, "twice")

	// The database refuses a duplicate edge even when a client writes one
	// straight into the links table.
	for i := 0; i < 2; i++ {
		_, err := s.pool.Exec(context.Background(),
			`INSERT INTO deskdb.links (field_id, source_record_id, target_record_id) VALUES ($1, $2, $3)`,
			tagField.ID, task.ID, tagRecords[0].ID)
		if i == 1 && err == nil {
			t.Fatal("a duplicate link was stored")
		}
	}
}

func TestAOneToManyLinkKeepsEachLinkedRecordInOneList(t *testing.T) {
	s, admin, _, _, tasks, people := oneToManyBase(t)
	owners := addField(admin, tasks.ID, "Owner of", "link", linkBody(people.ID, "oneToMany", "clearReference"))
	taskRecords := addRecords(admin, tasks, "First task", "Second task")
	person := addRecords(admin, people, "Ada")[0]

	updateRecords(admin, tasks.ID, api.RecordPatch{ID: taskRecords[0].ID, Values: map[string]any{
		owners.ID.String(): []string{person.ID.String()},
	}})
	// The same person cannot be claimed by a second task: the database refuses
	// it, and the API says which field it is about.
	admin.send(http.MethodPatch, apiPrefix+"/tables/"+tasks.ID.String()+"/records",
		api.RecordsUpdate{Records: []api.RecordPatch{{ID: taskRecords[1].ID, Values: map[string]any{
			owners.ID.String(): []string{person.ID.String()},
		}}}}).refused(http.StatusConflict, "one to many")

	// A many-to-many link allows it, which is the difference between the two.
	tags := createTable(admin, tasks.BaseID, "Tags")
	tag := addRecords(admin, tags, "shared")[0]
	tagField := addField(admin, tasks.ID, "Tags", "link", linkBody(tags.ID, "manyToMany", ""))
	updateRecords(admin, tasks.ID,
		api.RecordPatch{ID: taskRecords[0].ID, Values: map[string]any{tagField.ID.String(): []string{tag.ID.String()}}},
		api.RecordPatch{ID: taskRecords[1].ID, Values: map[string]any{tagField.ID.String(): []string{tag.ID.String()}}},
	)
	if n := s.count(`SELECT count(*) FROM deskdb.links WHERE field_id = $1`, tagField.ID); n != 2 {
		t.Fatalf("the many-to-many link holds %d edges, want 2", n)
	}

	// Making the link one-to-many while a record is claimed twice is refused
	// before the values can break.
	admin.send(http.MethodPatch, apiPrefix+"/fields/"+tagField.ID.String(), map[string]any{
		"options": linkBody(tags.ID, "oneToMany", ""),
	}).refused(http.StatusConflict, "already link")
}

func TestConcurrentLinkWritesCannotBothClaimTheSameRecord(t *testing.T) {
	s, admin, _, _, tasks, people := oneToManyBase(t)
	owners := addField(admin, tasks.ID, "Owner of", "link", linkBody(people.ID, "oneToMany", "clearReference"))
	taskRecords := addRecords(admin, tasks, "First task", "Second task")
	person := addRecords(admin, people, "Ada")[0]

	// Two writers claim the same person at the same time. The database holds
	// one of them back until the other finishes, and then refuses it.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	first, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Rollback(context.Background()) }()
	if _, err := first.Exec(ctx,
		`INSERT INTO deskdb.links (field_id, source_record_id, target_record_id) VALUES ($1, $2, $3)`,
		owners.ID, taskRecords[0].ID, person.ID); err != nil {
		t.Fatalf("first claim: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	secondErr := make(chan error, 1)
	go func() {
		defer wg.Done()
		second, err := s.pool.Begin(ctx)
		if err != nil {
			secondErr <- err
			return
		}
		defer func() { _ = second.Rollback(context.Background()) }()
		_, err = second.Exec(ctx,
			`INSERT INTO deskdb.links (field_id, source_record_id, target_record_id) VALUES ($1, $2, $3)`,
			owners.ID, taskRecords[1].ID, person.ID)
		secondErr <- err
	}()
	// The second writer waits for the first to commit or roll back.
	time.Sleep(300 * time.Millisecond)
	if err := first.Commit(ctx); err != nil {
		t.Fatalf("commit the first claim: %v", err)
	}
	wg.Wait()
	if err := <-secondErr; err == nil {
		t.Fatal("two records claimed the same linked record at once")
	} else if db.UniqueConstraintName(err) != "links_one_to_many_claim" {
		t.Fatalf("the second claim failed with %v, want the cardinality trigger", err)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.links WHERE field_id = $1`, owners.ID); n != 1 {
		t.Fatalf("the link holds %d edges, want 1", n)
	}
}

func TestDeletingALinkedRecordClearsOrBlocksTheReference(t *testing.T) {
	s, admin, ws, _, tasks, people := oneToManyBase(t)
	// Watching is a clearing link from a task to a person; Tasks is a blocking
	// link from a person to a task.
	watching := addField(admin, tasks.ID, "Watching", "link", linkBody(people.ID, "manyToMany", "clearReference"))
	blocking := addField(admin, people.ID, "Tasks", "link", linkBody(tasks.ID, "manyToMany", "blockDelete"))
	taskRecords := addRecords(admin, tasks, "One", "Two")
	person := addRecords(admin, people, "Ada")[0]
	updateRecords(admin, tasks.ID,
		api.RecordPatch{ID: taskRecords[0].ID, Values: map[string]any{watching.ID.String(): []string{person.ID.String()}}},
		api.RecordPatch{ID: taskRecords[1].ID, Values: map[string]any{watching.ID.String(): []string{person.ID.String()}}},
	)
	updateRecords(admin, people.ID, api.RecordPatch{ID: person.ID, Values: map[string]any{
		blocking.ID.String(): []string{taskRecords[0].ID.String(), taskRecords[1].ID.String()},
	}})

	// A blocking link refuses the delete and changes nothing.
	admin.send(http.MethodPost, apiPrefix+"/tables/"+tasks.ID.String()+"/records/delete", map[string]any{
		"ids": []uuid.UUID{taskRecords[0].ID},
	}).refused(http.StatusConflict, "blocks deleting")
	if got := query(admin, tasks.ID, api.RecordsQuery{}).Records; len(got) != 2 {
		t.Fatalf("the refused delete left %d tasks, want 2", len(got))
	}

	// Removing the link field that blocks frees the record again.
	admin.send(http.MethodDelete, apiPrefix+"/fields/"+blocking.ID.String(), nil).wantStatus(http.StatusNoContent)

	// Clearing a reference is the default: deleting a person drops the link
	// from both tasks, in the same transaction.
	if n := deleteRecords(admin, people.ID, person.ID); n != 1 {
		t.Fatalf("%d records deleted, want 1", n)
	}
	for _, taskID := range []uuid.UUID{taskRecords[0].ID, taskRecords[1].ID} {
		var record api.Record
		getRecord(admin, tasks.ID, taskID).into(&record)
		if got := linked(t, record, watching); len(got) != 0 {
			t.Fatalf("the task still watches %v", got)
		}
	}
	if n := s.count(`SELECT count(*) FROM deskdb.links WHERE field_id = $1`, watching.ID); n != 0 {
		t.Fatalf("%d links survived the delete, want 0", n)
	}
	// The delete itself is in the audit log.
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'records.delete'`); n != 1 {
		t.Fatalf("the audit log holds %d deletes, want 1", n)
	}
	// No edge is left pointing at the deleted record, from either side.
	if n := s.count(`SELECT count(*) FROM deskdb.links WHERE source_record_id = $1 OR target_record_id = $1`,
		person.ID); n != 0 {
		t.Fatalf("%d edges still name the deleted record", n)
	}
	restore(admin, trashItem(admin, ws.ID, "record", person.ID)).wantStatus(http.StatusOK)
	if n := s.count(`SELECT count(*) FROM deskdb.links WHERE field_id = $1`, watching.ID); n != 0 {
		t.Fatalf("%d links came back for a field that was removed", n)
	}
	if n := deleteRecords(admin, tasks.ID, taskRecords[0].ID); n != 1 {
		t.Fatalf("%d records deleted after the link was removed, want 1", n)
	}
}

func TestDeletingBothEndsOfABlockingSelfLinkIsAllowed(t *testing.T) {
	s, admin, _, _, tasks, _ := oneToManyBase(t)
	// A self-link that blocks deletes: a task that cannot be deleted while
	// another task links to it.
	blocks := addField(admin, tasks.ID, "Blocks", "link", linkBody(tasks.ID, "manyToMany", "blockDelete"))
	records := addRecords(admin, tasks, "Parent", "Child")
	updateRecords(admin, tasks.ID, api.RecordPatch{ID: records[0].ID, Values: map[string]any{
		blocks.ID.String(): []string{records[1].ID.String()},
	}})

	// Deleting only the child is refused, because the parent still links to it.
	admin.send(http.MethodPost, apiPrefix+"/tables/"+tasks.ID.String()+"/records/delete", map[string]any{
		"ids": []uuid.UUID{records[1].ID},
	}).refused(http.StatusConflict, "blocks deleting")

	// Deleting both in one request is allowed: the link goes with them.
	if n := deleteRecords(admin, tasks.ID, records[0].ID, records[1].ID); n != 2 {
		t.Fatalf("%d records deleted, want 2", n)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.links WHERE field_id = $1`, blocks.ID); n != 0 {
		t.Fatalf("%d links survived deleting both ends", n)
	}
}

func TestATrashedRecordComesBackWithItsLinks(t *testing.T) {
	s, admin, ws, _, tasks, _ := oneToManyBase(t)
	tags := createTable(admin, tasks.BaseID, "Tags")
	tagField := addField(admin, tasks.ID, "Tags", "link", linkBody(tags.ID, "manyToMany", "clearReference"))
	task := addRecords(admin, tasks, "Carry the links")[0]
	tagRecords := addRecords(admin, tags, "red", "green")
	updateRecords(admin, tasks.ID, api.RecordPatch{ID: task.ID, Values: map[string]any{
		tagField.ID.String(): []string{tagRecords[1].ID.String(), tagRecords[0].ID.String()},
	}})

	// Trash the record: its links leave with it, so no edge points at a record
	// nobody can see.
	deleteRecords(admin, tasks.ID, task.ID)
	if n := s.count(`SELECT count(*) FROM deskdb.links WHERE field_id = $1`, tagField.ID); n != 0 {
		t.Fatalf("%d edges survived the trash, want 0", n)
	}
	// Restoring puts the same links back, in the same order.
	restore(admin, trashItem(admin, ws.ID, "record", task.ID)).wantStatus(http.StatusOK)
	var back api.Record
	getRecord(admin, tasks.ID, task.ID).into(&back)
	wanted := []uuid.UUID{tagRecords[1].ID, tagRecords[0].ID}
	if got := linked(t, back, tagField); !slices.Equal(got, wanted) {
		t.Fatalf("the restored links are %v, want %v", got, wanted)
	}

	// A link to a record that was deleted while this one was in the trash is
	// not restored: the target is gone for good.
	deleteRecords(admin, tasks.ID, task.ID)
	deleteRecords(admin, tags.ID, tagRecords[0].ID)
	purge(admin, trashItem(admin, ws.ID, "record", tagRecords[0].ID)).wantStatus(http.StatusNoContent)
	restore(admin, trashItem(admin, ws.ID, "record", task.ID)).wantStatus(http.StatusOK)
	getRecord(admin, tasks.ID, task.ID).into(&back)
	if got := linked(t, back, tagField); !slices.Equal(got, []uuid.UUID{tagRecords[1].ID}) {
		t.Fatalf("the restored links are %v, want only the record that is still there", got)
	}
}

func TestRequiredLinksOnCreate(t *testing.T) {
	s, admin, _, _, tasks, people := oneToManyBase(t)
	owners := addField(admin, tasks.ID, "Owners", "link", linkBody(people.ID, "", ""))
	updateField(admin, owners.ID, map[string]any{"required": true}).wantStatus(http.StatusOK)
	person := addRecords(admin, people, "Ada")[0]
	name, owner := primary(admin, tasks).ID.String(), owners.ID.String()
	valid := api.RecordInput{Values: map[string]any{name: "Assigned", owner: []uuid.UUID{person.ID}}}
	missing := api.RecordInput{Values: map[string]any{name: "Unassigned"}}
	empty := api.RecordInput{Values: map[string]any{name: "Empty", owner: []uuid.UUID{}}}

	t.Run("HTTP", func(t *testing.T) {
		admin := &client{t: t, base: admin.base, http: admin.http}
		for _, invalid := range []api.RecordInput{missing, empty} {
			admin.send(http.MethodPost, url("tables", tasks.ID.String(), "records"),
				api.RecordsCreate{Records: []api.RecordInput{valid, invalid}}).
				refused(http.StatusUnprocessableEntity, `"Owners" is required`)
		}
		record := addRecordsWith(admin, tasks.ID, []api.RecordInput{valid})[0]
		if got := linked(t, record, owners); !slices.Equal(got, []uuid.UUID{person.ID}) {
			t.Fatalf("stored links = %v, want [%v]", got, person.ID)
		}
	})

	t.Run("transaction", func(t *testing.T) {
		admin := &client{t: t, base: admin.base, http: admin.http}
		actor := auth.Actor{UserID: admin.session().User.ID}
		create := func(input api.RecordInput) error {
			ctx := context.Background()
			return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
				table, err := s.app.Tables.GetWithSchemaLock(ctx, tx, actor, tasks.ID, authz.ActionRead)
				if err != nil {
					return err
				}
				_, err = s.app.Records.CreateTx(ctx, tx, actor, table, []api.RecordInput{input})
				return err
			})
		}
		for _, input := range []api.RecordInput{missing, empty} {
			if err := create(input); err == nil || !strings.Contains(err.Error(), `"Owners" is required`) {
				t.Fatalf("CreateTx returned %v, want required-link error", err)
			}
		}
		id := uuid.New()
		input := valid
		input.ID = &id
		if err := create(input); err != nil {
			t.Fatal(err)
		}
		var record api.Record
		getRecord(admin, tasks.ID, id).into(&record)
		if got := linked(t, record, owners); !slices.Equal(got, []uuid.UUID{person.ID}) {
			t.Fatalf("stored links = %v, want [%v]", got, person.ID)
		}
	})
	if n := len(query(admin, tasks.ID, api.RecordsQuery{}).Records); n != 2 {
		t.Fatalf("stored %d records, want the two valid inputs", n)
	}
}

func TestLinkWritesRollBackWithTheRecord(t *testing.T) {
	s, admin, _, _, tasks, people := oneToManyBase(t)
	owners := addField(admin, tasks.ID, "Owners", "link", linkBody(people.ID, "manyToMany", ""))
	person := addRecords(admin, people, "Ada")[0]

	// One record of the batch names a target that does not exist. Nothing of
	// the request may be stored: no record, no link, no event.
	inputs := []api.RecordInput{
		{Values: map[string]any{
			primary(admin, tasks).ID.String(): "Good",
			owners.ID.String():                []string{person.ID.String()},
		}},
		{Values: map[string]any{
			primary(admin, tasks).ID.String(): "Bad",
			owners.ID.String():                []string{uuid.NewString()},
		}},
	}
	admin.send(http.MethodPost, apiPrefix+"/tables/"+tasks.ID.String()+"/records",
		api.RecordsCreate{Records: inputs}).
		refused(http.StatusUnprocessableEntity, "does not exist")
	if got := query(admin, tasks.ID, api.RecordsQuery{}).Records; len(got) != 0 {
		t.Fatalf("the refused request stored %d records", len(got))
	}
	if n := s.count(`SELECT count(*) FROM deskdb.links WHERE field_id = $1`, owners.ID); n != 0 {
		t.Fatalf("%d links were stored by the refused request", n)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.outbox WHERE topic = 'records'`); n != 0 {
		t.Fatalf("the refused request recorded %d events", n)
	}

	// An update that names a missing target leaves the old links alone.
	task := addRecords(admin, tasks, "Keep both")[0]
	updateRecords(admin, tasks.ID, api.RecordPatch{ID: task.ID, Values: map[string]any{
		owners.ID.String(): []string{person.ID.String()},
	}})
	admin.send(http.MethodPatch, apiPrefix+"/tables/"+tasks.ID.String()+"/records",
		api.RecordsUpdate{Records: []api.RecordPatch{{ID: task.ID, Values: map[string]any{
			owners.ID.String(): []string{uuid.NewString()},
		}}}}).refused(http.StatusUnprocessableEntity, "does not exist")
	var after api.Record
	getRecord(admin, tasks.ID, task.ID).into(&after)
	if got := linked(t, after, owners); !slices.Equal(got, []uuid.UUID{person.ID}) {
		t.Fatalf("the refused update left %v, want the previous link", got)
	}
}

func TestRecordsCanBeFilteredByTheirLinks(t *testing.T) {
	_, admin, _, _, tasks, people := oneToManyBase(t)
	owners := addField(admin, tasks.ID, "Owners", "link", linkBody(people.ID, "manyToMany", ""))
	person := addRecords(admin, people, "Ada")[0]
	taskRecords := addRecords(admin, tasks, "linked", "unlinked")
	updateRecords(admin, tasks.ID, api.RecordPatch{ID: taskRecords[0].ID, Values: map[string]any{
		owners.ID.String(): []string{person.ID.String()},
	}})

	linkedPage := query(admin, tasks.ID, api.RecordsQuery{Filter: &api.Filter{
		Operator: "eq", FieldID: &owners.ID, Value: person.ID.String(),
	}})
	if got := names(admin, tasks, linkedPage); !slices.Equal(got, []string{"linked"}) {
		t.Fatalf("the filter found %v", got)
	}
	emptyPage := query(admin, tasks.ID, api.RecordsQuery{Filter: &api.Filter{
		Operator: "isEmpty", FieldID: &owners.ID,
	}})
	if got := names(admin, tasks, emptyPage); !slices.Equal(got, []string{"unlinked"}) {
		t.Fatalf("the empty filter found %v", got)
	}
	// A link cannot be sorted: it is a list, not a value.
	admin.send(http.MethodPost, apiPrefix+"/tables/"+tasks.ID.String()+"/records/query", api.RecordsQuery{
		Sorts: []api.Sort{{FieldID: owners.ID}},
	}).refused(http.StatusUnprocessableEntity, "sorted")
}

func TestATableThatIsLinkedToStaysVisible(t *testing.T) {
	_, admin, _, _, tasks, people := oneToManyBase(t)
	addField(admin, tasks.ID, "Owners", "link", linkBody(people.ID, "manyToMany", ""))
	admin.send(http.MethodDelete, apiPrefix+"/tables/"+people.ID.String(), nil).
		refused(http.StatusConflict, "links to this table")

	// Removing the field frees the table.
	field := fieldNamed(admin, getTable(admin, tasks.ID), "Owners")
	admin.send(http.MethodDelete, apiPrefix+"/fields/"+field.ID.String(), nil).wantStatus(http.StatusNoContent)
	admin.send(http.MethodDelete, apiPrefix+"/tables/"+people.ID.String(), nil).wantStatus(http.StatusNoContent)
}
