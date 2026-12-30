package integration

// Previews and confirmations of a conversion do not keep anybody from writing
// while they read whole tables.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
)

// whileWriting runs f while somebody writes a record of the table, which holds
// the lock a change of the schema waits for.
func whileWriting(t *testing.T, s *server, tableID uuid.UUID, f func()) {
	t.Helper()
	tx, err := s.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM deskdb.tables WHERE id = $1 FOR UPDATE`, tableID); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Error("the preview waits for the table lock")
		_ = tx.Rollback(context.WithoutCancel(t.Context()))
		<-done
	}
}

func optionNames(t *testing.T, options any) []string {
	t.Helper()
	raw, err := json.Marshal(options)
	if err != nil {
		t.Fatal(err)
	}
	var o struct {
		Options []struct{ Name string }
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, option := range o.Options {
		names = append(names, option.Name)
	}
	return names
}

func TestAPreviewHoldsNoLock(t *testing.T) {
	r := setupRelations(t, start(t))
	b := bigSetup{s: r.s, admin: r.admin}
	var single, multi api.FieldConversionPreview
	whileWriting(t, r.s, r.orders.ID, func() {
		single = b.preview(r.copied, "singleSelect", nil)
		multi = b.preview(r.copied, "multiSelect", nil)
		b.preview(r.copied, "longText", nil)
		r.preview(r.customer, "link", map[string]any{"targetTableId": r.customers.ID})
	})
	if single.LossyRows != 0 || single.ConvertedRows != 19 || multi.ConvertedRows != 19 {
		t.Fatalf("previews = %+v and %+v", single, multi)
	}
	// A value added since makes the confirmation fail: its options differ.
	addRecordsWith(r.admin, r.orders.ID, []api.RecordInput{{Values: map[string]any{r.copied.ID.String(): "Oslo"}}})
	b.confirm(r.copied, "singleSelect", nil, single.Token).wantStatus(http.StatusConflict)
	single = b.preview(r.copied, "singleSelect", nil)
	var got api.Field
	b.confirm(r.copied, "singleSelect", nil, single.Token).into(&got)
	want := []string{"Bergen", "Gent", "Graz", "Hamburg", "Leeds", "Lyon", "Malmo", "Oslo", "Porto", "Turin", "Turku"}
	if names := optionNames(t, got.Options); !slices.Equal(names, want) {
		t.Fatalf("options = %q, want %q", names, want)
	}
}

// The most common spelling of a value names its option, and a field with too
// many values is refused.
func TestOptionsAreReadFromTheValues(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Options")
	table := createTable(admin, base.ID, "Rows")
	tags := addField(admin, table.ID, "Tags", "text", nil)
	many := addField(admin, table.ID, "Many", "text", nil)
	var inputs []api.RecordInput
	for i, value := range []string{"red, Blue", "blue,", " Blue ,green", "RED", "red", ""} {
		inputs = append(inputs, api.RecordInput{Values: map[string]any{tags.ID.String(): value, many.ID.String(): fmt.Sprint("n", i)}})
	}
	addRecordsWith(admin, table.ID, inputs)
	b := bigSetup{s: s, admin: admin}
	p := b.preview(tags, "multiSelect", nil)
	var got api.Field
	b.confirm(tags, "multiSelect", nil, p.Token).into(&got)
	if names := optionNames(t, got.Options); !slices.Equal(names, []string{"Blue", "green", "red"}) {
		t.Fatalf("options = %q", names)
	}
	inputs = nil
	for i := range 500 {
		inputs = append(inputs, api.RecordInput{Values: map[string]any{many.ID.String(): fmt.Sprint("m", i)}})
	}
	addRecordsWith(admin, table.ID, inputs)
	admin.send(http.MethodPost, url("fields", many.ID.String(), "conversion", "preview"), map[string]any{"type": "singleSelect"}).
		refused(http.StatusUnprocessableEntity, "more than 500")
	// Who may not change the schema is told so before anything is read.
	viewer := s.member(ws.ID, "vera@example.org", "Vera", "viewer")
	viewer.send(http.MethodPost, url("fields", many.ID.String(), "conversion", "preview"), map[string]any{"type": "singleSelect"}).
		wantStatus(http.StatusForbidden)
}

// What a confirmation read before it locked is checked under the lock: only
// what changed since is read again, and a change that matters is refused.
func TestARelationIsCheckedUnderTheLock(t *testing.T) {
	r := setupRelations(t, start(t))
	options := map[string]any{"targetTableId": r.customers.ID, "unmatched": "empty"}
	customers := query(r.admin, r.customers.ID, api.RecordsQuery{}).Records
	acme := customers[slices.IndexFunc(customers, func(c api.Record) bool { return c.Values[r.name.ID.String()] == "Acme Corp" })]
	set := func(column api.Field, value string) func(pgx.Tx) error {
		return func(tx pgx.Tx) error {
			table, name := physicalTable(t, r.s, r.customers.ID), physicalColumn(t, r.s, column.ID)
			_, err := tx.Exec(t.Context(), "UPDATE "+table+" SET "+name+" = $1 WHERE id = $2", value, acme.ID)
			return err
		}
	}
	// confirmDuring changes the target after the confirmation read it and
	// before it has the lock.
	confirmDuring := func(change func(pgx.Tx) error) response {
		t.Helper()
		token := r.preview(r.customer, "link", options).Token
		tx, err := r.s.pool.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
		if _, err := tx.Exec(t.Context(), `SELECT 1 FROM deskdb.tables WHERE id = $1 FOR UPDATE`, r.customers.ID); err != nil {
			t.Fatal(err)
		}
		answer := make(chan response, 1)
		go func() { answer <- r.confirm(r.customer, "link", options, token) }()
		waitForLockWaiter(t, r.s)
		if err := change(tx); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(t.Context()); err != nil {
			t.Fatal(err)
		}
		return <-answer
	}
	confirmDuring(set(r.name, "Acme Limited")).refused(http.StatusConflict, "changed")
	confirmDuring(set(r.name, "Acme Corp")).refused(http.StatusConflict, "changed")
	// Another field of a matched record is no matter.
	var got api.Field
	confirmDuring(set(r.city, "Bremen")).into(&got)
	if got.Type != "link" {
		t.Fatalf("field = %+v", got)
	}
	if n := relationLinked(t, r.admin, r.orders.ID, r.customer.ID); n != 19 {
		t.Fatalf("linked orders = %d, want 19", n)
	}
}

// waitForLockWaiter waits until a statement of this database waits for a lock.
func waitForLockWaiter(t *testing.T, s *server) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if s.count(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`) > 0 {
			return
		}
	}
	t.Fatal("nobody waits for the lock")
}

func physicalTable(t *testing.T, s *server, id uuid.UUID) string {
	t.Helper()
	var name string
	if err := s.pool.QueryRow(t.Context(), `SELECT format('%I.%I', b.schema_name, t.physical_name)
		FROM deskdb.tables t JOIN deskdb.bases b ON b.id = t.base_id WHERE t.id = $1`, id).Scan(&name); err != nil {
		t.Fatal(err)
	}
	return name
}

func physicalColumn(t *testing.T, s *server, id uuid.UUID) string {
	t.Helper()
	var name string
	if err := s.pool.QueryRow(t.Context(), `SELECT format('%I', physical_name) FROM deskdb.fields WHERE id = $1`, id).Scan(&name); err != nil {
		t.Fatal(err)
	}
	return name
}

// A template with records is larger than the body of an ordinary request.
func TestALargeTemplateIsImported(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Large")
	table := createTable(admin, base.ID, "Notes")
	note := addField(admin, table.ID, "Note", "longText", nil)
	addRecordsWith(admin, table.ID, []api.RecordInput{{Values: map[string]any{note.ID.String(): "one"}}})
	_, raw, _ := exportTemplate(admin, base.ID, true)
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	var records []any
	each := func(f func(table map[string]any)) {
		for _, tbl := range doc["tables"].([]any) {
			if m := tbl.(map[string]any); m["name"] == "Notes" {
				f(m)
			}
		}
	}
	each(func(m map[string]any) { records = m["records"].([]any) })
	one, err := json.Marshal(records[0])
	if err != nil {
		t.Fatal(err)
	}
	const n = 1000
	records = nil
	for range n {
		var record map[string]any
		if err := json.Unmarshal([]byte(strings.ReplaceAll(string(one), `"one"`, `"`+strings.Repeat("word ", 1000)+`"`)), &record); err != nil {
			t.Fatal(err)
		}
		record["id"] = uuid.New()
		records = append(records, record)
	}
	each(func(m map[string]any) { m["records"] = records })
	imported := importOK(admin, ws.ID, map[string]any{"template": doc, "name": "Copy", "includeRecords": true})
	var name string
	if err := s.pool.QueryRow(t.Context(), `SELECT format('%I.%I', b.schema_name, t.physical_name) FROM deskdb.tables t
		JOIN deskdb.bases b ON b.id = t.base_id WHERE b.id = $1 AND t.name = 'Notes'`, imported.ID).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if got := s.count("SELECT count(*) FROM " + name); got != n {
		t.Fatalf("%d records were imported, want %d", got, n)
	}
	doc["padding"] = strings.Repeat("x", 26<<20)
	importTemplate(admin, ws.ID, map[string]any{"template": doc}).wantStatus(http.StatusRequestEntityTooLarge)
}
