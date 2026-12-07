package integration

// M7-D15: converting a table to a time series and back. The pre-flight and
// its blockers, the job (copy, verify, swap) with everything that names a
// record re-keyed, undo across the conversion, cancel and a killed process at
// each phase, the disk guard, the reverse, and the write block lifted by the
// sweep and by a restore.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/timeseries"
	"github.com/Delogon/deskdb/internal/timeseries/convert"
)

func init() {
	// A fresh table per call, so that a conversion started by one case does
	// not stand in the way of the next.
	convTable := func(f *roleFixture) api.Table {
		owner := f.members[authz.RoleOwner]
		t := createTable(owner, f.base.ID, f.name("Conv"))
		at := addField(owner, t.ID, "At", "dateTime", nil)
		addRecordsWith(owner, t.ID, []api.RecordInput{{Values: map[string]any{at.ID.String(): "2026-01-02T03:04:05Z"}}})
		return t
	}
	quiet := func(f *roleFixture) api.Table {
		t := convTable(f)
		ownerID := userID(f.s, "role-owner@example.org")
		if _, err := f.s.app.Convert.StartWithoutJob(context.Background(), auth.Actor{UserID: ownerID}, t.ID,
			convert.ConversionStart{TypedName: t.Name}); err != nil {
			f.s.t.Fatal(err)
		}
		return t
	}
	roleCases = append(roleCases,
		roleCase{"previewTableConversion", authz.ActionTrashPurge, send(http.MethodPost,
			func(f *roleFixture) string { return url("tables", f.table.ID.String(), "convert", "preflight") },
			func(*roleFixture) any { return convert.ConversionRequest{} })},
		roleCase{"startTableConversion", authz.ActionTrashPurge, func(f *roleFixture, c *client) response {
			t := convTable(f)
			return c.send(http.MethodPost, url("tables", t.ID.String(), "convert"), convert.ConversionStart{TypedName: t.Name})
		}},
		roleCase{"getTableConversion", authz.ActionTrashPurge, func(f *roleFixture, c *client) response {
			t := quiet(f)
			return c.send(http.MethodGet, url("tables", t.ID.String(), "convert"), nil)
		}},
		roleCase{"cancelTableConversion", authz.ActionTrashPurge, func(f *roleFixture, c *client) response {
			t := quiet(f)
			return c.send(http.MethodPost, url("tables", t.ID.String(), "convert", "cancel"), nil)
		}},
	)
	for _, op := range []string{"previewTableConversion", "startTableConversion", "getTableConversion", "cancelTableConversion"} {
		alsoNeeds[op] = []authz.Action{authz.ActionSchemaEdit, authz.ActionRecordDelete, authz.ActionSchemaDelete}
	}
	auditReadOnly = append(auditReadOnly, "previewTableConversion", "getTableConversion")
	auditedBy["startTableConversion"] = audit.TableConversionStarted
	auditedBy["cancelTableConversion"] = audit.TableConversionCancelled
	auditedElsewhere[audit.TableConverted] = "TestConvertFullRun"
}

// convFixture is a standard table of readings with what refers to records.
type convFixture struct {
	t                         *testing.T
	s                         *server
	ada                       *client
	ws                        api.WorkspaceInfo
	base                      api.Base
	table                     api.Table
	name, at, notes, files    api.Field
	email, secret             api.Field
	schema, physical, nameCol string
	atCol                     string
}

func newConvFixture(t *testing.T) *convFixture {
	t.Helper()
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.DataDir = t.TempDir()
		cfg.Limits.RequestsPerMinute = 1_000_000
		cfg.Limits.UserRequestsPerMinute = 1_000_000
	})
	ada, ws := s.admin()
	f := &convFixture{t: t, s: s, ada: ada, ws: ws}
	f.base = createBase(ada, ws.ID, "Plant")
	f.table = createTable(ada, f.base.ID, "Readings")
	f.at = addField(ada, f.table.ID, "At", "dateTime", nil)
	f.files = addField(ada, f.table.ID, "Files", "attachment", nil)
	f.email = addField(ada, f.table.ID, "Email", "email", nil)
	f.secret = addField(ada, f.table.ID, "Secret", "text", nil)
	f.table = getTable(ada, f.table.ID)
	f.name = primary(ada, f.table)
	f.notes = fieldNamed(ada, f.table, "Notes")
	f.schema, f.physical = s.physical(f.table.ID)
	f.nameCol = f.column(f.name.ID)
	f.atCol = f.column(f.at.ID)
	return f
}

func (f *convFixture) column(id uuid.UUID) string {
	var col string
	if err := f.s.pool.QueryRow(context.Background(), `SELECT physical_name FROM deskdb.fields WHERE id = $1`, id).Scan(&col); err != nil {
		f.t.Fatal(err)
	}
	return col
}

// bulk writes n records straight into the table, one second apart.
func (f *convFixture) bulk(n int) {
	f.t.Helper()
	_, physical := f.s.physical(f.table.ID)
	sql := fmt.Sprintf(`INSERT INTO %s (%s, %s) SELECT 'bulk ' || i, timestamptz '2025-01-01' + i * interval '1 second'
		FROM generate_series(1, $1) i`, quoteIdent(f.schema)+"."+quoteIdent(physical), quoteIdent(f.nameCol), quoteIdent(f.atCol))
	if _, err := f.s.owner().Exec(context.Background(), sql, n); err != nil {
		f.t.Fatal(err)
	}
}

func (f *convFixture) record(name string, at time.Time) api.RecordInput {
	return api.RecordInput{Values: map[string]any{f.name.ID.String(): name, f.at.ID.String(): at.UTC().Format(time.RFC3339Nano)}}
}

func (f *convFixture) preflight(req convert.ConversionRequest) convert.ConversionPreflight {
	f.t.Helper()
	var out convert.ConversionPreflight
	f.ada.ok(http.MethodPost, url("tables", f.table.ID.String(), "convert", "preflight"), req, &out)
	return out
}

// convertAndWait converts through the API and waits for the job.
func (f *convFixture) convertAndWait(req convert.ConversionRequest) convert.Conversion {
	f.t.Helper()
	f.ada.send(http.MethodPost, url("tables", f.table.ID.String(), "convert"),
		convert.ConversionStart{ConversionRequest: req, TypedName: f.table.Name}).wantStatus(http.StatusAccepted)
	return f.wait()
}

func (f *convFixture) wait() convert.Conversion {
	f.t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	for {
		var c convert.Conversion
		f.ada.ok(http.MethodGet, url("tables", f.table.ID.String(), "convert"), nil, &c)
		if !c.Live() {
			return c
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("the conversion is still %s (%d of %d)", c.Phase, c.Copied, c.Total)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (f *convFixture) actor() auth.Actor {
	return auth.Actor{UserID: f.ada.session().User.ID}
}

func (f *convFixture) loadTable() tables.Table {
	f.t.Helper()
	t, err := f.s.app.Tables.Load(context.Background(), f.table.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	return t
}

func (f *convFixture) relExists(name string) bool {
	return f.s.sqlTableExists(f.schema, name)
}

func blockerKinds(p convert.ConversionPreflight) []string {
	out := []string{}
	for _, b := range p.Blockers {
		out = append(out, b.Kind)
	}
	return out
}

func hasKind(list []string, kind string) bool {
	for _, k := range list {
		if k == kind {
			return true
		}
	}
	return false
}

// The SQL function of the copy makes the same ids as the Go one.
func TestConvertSQLIDsMatchGo(t *testing.T) {
	s := start(t)
	ctx := context.Background()
	for i := 0; i < 200; i++ {
		var old uuid.UUID
		_, _ = rand.Read(old[:])
		at := time.Unix(0, 0).Add(time.Duration(i) * 37 * time.Hour).Add(time.Duration(i*12345) * time.Microsecond).UTC()
		var got uuid.UUID
		if err := s.pool.QueryRow(ctx, `SELECT deskdb.convert_ts_id($1, $2)`, at, old).Scan(&got); err != nil {
			t.Fatal(err)
		}
		want := timeseries.ConvertedID(at, old)
		if got != want {
			t.Fatalf("at %s, old %s: SQL %s, Go %s", at, old, got, want)
		}
		if got.Version() != 7 || got.Variant() != uuid.RFC4122 || !timeseries.TimeOf(got).Equal(at.Truncate(time.Millisecond)) {
			t.Fatalf("%s is not a UUIDv7 of %s", got, at)
		}
	}
}

// Every column of the deskdb schema that names a record is re-keyed by the
// swap or ignored with a reason: a later migration cannot be missed.
func TestConvertRekeysEveryRecordColumn(t *testing.T) {
	s := start(t)
	rows, err := s.pool.Query(context.Background(), `
		SELECT c.relname || '.' || a.attname
		FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid
		WHERE c.relnamespace = 'deskdb'::regnamespace AND c.relkind IN ('r', 'p') AND NOT c.relispartition
		  AND a.attnum > 0 AND NOT a.attisdropped
		  AND (a.attname = 'record_id' OR a.attname LIKE '%\_record\_id' OR a.attname = 'record_ids')
		ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	cols, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if len(cols) < 4 {
		t.Fatalf("the scan found only %v", cols)
	}
	for _, col := range cols {
		known := false
		for _, r := range convert.Rekeyed {
			known = known || r == col
		}
		if _, ok := convert.Ignored[col]; !ok && !known {
			t.Errorf("deskdb.%s names a record but the conversion neither re-keys nor ignores it (internal/timeseries/convert/swap.go)", col)
		}
	}
}

func TestConvertBlockers(t *testing.T) {
	f := newConvFixture(t)
	ada := f.ada
	p := f.preflight(convert.ConversionRequest{})
	if !p.CanStart || p.Direction != convert.ToTimeSeries || p.TimeFieldID == nil || *p.TimeFieldID != f.at.ID {
		t.Fatalf("an empty table with a time field: %+v", p)
	}
	addRecordsWith(ada, f.table.ID, []api.RecordInput{
		f.record("ok", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		{Values: map[string]any{f.name.ID.String(): "no time"}},
		f.record("old", time.Date(1960, 1, 1, 0, 0, 0, 0, time.UTC)),
	})
	other := createTable(ada, f.base.ID, "Devices")
	link := addField(ada, f.table.ID, "Device", "link", linkBody(other.ID, "", ""))
	addField(ada, other.ID, "Readings", "link", linkBody(f.table.ID, "", ""))
	code := addField(ada, f.table.ID, "Code", "text", nil)
	ada.ok(http.MethodPatch, url("fields", code.ID.String()), map[string]bool{"unique": true}, nil)
	addField(ada, f.table.ID, "No", "autoNumber", nil)
	addField(ada, f.table.ID, "Device name", "lookup", map[string]any{"linkFieldId": link.ID.String(),
		"targetFieldId": primary(ada, getTable(ada, other.ID)).ID.String(), "mode": "first"})
	if _, err := f.s.owner().Exec(context.Background(), `
		INSERT INTO deskdb.embedding_fields (id, field_id, table_id, base_id, workspace_id, generation, side_table, model, state)
		VALUES (uuidv7(), $1, $2, $3, $4, 1, 'x__emb_1', 'test', 'paused')`, f.notes.ID, f.table.ID, f.base.ID, f.ws.ID); err != nil {
		t.Fatal(err)
	}

	p = f.preflight(convert.ConversionRequest{})
	kinds := blockerKinds(p)
	for _, want := range []string{"link_field", "lookup_field", "auto_number_field", "unique_field", "linked_from",
		"embedding_field", "empty_times", "out_of_range_times"} {
		if !hasKind(kinds, want) {
			t.Errorf("blocker %s missing: %v", want, kinds)
		}
	}
	if p.CanStart {
		t.Fatal("a table with blockers can start")
	}
	ada.send(http.MethodPost, url("tables", f.table.ID.String(), "convert"),
		convert.ConversionStart{TypedName: f.table.Name}).refused(http.StatusConflict, "cannot start")
	ada.send(http.MethodPost, url("tables", f.table.ID.String(), "convert"),
		convert.ConversionStart{TypedName: "readings"}).refused(http.StatusUnprocessableEntity, "Type the table's name")

	// Without a date and time field there is nothing to make the ids from.
	bare := createTable(ada, f.base.ID, "Bare")
	var bp convert.ConversionPreflight
	ada.ok(http.MethodPost, url("tables", bare.ID.String(), "convert", "preflight"), convert.ConversionRequest{}, &bp)
	if !hasKind(blockerKinds(bp), "no_time_field") {
		t.Fatalf("no time field: %v", blockerKinds(bp))
	}
	// A record in the trash without a time would come back into the time series.
	trashed := createTable(ada, f.base.ID, "Trashed")
	tat := addField(ada, trashed.ID, "At", "dateTime", nil)
	recs := addRecordsWith(ada, trashed.ID, []api.RecordInput{{Values: map[string]any{}},
		{Values: map[string]any{tat.ID.String(): "2026-02-03T04:05:06Z"}}})
	deleteRecords(ada, trashed.ID, recs[0].ID)
	ada.ok(http.MethodPost, url("tables", trashed.ID.String(), "convert", "preflight"), convert.ConversionRequest{}, &bp)
	if k := blockerKinds(bp); !hasKind(k, "trash_times") || hasKind(k, "empty_times") {
		t.Fatalf("a trashed record without a time: %v", k)
	}
	// Too many partitions for the span.
	wide := createTable(ada, f.base.ID, "Wide")
	wat := addField(ada, wide.ID, "At", "dateTime", nil)
	addRecordsWith(ada, wide.ID, []api.RecordInput{{Values: map[string]any{wat.ID.String(): "1971-01-01T00:00:00Z"}},
		{Values: map[string]any{wat.ID.String(): "2026-01-01T00:00:00Z"}}})
	ada.ok(http.MethodPost, url("tables", wide.ID.String(), "convert", "preflight"), convert.ConversionRequest{Width: "day"}, &bp)
	if !hasKind(blockerKinds(bp), "too_many_partitions") || bp.ProposedWidth != "year" {
		t.Fatalf("55 years in days: %v, proposed %s", blockerKinds(bp), bp.ProposedWidth)
	}
	// A time series cannot be pointed at by a reference field: converting the
	// referenced table would change the ids it holds.
	ref := createTable(ada, f.base.ID, "Sites")
	rat := addField(ada, ref.ID, "At", "dateTime", nil)
	_ = rat
	series := createSeries(ada, f.s, f.base.ID, "Meter", nil)
	addField(ada, series.table.ID, "Site", "reference", map[string]any{"tableId": ref.ID.String()})
	ada.ok(http.MethodPost, url("tables", ref.ID.String(), "convert", "preflight"), convert.ConversionRequest{}, &bp)
	if !hasKind(blockerKinds(bp), "referenced_from") {
		t.Fatalf("a referenced table: %v", blockerKinds(bp))
	}
	// The reverse: a time series with a reference field.
	ada.ok(http.MethodPost, url("tables", series.table.ID.String(), "convert", "preflight"), convert.ConversionRequest{}, &bp)
	if bp.Direction != convert.ToStandard || !hasKind(blockerKinds(bp), "reference_field") {
		t.Fatalf("the reverse with a reference field: %s %v", bp.Direction, blockerKinds(bp))
	}
}

// convRecords is how many records the full run converts: 200,000 (about ten
// seconds), or the number in DESKDB_CONVERT_RIG.
func convRecords() int {
	if n, err := strconv.Atoi(os.Getenv("DESKDB_CONVERT_RIG")); err == nil && n > 0 {
		return n
	}
	return 200_000
}

func TestConvertFullRun(t *testing.T) {
	f := newConvFixture(t)
	ada := f.ada
	ctx := context.Background()
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	n := convRecords()
	f.bulk(n)

	// Records made through the API: they have history, change sets, a
	// comment, a file, a personal value and one goes to the trash.
	recs := addRecordsWith(ada, f.table.ID, []api.RecordInput{
		f.record("alpha", base), f.record("beta", base.Add(time.Minute)), f.record("gamma", base.Add(2*time.Minute)),
		f.record("delta", base.Add(3*time.Minute)), f.record("epsilon", base.Add(4*time.Minute)),
	})
	byName := map[string]uuid.UUID{}
	for i, nm := range []string{"alpha", "beta", "gamma", "delta", "epsilon"} {
		byName[nm] = recs[i].ID
	}
	created := lastChange(t, f.s, f.table.ID)
	updateRecords(ada, f.table.ID, api.RecordPatch{ID: byName["beta"], Values: map[string]any{
		f.notes.ID.String(): "first note", f.email.ID.String(): "ada@example.org", f.secret.ID.String(): "classified"}})
	updated := lastChange(t, f.s, f.table.ID)
	updateRecords(ada, f.table.ID, api.RecordPatch{ID: byName["gamma"], Values: map[string]any{f.at.ID.String(): base.Add(time.Hour).Format(time.RFC3339)}})
	timeChange := lastChange(t, f.s, f.table.ID)
	deleteRecords(ada, f.table.ID, byName["delta"])
	deleted := lastChange(t, f.s, f.table.ID)
	ada.ok(http.MethodPost, url("tables", f.table.ID.String(), "records", byName["alpha"].String(), "comments"),
		api.CommentInput{Body: "<p>Looks right</p>"}, nil)
	path := url("tables", f.table.ID.String(), "records", byName["alpha"].String(), "fields", f.files.ID.String(), "attachments")
	var file api.Attachment
	up := uploadAttachment(ada, path, "reading.txt", []byte("the reading"))
	up.wantStatus(http.StatusCreated)
	up.into(&file)
	// A created record undone later: the "epsilon" create is the change made
	// with the others, so a separate one.
	extra := addRecordsWith(ada, f.table.ID, []api.RecordInput{f.record("zeta", base.Add(5*time.Minute))})
	createdZeta := lastChange(t, f.s, f.table.ID)
	_ = created

	// Personal data, its handling and a hidden field are the same after.
	ada.ok(http.MethodPatch, url("fields", f.email.ID.String()), map[string]any{"personalData": true}, nil)
	ada.ok(http.MethodPatch, url("fields", f.email.ID.String()), map[string]any{"personalHandling": "pseudonym"}, nil)
	ada.ok(http.MethodPut, url("tables", f.table.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: f.secret.ID, Access: api.RoleFieldAccess{Editor: "edit", Commenter: "hide", Viewer: "hide"}}},
	}, nil)
	f.s.addAccount("vera@example.org", "Vera")
	if _, err := f.s.pool.Exec(ctx, `INSERT INTO deskdb.memberships (workspace_id, user_id, role) VALUES ($1, $2, 'viewer')`,
		f.ws.ID, userID(f.s, "vera@example.org")); err != nil {
		t.Fatal(err)
	}
	vera := f.s.signIn("vera@example.org")
	viewerSees := func() string {
		page := query(vera, f.table.ID, api.RecordsQuery{Filter: &api.Filter{Operator: "eq", FieldID: &f.name.ID, Value: "beta"}})
		if len(page.Records) != 1 {
			t.Fatalf("the viewer sees %d records named beta", len(page.Records))
		}
		r := page.Records[0]
		return fmt.Sprintf("%v|%v|%v", r.Values[f.email.ID.String()], r.Values[f.secret.ID.String()], r.Values[f.notes.ID.String()])
	}
	before := viewerSees()
	flags := func() string {
		var out string
		if err := f.s.pool.QueryRow(ctx, `SELECT coalesce(string_agg(f.id || f.personal_data::text || coalesce(f.personal_handling, '') ||
			coalesce((SELECT string_agg(a::text, ',') FROM deskdb.field_access a WHERE a.field_id = f.id), ''), ';' ORDER BY f.id), '')
			FROM deskdb.fields f WHERE f.table_id = $1`, f.table.ID).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	flagsBefore := flags()

	p := f.preflight(convert.ConversionRequest{})
	if !p.CanStart || p.Records != int64(n+5) || p.Trashed != 1 || p.NeedBytes <= 0 || p.EstimatedSeconds <= 0 || p.Width == "" {
		t.Fatalf("preflight: %+v", p)
	}

	started := time.Now()
	c := f.convertAndWait(convert.ConversionRequest{})
	took := time.Since(started)
	t.Logf("converted %d records in %s", n+5, took)
	if c.Phase != convert.PhaseDone {
		t.Fatalf("the conversion ended %s: %s", c.Phase, c.Error)
	}

	tbl := f.loadTable()
	if !tbl.IsTimeSeries() || tbl.WriteBlock != nil || tbl.PhysicalName == f.physical || *tbl.Storage.TimeFieldID != f.at.ID {
		t.Fatalf("after: %+v", tbl.Storage)
	}
	if f.relExists(f.physical) || f.relExists(tbl.PhysicalName+"__conv_map") {
		t.Fatal("the old table or the mapping is still there")
	}
	if got := f.s.count(`SELECT count(*) FROM ` + quoteIdent(f.schema) + "." + quoteIdent(tbl.PhysicalName)); got != n+5 {
		t.Fatalf("%d records after, want %d", got, n+5)
	}
	// Every id is made from the record's time.
	if bad := f.s.count(`SELECT count(*) FROM ` + quoteIdent(f.schema) + "." + quoteIdent(tbl.PhysicalName) +
		` WHERE deskdb.uuidv7_time(id) <> date_trunc('milliseconds', ` + quoteIdent(f.atCol) + `)`); bad != 0 {
		t.Fatalf("%d ids are not made from the time", bad)
	}
	newID := func(name string) uuid.UUID {
		page := query(ada, f.table.ID, api.RecordsQuery{Filter: &api.Filter{Operator: "eq", FieldID: &f.name.ID, Value: name}})
		if len(page.Records) != 1 {
			t.Fatalf("%d records named %s", len(page.Records), name)
		}
		return page.Records[0].ID
	}
	alpha := newID("alpha")
	if alpha == byName["alpha"] || !timeseries.TimeOf(alpha).Equal(base) {
		t.Fatalf("alpha kept its id or got a wrong one: %s", alpha)
	}
	// Comments, files, history and the trash follow the records.
	if body := string(ada.ok(http.MethodGet, url("tables", f.table.ID.String(), "records", alpha.String(), "comments"), nil, nil).body); !strings.Contains(body, "Looks right") {
		t.Fatalf("the comment is gone: %s", body)
	}
	if r := getRecord(ada, f.table.ID, alpha); r.status != http.StatusOK || !strings.Contains(string(r.body), file.ID.String()) {
		t.Fatalf("the file is not on the record: %d %s", r.status, r.body)
	}
	// The file is served under the new id (a text file is download only,
	// so the answer says so rather than "not found").
	newPath := url("tables", f.table.ID.String(), "records", alpha.String(), "fields", f.files.ID.String(), "attachments", file.ID.String())
	if r := ada.send(http.MethodGet, newPath+"?variant=preview", nil); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("the file: %d %s", r.status, r.body)
	}
	var hist api.RecordHistoryPage
	ada.ok(http.MethodGet, url("tables", f.table.ID.String(), "records", newID("beta").String(), "history"), nil, &hist)
	if len(hist.Entries) < 2 {
		t.Fatalf("the history of beta: %+v", hist.Entries)
	}
	item := trashItem(ada, f.ws.ID, "record", timeseries.ConvertedID(base.Add(3*time.Minute), byName["delta"]))
	if item.ParentID == nil || *item.ParentID != f.table.ID {
		t.Fatalf("trash item: %+v", item)
	}
	if got := viewerSees(); got != before {
		t.Fatalf("the viewer sees %q after, %q before", got, before)
	}
	if got := flags(); got != flagsBefore {
		t.Fatalf("personal flags or rules changed:\n%s\n%s", got, flagsBefore)
	}
	if f.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'table.converted' AND object_id = $1`, f.table.ID.String()) != 1 {
		t.Fatal("no table.converted event")
	}
	if f.s.count(`SELECT count(*) FROM deskdb.notifications WHERE table_id = $1 AND title LIKE '%is now a time series'`, f.table.ID) != 1 {
		t.Fatal("the starter was not told")
	}
	// Writes are allowed again, through the time series' write path.
	addRecordsWith(ada, f.table.ID, []api.RecordInput{f.record("after", base.Add(10*time.Minute))})

	// Undo of changes made before the conversion.
	undoOK(ada, updated, false)
	if r := getRecord(ada, f.table.ID, newID("beta")); strings.Contains(string(r.body), "first note") {
		t.Fatalf("the update was not undone: %s", r.body)
	}
	undoOK(ada, deleted, false)
	if newID("delta") != timeseries.ConvertedID(base.Add(3*time.Minute), byName["delta"]) {
		t.Fatal("the deleted record came back with another id")
	}
	undoOK(ada, createdZeta, false)
	getRecord(ada, f.table.ID, timeseries.ConvertedID(base.Add(5*time.Minute), extra[0].ID)).wantStatus(http.StatusNotFound)
	if r := ada.send(http.MethodPost, undoPath(timeChange), api.UndoRequest{}); r.status < 400 || !strings.Contains(string(r.body), "time") {
		t.Fatalf("undoing a change of the time: %d %s", r.status, r.body)
	}
}

// lastChange is the newest change set of the table.
func lastChange(t *testing.T, s *server, tableID uuid.UUID) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := s.pool.QueryRow(context.Background(), `SELECT id FROM deskdb.changes WHERE table_id = $1 ORDER BY created_at DESC, id DESC LIMIT 1`, tableID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

var errKilled = errors.New("killed")

// Writes are refused while the table is converted, with the progress.
func TestConvertRefusesWritesWhileItRuns(t *testing.T) {
	f := newConvFixture(t)
	f.bulk(25_000)
	ctx := context.Background()
	svc := f.s.app.Convert
	stop := atomic.Bool{}
	stop.Store(true)
	svc.SetTestHooks(nil, func(copied int64) error {
		if stop.Load() {
			return errKilled
		}
		return nil
	})
	t.Cleanup(func() { svc.SetTestHooks(nil, nil) })
	c, err := svc.StartWithoutJob(ctx, f.actor(), f.table.ID, convert.ConversionStart{TypedName: f.table.Name})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Run(ctx, c.ID); !errors.Is(err, errKilled) {
		t.Fatalf("run: %v", err)
	}
	r := f.ada.send(http.MethodPost, url("tables", f.table.ID.String(), "records"),
		api.RecordsCreate{Records: []api.RecordInput{f.record("late", time.Now())}})
	r.refused(http.StatusConflict, "being converted to a time series (")
	query(f.ada, f.table.ID, api.RecordsQuery{}) // reads go on
	f.ada.send(http.MethodPost, url("tables", f.table.ID.String(), "fields"), map[string]any{"name": "X", "type": "text"}).
		wantStatus(http.StatusConflict)

	stop.Store(false)
	if err := svc.Run(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if done := f.wait(); done.Phase != convert.PhaseDone || done.Copied != 25_000 {
		t.Fatalf("after the resume: %+v", done)
	}
	addRecordsWith(f.ada, f.table.ID, []api.RecordInput{f.record("late", time.Now())})
}

// A process killed at each phase: the next run goes on from where it was,
// or, when its job is gone, the sweep cancels it and the table is as before.
func TestConvertKilledAtEachPhase(t *testing.T) {
	f := newConvFixture(t)
	f.bulk(12_000)
	ctx := context.Background()
	svc := f.s.app.Convert
	t.Cleanup(func() { svc.SetTestHooks(nil, nil) })
	original := f.s.count(`SELECT count(*) FROM ` + quoteIdent(f.schema) + "." + quoteIdent(f.physical))

	for _, phase := range []string{"snapshot", "block", "copy", "chunk", "verify"} {
		for _, resume := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s resume=%v", phase, resume), func(t *testing.T) {
				killed := atomic.Bool{}
				svc.SetTestHooks(func(p string) error {
					if p == phase && killed.CompareAndSwap(false, true) {
						return errKilled
					}
					return nil
				}, func(int64) error {
					if phase == "chunk" && killed.CompareAndSwap(false, true) {
						return errKilled
					}
					return nil
				})
				tbl := f.loadTable()
				c, err := svc.StartWithoutJob(ctx, f.actor(), f.table.ID, convert.ConversionStart{TypedName: tbl.Name})
				if err != nil {
					t.Fatal(err)
				}
				if err := svc.Run(ctx, c.ID); !errors.Is(err, errKilled) {
					t.Fatalf("run: %v", err)
				}
				// The heavy lane marks the job of the killed attempt failed.
				if err := f.s.app.Heavy.Recover(ctx); err != nil {
					t.Fatal(err)
				}
				if resume {
					if err := svc.Run(ctx, c.ID); err != nil {
						t.Fatal(err)
					}
					if done := f.wait(); done.Phase != convert.PhaseDone {
						t.Fatalf("resumed: %+v", done)
					}
					after := f.loadTable()
					rel := quoteIdent(f.schema) + "." + quoteIdent(after.PhysicalName)
					if got := f.s.count(`SELECT count(*) FROM ` + rel); got != original {
						t.Fatalf("%d records after, want %d", got, original)
					}
					// Back to standard for the next round.
					back, err := svc.StartWithoutJob(ctx, f.actor(), f.table.ID, convert.ConversionStart{TypedName: tbl.Name})
					if err != nil {
						t.Fatal(err)
					}
					if err := svc.Run(ctx, back.ID); err != nil {
						t.Fatal(err)
					}
					if f.loadTable().IsTimeSeries() {
						t.Fatal("the way back did not happen")
					}
					return
				}
				if err := svc.SweepOlderThan(ctx, 0); err != nil {
					t.Fatal(err)
				}
				end, err := svc.Latest(ctx, f.actor(), f.table.ID)
				if err != nil || end.Phase != convert.PhaseCancelled {
					t.Fatalf("after the sweep: %+v %v", end, err)
				}
				after := f.loadTable()
				if after.IsTimeSeries() || after.WriteBlock != nil || after.PhysicalName != tbl.PhysicalName {
					t.Fatalf("the table changed: %+v", after)
				}
				if f.s.count(`SELECT count(*) FROM pg_class WHERE relnamespace = to_regnamespace($1) AND obj_description(oid, 'pg_class') LIKE 'deskdb conversion%'`, f.schema) != 0 {
					t.Fatal("the new table or the mapping was left behind")
				}
				addRecordsWith(f.ada, f.table.ID, []api.RecordInput{f.record("writable "+phase, time.Now())})
				original++
			})
		}
	}
}

// Cancel through the API during the copy: the new table goes, the old one
// is writable again, and nothing else changed.
func TestConvertCancelDuringCopy(t *testing.T) {
	f := newConvFixture(t)
	f.bulk(25_000)
	ctx := context.Background()
	svc := f.s.app.Convert
	t.Cleanup(func() { svc.SetTestHooks(nil, nil) })
	once := atomic.Bool{}
	svc.SetTestHooks(nil, func(int64) error {
		if once.CompareAndSwap(false, true) {
			f.ada.ok(http.MethodPost, url("tables", f.table.ID.String(), "convert", "cancel"), nil, nil)
		}
		return nil
	})
	c, err := svc.StartWithoutJob(ctx, f.actor(), f.table.ID, convert.ConversionStart{TypedName: f.table.Name})
	if err != nil {
		t.Fatal(err)
	}
	_ = svc.Run(ctx, c.ID)
	end := f.wait()
	if end.Phase != convert.PhaseCancelled {
		t.Fatalf("after cancel: %+v", end)
	}
	tbl := f.loadTable()
	if tbl.IsTimeSeries() || tbl.WriteBlock != nil || tbl.PhysicalName != f.physical {
		t.Fatalf("the table changed: %+v", tbl)
	}
	if f.s.count(`SELECT count(*) FROM pg_class WHERE relnamespace = to_regnamespace($1) AND obj_description(oid, 'pg_class') LIKE 'deskdb conversion%'`, f.schema) != 0 {
		t.Fatal("the new table or the mapping is left")
	}
	addRecordsWith(f.ada, f.table.ID, []api.RecordInput{f.record("again", time.Now())})
}

// The disk guard trips in the middle of the copy: the conversion pauses
// (the table stays blocked) and goes on from its checkpoint later.
func TestConvertDiskGuardPausesTheCopy(t *testing.T) {
	f := newConvFixture(t)
	f.bulk(30_000)
	ctx := context.Background()
	full := atomic.Bool{}
	runner := jobs.NewRunner(f.s.pool, jobs.RunnerOptions{Poll: 20 * time.Millisecond,
		Disk: func(context.Context, int64) error {
			if full.Load() {
				return jobs.ErrDiskGuard
			}
			return nil
		}})
	svc, err := convert.New(convert.Options{Pool: f.s.pool, Tables: f.s.app.Tables, Series: f.s.app.TimeSeries,
		Advisor: f.s.app.Advisor, Heavy: runner, Settings: f.s.app.Settings})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.s.app.Tables.SetWriteBlockText(nil) })
	once := atomic.Bool{}
	svc.SetTestHooks(nil, func(int64) error {
		if once.CompareAndSwap(false, true) {
			full.Store(true)
			time.Sleep(200 * time.Millisecond) // the lane's watch sees it
		}
		return nil
	})
	c, err := svc.StartWithoutJob(ctx, f.actor(), f.table.ID, convert.ConversionStart{TypedName: f.table.Name})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Run(ctx, c.ID); !errors.Is(err, jobs.ErrDiskGuard) {
		t.Fatalf("run: %v", err)
	}
	mid, _ := svc.Latest(ctx, f.actor(), f.table.ID)
	if mid.Phase != convert.PhaseCopy || mid.Copied == 0 || mid.Copied >= 30_000 || f.loadTable().WriteBlock == nil {
		t.Fatalf("paused: %+v", mid)
	}
	full.Store(false)
	if err := svc.Run(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	end, _ := svc.Latest(ctx, f.actor(), f.table.ID)
	if end.Phase != convert.PhaseDone || end.Copied != 30_000 {
		t.Fatalf("after: %+v", end)
	}
}

// The reverse: a time series becomes a standard table with the same ids.
func TestConvertBackToStandard(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Meter", nil)
	at := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	stored := addRecordsWith(c, ts.table.ID, []api.RecordInput{ts.reading(at, "a", 1), ts.reading(at.Add(time.Hour), "b", 2)})
	var p convert.ConversionPreflight
	c.ok(http.MethodPost, url("tables", ts.table.ID.String(), "convert", "preflight"), convert.ConversionRequest{}, &p)
	if p.Direction != convert.ToStandard || !p.CanStart || p.Records != 2 {
		t.Fatalf("preflight: %+v", p)
	}
	c.send(http.MethodPost, url("tables", ts.table.ID.String(), "convert"), convert.ConversionStart{TypedName: "Meter"}).wantStatus(http.StatusAccepted)
	deadline := time.Now().Add(2 * time.Minute)
	var conv convert.Conversion
	for {
		c.ok(http.MethodGet, url("tables", ts.table.ID.String(), "convert"), nil, &conv)
		if !conv.Live() || time.Now().After(deadline) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if conv.Phase != convert.PhaseDone {
		t.Fatalf("the reverse ended %s: %s", conv.Phase, conv.Error)
	}
	after := getTable(c, ts.table.ID)
	if after.Storage.Kind != "standard" {
		t.Fatalf("storage: %+v", after.Storage)
	}
	for _, r := range stored {
		getRecord(c, ts.table.ID, r.ID).wantStatus(http.StatusOK)
	}
	// The limits are lifted: a link field is allowed.
	other := createTable(c, base.ID, "Sites")
	addField(c, ts.table.ID, "Site", "link", linkBody(other.ID, "", ""))
	addRecordsWith(c, ts.table.ID, []api.RecordInput{ts.reading(at.Add(2*time.Hour), "c", 3)})
}

// A block whose conversion is gone is lifted by the sweep, and a restore of
// a snapshot taken during a conversion brings back neither the block nor the
// half-made tables.
func TestConvertBlockIsLiftedAfterARestore(t *testing.T) {
	f := newConvFixture(t)
	f.bulk(15_000)
	ctx := context.Background()
	svc := f.s.app.Convert
	t.Cleanup(func() { svc.SetTestHooks(nil, nil) })

	// A block that no conversion holds.
	tx, err := f.s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.app.Tables.SetWriteBlock(ctx, tx, f.table.ID, &tables.WriteBlock{Reason: tables.WriteBlockConvert, JobID: uuid.New()}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := svc.SweepOlderThan(ctx, time.Hour); err != nil {
		t.Fatal(err)
	}
	if f.loadTable().WriteBlock != nil {
		t.Fatal("the sweep left a block nobody holds")
	}

	// Killed in the middle of the copy; a snapshot is taken now.
	svc.SetTestHooks(nil, func(int64) error { return errKilled })
	c, err := svc.StartWithoutJob(ctx, f.actor(), f.table.ID, convert.ConversionStart{TypedName: f.table.Name})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Run(ctx, c.ID); !errors.Is(err, errKilled) {
		t.Fatalf("run: %v", err)
	}
	if f.loadTable().WriteBlock == nil {
		t.Fatal("no block during the copy")
	}
	var run struct {
		ID         uuid.UUID
		SnapshotID *uuid.UUID
	}
	f.ada.ok(http.MethodPost, url("bases", f.base.ID.String(), "snapshots"), map[string]string{"name": "During"}, &run)
	if done := waitSnapRun(t, f.ada, run.ID); done.State != "done" {
		t.Fatalf("snapshot: %+v", done)
	}
	svc.SetTestHooks(nil, nil)
	if err := f.s.app.Heavy.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if err := svc.SweepOlderThan(ctx, 0); err != nil {
		t.Fatal(err)
	}
	f.ada.ok(http.MethodPost, url("snapshots", run.SnapshotID.String(), "restore"), nil, &run)
	if done := waitSnapRun(t, f.ada, run.ID); done.State != "done" {
		t.Fatalf("restore: %+v", done)
	}
	tbl := f.loadTable()
	if tbl.WriteBlock != nil || tbl.IsTimeSeries() {
		t.Fatalf("after the restore: block %+v", tbl.WriteBlock)
	}
	if n := f.s.count(`SELECT count(*) FROM pg_class WHERE relnamespace = to_regnamespace($1)
		AND (relname LIKE '%__conv_map' OR obj_description(oid, 'pg_class') LIKE 'deskdb conversion%')`, f.schema); n != 0 {
		t.Fatalf("%d tables of the conversion came back", n)
	}
	addRecordsWith(f.ada, f.table.ID, []api.RecordInput{f.record("restored", time.Now())})
}

// Table health proposes the conversion for a large table of readings that
// lists filter by time, and shows the progress of a running one.
func TestConvertHealthProposesATimeSeries(t *testing.T) {
	f := newConvFixture(t)
	ctx := context.Background()
	src := f.s.app.Convert.Source()
	tbl := f.loadTable()
	snap := tablehealth.Snapshot{
		Table: tbl, Rows: 2_000_000, Class: tablehealth.Large,
		Inserts: 2_000_000, Updates: 1_000, Deletes: 0,
		Columns: []tablehealth.ColumnStats{{FieldID: f.at.ID, NullFrac: 0}},
	}
	if got := src.Findings(ctx, snap); len(got) != 0 {
		t.Fatalf("no recorded lists yet: %+v", got)
	}
	shape := func(key, sorts string, uses int) {
		if _, err := f.s.owner().Exec(ctx, `INSERT INTO deskdb.query_shapes (table_id, shape_key, sorts, uses) VALUES ($1, $2, $3::jsonb, $4)`,
			tbl.ID, key, sorts, uses); err != nil {
			t.Fatal(err)
		}
	}
	shape("by-time", `[{"field":"`+f.at.ID.String()+`","dir":"desc"}]`, 30)
	shape("by-name", `[{"field":"`+f.name.ID.String()+`","dir":"asc"}]`, 10)
	got := src.Findings(ctx, snap)
	if len(got) != 1 || got[0].Kind != convert.KindCandidate || got[0].Action != nil || got[0].Evidence["timeField"] != "At" {
		t.Fatalf("the proposal: %+v", got)
	}
	// Mostly updates: no proposal.
	snap.Updates = 500_000
	if got := src.Findings(ctx, snap); len(got) != 0 {
		t.Fatalf("a table of updates: %+v", got)
	}
	snap.Updates = 0
	// A time field with empty values: no proposal.
	snap.Columns[0].NullFrac = 0.1
	if got := src.Findings(ctx, snap); len(got) != 0 {
		t.Fatalf("empty times: %+v", got)
	}
	// Small, growing slowly: no proposal; growing fast: proposed with the days.
	snap.Columns[0].NullFrac = 0
	snap.Class, snap.Rows = tablehealth.Medium, 100_000
	if got := src.Findings(ctx, snap); len(got) != 0 {
		t.Fatalf("a small table: %+v", got)
	}
	snap.GrowthPerDay = 20_000
	if got := src.Findings(ctx, snap); len(got) != 1 || got[0].Evidence["daysToLarge"] == nil {
		t.Fatalf("a growing table: %+v", got)
	}

	// While a conversion runs, its progress instead.
	if _, err := f.s.app.Convert.StartWithoutJob(ctx, f.actor(), tbl.ID, convert.ConversionStart{TypedName: tbl.Name}); err != nil {
		t.Fatal(err)
	}
	if got := src.Findings(ctx, snap); len(got) != 1 || got[0].Kind != convert.KindConverting {
		t.Fatalf("a running conversion: %+v", got)
	}
}

// A record or a field in the trash does not come back while the table is
// converted: the record would land in the old table only and be dropped
// with it. After the conversion both come back.
func TestConvertRefusesRestoreWhileItRuns(t *testing.T) {
	f := newConvFixture(t)
	f.bulk(12_000)
	ctx := context.Background()
	svc := f.s.app.Convert
	t.Cleanup(func() { svc.SetTestHooks(nil, nil) })
	r := addRecordsWith(f.ada, f.table.ID, []api.RecordInput{f.record("trashed", time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC))})[0]
	var deleted struct {
		TrashIDs []uuid.UUID `json:"trashIds"`
	}
	f.ada.ok(http.MethodPost, url("tables", f.table.ID.String(), "records", "delete"), map[string]any{"ids": []uuid.UUID{r.ID}}, &deleted)
	f.ada.send(http.MethodDelete, url("fields", f.secret.ID.String()), nil).wantStatus(http.StatusNoContent)
	var items []api.TrashItem
	f.ada.ok(http.MethodGet, url("workspaces", f.ws.ID.String(), "trash"), nil, &items)
	var fieldItem api.TrashItem
	for _, it := range items {
		if it.ObjectID == f.secret.ID {
			fieldItem = it
		}
	}
	if fieldItem.ID == uuid.Nil {
		t.Fatal("the field is not in the trash")
	}

	svc.SetTestHooks(nil, func(int64) error { return errKilled })
	c, err := svc.StartWithoutJob(ctx, f.actor(), f.table.ID, convert.ConversionStart{TypedName: f.table.Name})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Run(ctx, c.ID); !errors.Is(err, errKilled) {
		t.Fatalf("run: %v", err)
	}
	restoreRecs := func() response {
		return f.ada.send(http.MethodPost, url("tables", f.table.ID.String(), "trash", "restore-records"), map[string]any{"trashIds": deleted.TrashIDs})
	}
	restoreRecs().refused(http.StatusConflict, "being converted")
	restore(f.ada, fieldItem).wantStatus(http.StatusConflict)

	svc.SetTestHooks(nil, nil)
	if err := svc.Run(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if done := f.wait(); done.Phase != convert.PhaseDone || done.Copied != 12_000 {
		t.Fatalf("after the resume: %+v", done)
	}
	restoreRecs().wantStatus(http.StatusOK)
	restore(f.ada, fieldItem).wantStatus(http.StatusOK)
	_, physical := f.s.physical(f.table.ID)
	if n := f.s.count(`SELECT count(*) FROM ` + quoteIdent(f.schema) + "." + quoteIdent(physical)); n != 12_001 {
		t.Fatalf("after the restore: %d records", n)
	}
}

// A conversion needs schema, delete and manage, all of them, and is refused,
// as any structural change, while the personal data handling narrows the
// member: the pre-flight would name the fields they may not see.
func TestConvertNeedsEveryRightAndAnUnnarrowedMember(t *testing.T) {
	f := newConvFixture(t)
	f.ada.ok(http.MethodPatch, url("fields", f.email.ID.String()), map[string]any{"personalData": true}, nil)
	token := func(caps ...string) *client {
		created := createGrantToken(f.ada, strings.Join(caps, " "), api.TokenGrant{WorkspaceID: f.ws.ID, Capabilities: caps})
		return &client{t: t, base: f.s.url, http: &http.Client{Transport: &recordingTransport{token: created.Secret}, Timeout: f.ada.http.Timeout}}
	}
	path := url("tables", f.table.ID.String(), "convert", "preflight")
	token("read", "manage").send(http.MethodPost, path, convert.ConversionRequest{}).wantStatus(http.StatusForbidden)
	token("read", "records", "schema", "delete", "manage").send(http.MethodPost, path, convert.ConversionRequest{}).
		wantStatus(http.StatusForbidden)
	token("read", "records", "schema", "delete", "manage", "personal").send(http.MethodPost, path, convert.ConversionRequest{}).
		wantStatus(http.StatusOK)
}

// The block is set in a short transaction of its own: while the block phase
// waits for the old table (here for a writer that holds it), reads of the
// table go on.
func TestConvertBlockPhaseLetsReadsGoOn(t *testing.T) {
	f := newConvFixture(t)
	f.bulk(100)
	ctx := context.Background()
	svc := f.s.app.Convert
	c, err := svc.StartWithoutJob(ctx, f.actor(), f.table.ID, convert.ConversionStart{TypedName: f.table.Name})
	if err != nil {
		t.Fatal(err)
	}
	holder, err := f.s.owner().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Rollback(ctx) })
	if _, err := holder.Exec(ctx, `LOCK TABLE `+quoteIdent(f.schema)+"."+quoteIdent(f.physical)+` IN ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- svc.Run(ctx, c.ID) }()
	deadline := time.Now().Add(30 * time.Second)
	for f.s.count(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE 'LOCK TABLE %IN SHARE MODE'`) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the block phase never waited for the table")
		}
		time.Sleep(50 * time.Millisecond)
	}
	quick := &client{t: t, base: f.ada.base, http: &http.Client{Transport: f.ada.http.Transport, Jar: f.ada.http.Jar, Timeout: 5 * time.Second}}
	quick.send(http.MethodPost, url("tables", f.table.ID.String(), "records", "aggregate"),
		map[string]any{"metrics": []map[string]any{{"operator": "count"}}}).wantStatus(http.StatusOK)
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := f.wait(); got.Phase != convert.PhaseDone {
		t.Fatalf("the conversion ended %s: %s", got.Phase, got.Error)
	}
}

// A time series with summaries, live or in the trash, is not converted back:
// their refresh would fail from then on.
func TestConvertBackIsBlockedBySummaries(t *testing.T) {
	s, c, ws, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Meter", nil)
	var made api.TableSummary
	c.ok(http.MethodPost, retentionURL(ts.table.ID, base.ID, "/summaries"), map[string]any{"bucket": "day"}, &made)
	kinds := func() []string {
		var p convert.ConversionPreflight
		c.ok(http.MethodPost, url("tables", ts.table.ID.String(), "convert", "preflight"), convert.ConversionRequest{}, &p)
		return blockerKinds(p)
	}
	if !hasKind(kinds(), "summaries") {
		t.Fatalf("no summaries blocker: %v", kinds())
	}
	c.ok(http.MethodDelete, retentionURL(made.ID, base.ID, "/summary"), nil, nil)
	if !hasKind(kinds(), "summaries") {
		t.Fatal("a summary in the trash does not block")
	}
	var items []api.TrashItem
	c.ok(http.MethodGet, url("workspaces", ws.ID.String(), "trash"), nil, &items)
	for _, it := range items {
		if it.ObjectID == made.ID {
			purge(c, it).wantStatus(http.StatusNoContent)
		}
	}
	if got := kinds(); len(got) != 0 {
		t.Fatalf("blockers after the purge: %v", got)
	}
}

// The cleanup keeps the old physical table when a table of DeskDB names it
// again (an in-place restore of a snapshot taken before the swap).
func TestConvertCleanupKeepsAnOldTableInUse(t *testing.T) {
	f := newConvFixture(t)
	f.bulk(50)
	ctx := context.Background()
	svc := f.s.app.Convert
	t.Cleanup(func() { svc.SetTestHooks(nil, nil) })
	svc.SetTestHooks(func(phase string) error {
		if phase == convert.PhaseSwapped {
			return errKilled
		}
		return nil
	}, nil)
	c, err := svc.StartWithoutJob(ctx, f.actor(), f.table.ID, convert.ConversionStart{TypedName: f.table.Name})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Run(ctx, c.ID); !errors.Is(err, errKilled) {
		t.Fatalf("run: %v", err)
	}
	if !f.loadTable().IsTimeSeries() {
		t.Fatal("not swapped")
	}
	// What a restore of the metadata from before the swap would leave.
	if _, err := f.s.owner().Exec(ctx, `UPDATE deskdb.tables SET physical_name = $2, storage_kind = 'standard', time_field_id = NULL,
		series_field_ids = '{}', partition_width = NULL WHERE id = $1`, f.table.ID, f.physical); err != nil {
		t.Fatal(err)
	}
	svc.SetTestHooks(nil, nil)
	if err := f.s.app.Heavy.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if err := svc.Run(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if done := f.wait(); done.Phase != convert.PhaseDone {
		t.Fatalf("the cleanup ended %s", done.Phase)
	}
	if !f.relExists(f.physical) {
		t.Fatal("the cleanup dropped a table in use")
	}
	if n := f.s.count(`SELECT count(*) FROM ` + quoteIdent(f.schema) + "." + quoteIdent(f.physical)); n != 50 {
		t.Fatalf("%d records in the kept table", n)
	}
}
