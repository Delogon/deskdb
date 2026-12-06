package integration

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/kernel"
)

// bigSetup is a table above the backfill threshold: a text field "Code" holding
// the numbers 1..rows as text.
type bigSetup struct {
	s     *server
	admin *client
	ws    api.WorkspaceInfo
	table api.Table
	code  api.Field
	rows  int
}

// startBackground starts a server whose threshold is low, so that a table of
// a thousand rows converts in the background, and fills a table of that size.
func startBackground(t *testing.T, rows int) bigSetup {
	t.Helper()
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.BackfillThreshold = 100
		cfg.Limits.JobWorkers = 4
		cfg.Limits.RequestsPerMinute = 1_000_000
		cfg.Limits.UserRequestsPerMinute = 1_000_000
		cfg.Limits.TokenRequestsPerMinute = 1_000_000
	})
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Backfill")
	table := createTable(admin, base.ID, "Rows")
	code := addField(admin, table.ID, "Code", "text", nil)
	for from := 1; from <= rows; from += 500 {
		var inputs []api.RecordInput
		for n := from; n < from+500 && n <= rows; n++ {
			inputs = append(inputs, api.RecordInput{Values: map[string]any{code.ID.String(): strconv.Itoa(n)}})
		}
		addRecordsWith(admin, table.ID, inputs)
	}
	return bigSetup{s: s, admin: admin, ws: ws, table: getTable(admin, table.ID), code: code, rows: rows}
}

var integerOptions = map[string]any{"format": "integer"}

func (b bigSetup) preview(field api.Field, target string, opts any) api.FieldConversionPreview {
	b.s.t.Helper()
	var p api.FieldConversionPreview
	b.admin.ok(http.MethodPost, url("fields", field.ID.String(), "conversion", "preview"),
		map[string]any{"type": target, "options": opts}, &p)
	return p
}

func (b bigSetup) confirm(field api.Field, target string, opts any, token string) response {
	b.s.t.Helper()
	return b.admin.send(http.MethodPost, url("fields", field.ID.String(), "conversion"),
		map[string]any{"type": target, "options": opts, "token": token})
}

// start previews and confirms a conversion to an integer and returns the field
// as the confirmation answered it.
func (b bigSetup) start(field api.Field) api.Field {
	b.s.t.Helper()
	p := b.preview(field, "number", integerOptions)
	if !p.Background || p.BlockedReason != "" {
		b.s.t.Fatalf("preview = %+v, want an unblocked background conversion", p)
	}
	var got api.Field
	b.confirm(field, "number", integerOptions, p.Token).into(&got)
	return got
}

func (b bigSetup) progress(field api.Field) api.FieldConversionProgress {
	b.s.t.Helper()
	var p api.FieldConversionProgress
	b.admin.ok(http.MethodGet, url("fields", field.ID.String(), "conversion"), nil, &p)
	return p
}

// wait polls the conversion until it is in a state.
func (b bigSetup) wait(field api.Field, state string) api.FieldConversionProgress {
	b.s.t.Helper()
	deadline := time.Now().Add(40 * time.Second)
	for {
		p := b.progress(field)
		if p.State == state {
			return p
		}
		if p.State != "running" || time.Now().After(deadline) {
			b.s.t.Fatalf("conversion is %+v, want %s", p, state)
		}
		time.Sleep(40 * time.Millisecond)
	}
}

func (b bigSetup) physicalOf(field api.Field) string {
	b.s.t.Helper()
	var name string
	if err := b.s.pool.QueryRow(context.Background(),
		`SELECT physical_name FROM deskdb.fields WHERE id = $1`, field.ID).Scan(&name); err != nil {
		b.s.t.Fatal(err)
	}
	return name
}

func (b bigSetup) sqlTable() string {
	schema, table := b.s.physical(b.table.ID)
	return fmt.Sprintf("%q.%q", schema, table)
}

// hold blocks the job at the first batch that starts once rows are converted,
// until release is called.
type hold struct {
	reached chan struct{}
	gate    chan struct{}
	once    sync.Once
	free    sync.Once
}

func holdAt(b bigSetup, phase string, rows int64, then func() error) *hold {
	h := &hold{reached: make(chan struct{}), gate: make(chan struct{})}
	b.s.app.Tables.SetBackfillHook(func(ctx context.Context, p string, done int64) error {
		if p != phase || done < rows {
			return nil
		}
		first := false
		h.once.Do(func() { first = true; close(h.reached) })
		if !first {
			return nil
		}
		select {
		case <-h.gate:
		case <-ctx.Done():
			return ctx.Err()
		}
		if then != nil {
			return then()
		}
		return nil
	})
	b.s.t.Cleanup(func() { b.s.app.Tables.SetBackfillHook(nil); h.release() })
	return h
}

func (h *hold) release() { h.free.Do(func() { close(h.gate) }) }

func (h *hold) waitReached(t *testing.T) {
	t.Helper()
	select {
	case <-h.reached:
	case <-time.After(20 * time.Second):
		t.Fatal("the conversion job never reached the hold")
	}
}

func TestBackgroundConversionKeepsUpWithWrites(t *testing.T) {
	b := startBackground(t, 1300)
	live := openLive(t, b.s, ticket(t, b.admin).Ticket)
	live.expect(api.MsgReady)
	live.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceTable, ID: b.table.ID.String()})
	live.expect(api.MsgSubscribed)

	time.Sleep(50 * time.Millisecond)
	before := time.Now()
	h := holdAt(b, "backfill", 500, nil)
	oldColumn := b.physicalOf(b.code)
	got := b.start(b.code)
	if got.Type != "text" || got.Conversion == nil || got.Conversion.State != "running" {
		t.Fatalf("the field answered with %+v, want the old type and a running conversion", got)
	}
	h.waitReached(t)

	// The field reads as converting, and its records stay readable.
	table := getTable(b.admin, b.table.ID)
	if f := fieldNamed(b.admin, table, "Code"); f.Conversion == nil || f.Type != "text" {
		t.Fatalf("the table shows the field as %+v", f)
	}
	if page := query(b.admin, b.table.ID, api.RecordsQuery{}); len(page.Records) == 0 {
		t.Fatal("records cannot be read during the backfill")
	}
	mid := b.progress(b.code)
	if mid.RowsDone != 500 || mid.RowsTotal == nil || *mid.RowsTotal != 1300 || mid.Phase != "backfill" {
		t.Fatalf("progress = %+v, want 500 of 1300 in backfill", mid)
	}

	// Writes while the backfill waits: one record behind the cursor, one ahead of
	// it, a new record, and two deleted ones.
	var cursor uuid.UUID
	ctx := context.Background()
	if err := b.s.pool.QueryRow(ctx, `SELECT cursor FROM deskdb.field_conversions WHERE field_id = $1`, b.code.ID).Scan(&cursor); err != nil {
		t.Fatal(err)
	}
	pick := func(cmp string, n int) []uuid.UUID {
		rows, err := b.s.pool.Query(ctx, `SELECT id FROM `+b.sqlTable()+` WHERE id `+cmp+` $1 ORDER BY id LIMIT $2`, cursor, n)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var ids []uuid.UUID
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		return ids
	}
	behind, ahead := pick("<=", 3), pick(">", 3)
	code := b.code.ID.String()
	updateRecords(b.admin, b.table.ID,
		api.RecordPatch{ID: behind[0], Values: map[string]any{code: "100001"}},
		api.RecordPatch{ID: ahead[0], Values: map[string]any{code: "100002"}})
	addRecordsWith(b.admin, b.table.ID, []api.RecordInput{{Values: map[string]any{code: "100003"}}})
	deleteRecords(b.admin, b.table.ID, behind[1], ahead[1])
	h.release()

	done := b.wait(b.code, "done")
	if done.RowsTotal == nil || *done.RowsTotal != 1300 || done.RowsDone < 1300 {
		t.Fatalf("finished progress = %+v", done)
	}

	converted := getTable(b.admin, b.table.ID)
	field := fieldNamed(b.admin, converted, "Code")
	if field.Type != "number" || field.Conversion != nil {
		t.Fatalf("the field is %+v after the swap", field)
	}
	// Every row holds the number its text stood for, the writes included.
	newColumn := b.physicalOf(b.code)
	if newColumn == oldColumn {
		t.Fatalf("the field still uses the old column %s", newColumn)
	}
	rows := b.s.count(fmt.Sprintf(`SELECT count(*) FROM %s`, b.sqlTable()))
	if rows != 1299 {
		t.Fatalf("%d rows, want 1299 (1300 and one created, two deleted)", rows)
	}
	for _, check := range []struct{ what, sql string }{
		{"a stale value", fmt.Sprintf(`SELECT count(*) FROM %s WHERE %q IS DISTINCT FROM %q::bigint`, b.sqlTable(), newColumn, oldColumn)},
		{"a missing value", fmt.Sprintf(`SELECT count(*) FROM %s WHERE %q IS NULL`, b.sqlTable(), newColumn)},
	} {
		if n := b.s.count(check.sql); n != 0 {
			t.Fatalf("%d rows have %s", n, check.what)
		}
	}
	for _, want := range []int{100001, 100002, 100003} {
		if n := b.s.count(fmt.Sprintf(`SELECT count(*) FROM %s WHERE %q = $1`, b.sqlTable(), newColumn), want); n != 1 {
			t.Fatalf("%d rows hold %d", n, want)
		}
	}
	// The backfill is not an edit: only the written rows moved "last modified".
	if n := b.s.count(fmt.Sprintf(`SELECT count(*) FROM %s WHERE updated_at > $1`, b.sqlTable()), before); n != 3 {
		t.Fatalf("%d rows have a new \"last modified\", want the 3 written: the backfill touched records", n)
	}

	// The old column waits in the trash and can be restored as a field of its own.
	var kept api.TrashItem
	for _, item := range listTrash(b.admin, b.ws.ID) {
		if item.Kind == "field" {
			kept = item
		}
	}
	if kept.ID == uuid.Nil || kept.Label != "Code (before conversion)" {
		t.Fatalf("the trash holds %+v", listTrash(b.admin, b.ws.ID))
	}
	restore(b.admin, kept).wantStatus(http.StatusOK)
	restored := fieldNamed(b.admin, getTable(b.admin, b.table.ID), "Code (before conversion)")
	if restored.Type != "text" {
		t.Fatalf("the restored field is %+v", restored)
	}

	// Progress reached the browser, and the audit log has the start and the finish.
	sawProgress := false
	deadline := time.After(5 * time.Second)
	for !sawProgress {
		select {
		case m := <-live.msgs:
			sawProgress = m.Name == "field.conversion"
		case <-deadline:
			t.Fatal("no field.conversion event reached the realtime connection")
		}
	}
	for _, action := range []audit.Action{audit.FieldConvertStart, audit.FieldConvert} {
		if n := b.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1 AND object_id = $2`, string(action), b.code.ID.String()); n != 1 {
			t.Fatalf("%d audit events %s, want 1", n, action)
		}
	}
}

func TestBackgroundConversionCanBeCancelled(t *testing.T) {
	b := startBackground(t, 1100)
	h := holdAt(b, "backfill", 500, nil)
	b.start(b.code)
	h.waitReached(t)

	columnsBefore := len(b.s.columns(b.table.ID))
	if columnsBefore < 7 {
		t.Fatalf("the new column is missing before the cancel: %v", b.s.columns(b.table.ID))
	}
	var cancelled api.FieldConversionProgress
	b.admin.ok(http.MethodPost, url("fields", b.code.ID.String(), "conversion", "cancel"), nil, &cancelled)
	if cancelled.State != "cancelled" {
		t.Fatalf("cancel answered %+v", cancelled)
	}
	h.release()

	if got := len(b.s.columns(b.table.ID)); got != columnsBefore-1 {
		t.Fatalf("%d columns after the cancel, want %d: the new column was not dropped", got, columnsBefore-1)
	}
	if n := b.s.count(`SELECT count(*) FROM pg_trigger WHERE tgname LIKE 'conv\_%'`); n != 0 {
		t.Fatalf("%d conversion triggers are left", n)
	}
	if n := b.s.count(`SELECT count(*) FROM deskdb.field_conversion_dirty`); n != 0 {
		t.Fatalf("%d entries of the write log are left", n)
	}
	field := fieldNamed(b.admin, getTable(b.admin, b.table.ID), "Code")
	if field.Type != "text" || field.Conversion != nil {
		t.Fatalf("the field is %+v after the cancel", field)
	}
	if n := b.s.count(fmt.Sprintf(`SELECT count(*) FROM %s WHERE %q IS NOT NULL`, b.sqlTable(), b.physicalOf(b.code))); n != 1100 {
		t.Fatalf("%d values left in the old column, want 1100", n)
	}
	// A cancelled conversion cannot be cancelled again, and the field can be
	// converted afterwards.
	b.admin.send(http.MethodPost, url("fields", b.code.ID.String(), "conversion", "cancel"), nil).wantStatus(http.StatusConflict)
	if n := b.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1`, string(audit.FieldConvertCancel)); n != 1 {
		t.Fatalf("%d cancel audit events, want 1", n)
	}
	b.s.app.Tables.SetBackfillHook(nil)
	b.start(b.code)
	b.wait(b.code, "done")
}

func TestBackgroundConversionContinuesAfterACrash(t *testing.T) {
	b := startBackground(t, 1300)
	var mu sync.Mutex
	var seen []int64
	h := holdAt(b, "backfill", 500, nil)
	// Record every batch start; the first attempt dies at the hold.
	b.s.app.Tables.SetBackfillHook(func(ctx context.Context, phase string, done int64) error {
		mu.Lock()
		seen = append(seen, done)
		mu.Unlock()
		if phase != "backfill" || done < 500 {
			return nil
		}
		first := false
		h.once.Do(func() { first = true; close(h.reached) })
		if !first {
			return nil
		}
		select {
		case <-h.gate:
		case <-ctx.Done():
		}
		return errors.New("the worker died")
	})
	oldColumn := b.physicalOf(b.code)
	b.start(b.code)
	h.waitReached(t)

	// The worker stops renewing its lease; the queue hands the job on.
	ctx := context.Background()
	if _, err := b.s.pool.Exec(ctx, `UPDATE deskdb.jobs SET lease_until = now() - interval '1 minute'
		WHERE kind = 'tables.convert_field' AND state = 'running'`); err != nil {
		t.Fatal(err)
	}
	if err := b.s.app.Jobs.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	done := b.wait(b.code, "done")
	h.release()
	if done.RowsDone != 1300 {
		t.Fatalf("progress = %+v", done)
	}
	mu.Lock()
	defer mu.Unlock()
	// The first attempt saw 0 and 500 rows; the reclaimed one went on from 500.
	if len(seen) < 4 || seen[0] != 0 || seen[1] != 500 || seen[2] != 500 {
		t.Fatalf("batch starts at %v: the reclaimed job did not continue from the cursor", seen)
	}
	if n := b.s.count(fmt.Sprintf(`SELECT count(*) FROM %s WHERE %q IS DISTINCT FROM %q::bigint`, b.sqlTable(), b.physicalOf(b.code), oldColumn)); n != 0 {
		t.Fatalf("%d rows differ after the crash", n)
	}
}

func TestBackgroundConversionRollsBackWhenTheSwapIsRefused(t *testing.T) {
	b := startBackground(t, 700)
	b.admin.ok(http.MethodPatch, url("fields", b.code.ID.String()), map[string]bool{"unique": true}, nil)
	columnsBefore := b.s.columns(b.table.ID)
	h := holdAt(b, "backfill", 500, nil)
	b.start(b.code)
	h.waitReached(t)
	// "0701" and "701" are different texts but the same number: a write that
	// the preview could not know about.
	addRecordsWith(b.admin, b.table.ID, []api.RecordInput{
		{Values: map[string]any{b.code.ID.String(): "0701"}}, {Values: map[string]any{b.code.ID.String(): "701"}}})
	h.release()

	p := b.wait(b.code, "failed")
	if p.Error == "" {
		t.Fatalf("the failure has no reason: %+v", p)
	}
	field := fieldNamed(b.admin, getTable(b.admin, b.table.ID), "Code")
	if field.Type != "text" || field.Conversion != nil || !field.Unique {
		t.Fatalf("the field is %+v after the rollback", field)
	}
	if n := b.s.count(`SELECT count(*) FROM pg_trigger WHERE tgname LIKE 'conv\_%'`); n != 0 {
		t.Fatalf("%d conversion triggers are left", n)
	}
	for name := range b.s.columns(b.table.ID) {
		if _, had := columnsBefore[name]; !had {
			t.Fatalf("the new column %s was not dropped", name)
		}
	}
	if n := b.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1`, string(audit.FieldConvertFail)); n != 1 {
		t.Fatalf("%d failure audit events, want 1", n)
	}
	// Writes carry on as before.
	addRecordsWith(b.admin, b.table.ID, []api.RecordInput{{Values: map[string]any{b.code.ID.String(): "fine"}}})
}

func TestBackgroundConversionDeadLettersAndRollsBack(t *testing.T) {
	b := startBackground(t, 600)
	b.s.app.Tables.SetBackfillHook(func(ctx context.Context, phase string, done int64) error {
		if phase == "backfill" && done >= 500 {
			return errors.New("disk on fire")
		}
		return nil
	})
	t.Cleanup(func() { b.s.app.Tables.SetBackfillHook(nil) })
	b.start(b.code)

	ctx := context.Background()
	deadline := time.Now().Add(60 * time.Second)
	for {
		// Skip the backoff the queue waits between attempts.
		_, _ = b.s.pool.Exec(ctx, `UPDATE deskdb.jobs SET run_at = now() WHERE kind = 'tables.convert_field' AND state = 'failed'`)
		p := b.progress(b.code)
		if p.State == "failed" {
			if p.Error == "" || p.RowsDone < 500 {
				t.Fatalf("failed conversion = %+v", p)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the conversion did not fail: %+v", p)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if state := b.s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind = 'tables.convert_field' AND state = 'dead'`); state != 1 {
		t.Fatalf("%d dead jobs, want 1", state)
	}
	field := fieldNamed(b.admin, getTable(b.admin, b.table.ID), "Code")
	if field.Type != "text" || field.Conversion != nil {
		t.Fatalf("the field is %+v after the rollback", field)
	}
	if n := b.s.count(`SELECT count(*) FROM pg_trigger WHERE tgname LIKE 'conv\_%'`); n != 0 {
		t.Fatalf("%d conversion triggers are left", n)
	}
}

func TestBackgroundConversionChecksReadersAtTheSwap(t *testing.T) {
	b := startBackground(t, 600)
	h := holdAt(b, "backfill", 500, nil)
	b.start(b.code)
	h.waitReached(t)
	// A reader that only computes with text, added while the conversion runs.
	reader := b.admin.send(http.MethodPost, url("tables", b.table.ID.String(), "fields"),
		map[string]any{"name": "Shout", "type": "formula", "options": map[string]any{"formula": "UPPER({Code})"}})
	reader.wantStatus(http.StatusCreated)
	h.release()
	p := b.wait(b.code, "failed")
	if p.Error == "" {
		t.Fatalf("no reason: %+v", p)
	}
	if f := fieldNamed(b.admin, getTable(b.admin, b.table.ID), "Code"); f.Type != "text" {
		t.Fatalf("the field is %+v", f)
	}
}

func TestSmallTablesAndInstantChangesDoNotUseTheBackground(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.BackfillThreshold = 5 })
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Small")
	table := createTable(admin, base.ID, "Rows")
	code := addField(admin, table.ID, "Code", "text", nil)
	amount := addField(admin, table.ID, "Amount", "number", map[string]any{"format": "integer"})
	addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{code.ID.String(): "1", amount.ID.String(): 1}},
		{Values: map[string]any{code.ID.String(): "2", amount.ID.String(): 2}},
	})

	var p api.FieldConversionPreview
	admin.ok(http.MethodPost, url("fields", code.ID.String(), "conversion", "preview"), map[string]any{"type": "number", "options": integerOptions}, &p)
	if p.Background {
		t.Fatalf("a table below the threshold previews as background: %+v", p)
	}
	var done api.Field
	admin.ok(http.MethodPost, url("fields", code.ID.String(), "conversion"),
		map[string]any{"type": "number", "options": integerOptions, "token": p.Token}, &done)
	if done.Type != "number" || done.Conversion != nil {
		t.Fatalf("the conversion did not finish in the request: %+v", done)
	}

	// Above the threshold, a change that rewrites nothing stays instant.
	addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{amount.ID.String(): 3}}, {Values: map[string]any{amount.ID.String(): 4}},
		{Values: map[string]any{amount.ID.String(): 5}}, {Values: map[string]any{amount.ID.String(): 6}},
	})
	var widened api.Field
	admin.ok(http.MethodPatch, url("fields", amount.ID.String()),
		map[string]any{"options": map[string]any{"format": "decimal", "precision": 2}}, &widened)
	if widened.Conversion != nil {
		t.Fatalf("an instant change started a conversion: %+v", widened)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.field_conversions`); n != 0 {
		t.Fatalf("%d conversions were recorded", n)
	}
}

func TestAConvertingFieldRefusesOtherChanges(t *testing.T) {
	b := startBackground(t, 600)
	h := holdAt(b, "backfill", 500, nil)
	b.start(b.code)
	h.waitReached(t)
	b.admin.send(http.MethodPatch, url("fields", b.code.ID.String()), map[string]string{"name": "Renamed"}).wantStatus(http.StatusConflict)
	b.admin.send(http.MethodDelete, url("fields", b.code.ID.String()), nil).wantStatus(http.StatusConflict)
	b.admin.send(http.MethodPost, url("fields", b.code.ID.String(), "conversion", "preview"),
		map[string]any{"type": "longText"}).wantStatus(http.StatusConflict)
	h.release()
	b.wait(b.code, "done")
}

func TestBackgroundConversionFollowsRoles(t *testing.T) {
	b := startBackground(t, 600)
	viewer := b.s.member(b.ws.ID, "viewer@example.org", "Vera", "viewer")
	stranger := b.s.stranger("stranger@example.org", "Sam")
	h := holdAt(b, "backfill", 500, nil)
	b.start(b.code)
	h.waitReached(t)

	progress := url("fields", b.code.ID.String(), "conversion")
	viewer.send(http.MethodGet, progress, nil).wantStatus(http.StatusOK)
	viewer.send(http.MethodPost, progress+"/cancel", nil).refused(http.StatusForbidden, "role")
	stranger.send(http.MethodGet, progress, nil).wantStatus(http.StatusNotFound)
	stranger.send(http.MethodPost, progress+"/cancel", nil).wantStatus(http.StatusNotFound)
	if p := b.progress(b.code); p.State != "running" {
		t.Fatalf("a refused cancel stopped the conversion: %+v", p)
	}
	h.release()
	b.wait(b.code, "done")
}
