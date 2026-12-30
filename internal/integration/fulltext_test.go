package integration

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/advisor"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/search"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/testutil"
)

// ftFixture is a table of notes with three text fields that is large: its
// size class is Large because storage.large_rows is lowered under its row
// count. The records are seeded in one statement.
type ftFixture struct {
	s       *server
	admin   *client
	ws      api.WorkspaceInfo
	base    api.Base
	table   api.Table
	title   api.Field // the primary field
	body    api.Field // long text, rich
	secret  api.Field // text, hidden from restricted roles
	passprt api.Field // text, personal data
	number  api.Field
	cols    map[uuid.UUID]string
	schema  string
	phys    string
}

const ftWordsRows = 3000

// newFTFixture seeds rows records: titles "Note <i>", bodies of ordinary
// words, and a few records with known words.
func newFTFixture(t *testing.T, rows int) *ftFixture {
	t.Helper()
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.Limits.RequestsPerMinute = 1_000_000
		cfg.Limits.UserRequestsPerMinute = 1_000_000
	})
	admin, ws := s.admin()
	if err := s.app.Settings.Update(context.Background(), userID(s, adminEmail), map[string]any{tablehealth.KeyLargeRows: 1000}); err != nil {
		t.Fatal(err)
	}
	f := &ftFixture{s: s, admin: admin, ws: ws, cols: map[uuid.UUID]string{}}
	f.base = createBase(admin, ws.ID, "Notes base")
	table := createTable(admin, f.base.ID, "Notes")
	f.body = addField(admin, table.ID, "Body", "longText", map[string]any{"richText": true})
	f.secret = addField(admin, table.ID, "Secret", "text", nil)
	f.passprt = addField(admin, table.ID, "Passport", "text", nil)
	f.number = addField(admin, table.ID, "Amount", "number", nil)
	f.table = getTable(admin, table.ID)
	f.title = primary(admin, f.table)
	f.schema, f.phys = s.physical(table.ID)
	q, err := s.pool.Query(context.Background(), `SELECT id, physical_name FROM deskdb.fields WHERE table_id = $1`, table.ID)
	if err != nil {
		t.Fatal(err)
	}
	for q.Next() {
		var id uuid.UUID
		var name string
		if err := q.Scan(&id, &name); err != nil {
			t.Fatal(err)
		}
		f.cols[id] = name
	}
	q.Close()
	f.seed(rows)
	return f
}

func (f *ftFixture) qualified() string { return pgx.Identifier{f.schema, f.phys}.Sanitize() }

func (f *ftFixture) col(id uuid.UUID) string { return pgx.Identifier{f.cols[id]}.Sanitize() }

func (f *ftFixture) exec(sql string, args ...any) {
	f.s.t.Helper()
	if _, err := f.s.pool.Exec(context.Background(), sql, args...); err != nil {
		f.s.t.Fatalf("%s: %v", sql, err)
	}
}

func (f *ftFixture) seed(rows int) {
	f.s.t.Helper()
	f.exec(fmt.Sprintf(`INSERT INTO %s (id, %s, %s, %s, %s)
		SELECT gen_random_uuid(), 'Note ' || i,
		       '<p>Filler <b>text</b> number ' || i || ' about gardening</p>',
		       'plain ' || i, 'pp' || i
		FROM generate_series(1, %d) AS i`, f.qualified(), f.col(f.title.ID), f.col(f.body.ID), f.col(f.secret.ID), f.col(f.passprt.ID), rows))
	special := []struct{ title, body, secret, passport string }{
		{"Quarterly report", "<p>Müller GmbH sends the <i>Straßenbahn</i> invoice</p>", "-", "-"},
		{"Weekly summary", "<p>Customer Meyer asked about the Wartungsvertrag</p>", "launchcode", "-"},
		{"Travel plan", "<p>Flight to Hamburg, hotel near the Hauptbahnhof</p>", "-", "P1234567"},
		{"Hostile", "<p>don't stop &amp; think | it's (a) <b>test</b>: 100% !done</p>", "-", "-"},
	}
	for _, r := range special {
		f.exec(fmt.Sprintf(`INSERT INTO %s (id, %s, %s, %s, %s) VALUES (gen_random_uuid(), $1, $2, $3, $4)`,
			f.qualified(), f.col(f.title.ID), f.col(f.body.ID), f.col(f.secret.ID), f.col(f.passprt.ID)), r.title, r.body, r.secret, r.passport)
	}
	f.exec("ANALYZE " + f.qualified())
}

// grid is the answer of the grid's search box.
func (f *ftFixture) grid(c *client, text string) api.RecordsPage {
	f.s.t.Helper()
	var page api.RecordsPage
	c.ok(http.MethodPost, url("tables", f.table.ID.String(), "records", "query"),
		api.RecordsQuery{Search: text, Limit: 100}, &page)
	return page
}

func (f *ftFixture) gridTitles(c *client, text string) []string {
	f.s.t.Helper()
	page := f.grid(c, text)
	var out []string
	for _, r := range page.Records {
		if v, ok := r.Values[f.title.ID.String()].(string); ok {
			out = append(out, v)
		}
	}
	return out
}

// textFields are the fields a word index covers: every text field of the
// table, those of a new table included.
func (f *ftFixture) textFields() []uuid.UUID {
	var ids []uuid.UUID
	for _, fd := range getTable(f.admin, f.table.ID).Fields {
		switch fd.Type {
		case "text", "longText", "email", "url", "phone":
			ids = append(ids, fd.ID)
		}
	}
	return ids
}

// index asks for the indexes of the fields and waits until they are ready.
func (f *ftFixture) index(ids ...uuid.UUID) {
	f.s.t.Helper()
	ctx := context.Background()
	table, err := f.s.app.Tables.Load(ctx, f.table.ID)
	if err != nil {
		f.s.t.Fatal(err)
	}
	if _, err := f.s.app.FullText.Ask(ctx, table, ids, nil); err != nil {
		f.s.t.Fatal(err)
	}
	f.waitReady(ids...)
}

func (f *ftFixture) waitReady(ids ...uuid.UUID) {
	f.s.t.Helper()
	deadline := time.Now().Add(120 * time.Second)
	for _, id := range ids {
		testutil.EventuallyState(f.s.t, max(time.Until(deadline), time.Millisecond), "the index of "+id.String(), func() (bool, string) {
			if f.s.app.Advisor.Ready(context.Background(), f.table.ID, advisor.KindFullText, []uuid.UUID{id}) {
				return true, ""
			}
			list, _ := f.s.app.Advisor.List(context.Background(), f.table.ID)
			return false, fmt.Sprintf("%+v", list)
		})
	}
}

func (f *ftFixture) baseSearch(c *client, text string) api.SearchPage {
	f.s.t.Helper()
	return searchPage(c, f.base.ID, text, 50, "")
}

// A table that is large but has no index is searched as small tables are.
// Once every text field has its index, search compares words: whole words
// and word beginnings, in English and in German, every word of the text.
func TestFullTextWordsOnALargeTable(t *testing.T) {
	f := newFTFixture(t, ftWordsRows)

	// No index yet: any part of a word, and the answer says nothing of words.
	if got := f.gridTitles(f.admin, "uarterly rep"); !slices.Contains(got, "Quarterly report") {
		t.Fatalf("without an index a part of a word is not found: %v", got)
	}
	if p := f.grid(f.admin, "uarterly"); p.Matching != "" {
		t.Errorf("matching = %q without an index", p.Matching)
	}
	if p := f.baseSearch(f.admin, "uarterly"); p.Matching != records.MatchingSubstrings || len(p.NotSearched) != 0 {
		t.Errorf("base search without an index: matching %q, not searched %v", p.Matching, p.NotSearched)
	}

	f.index(f.textFields()...)

	for _, c := range []struct {
		text string
		want string // a title that must be found; empty: nothing at all
	}{
		{"quarterly", "Quarterly report"},
		{"QUARTER", "Quarterly report"},
		{"quarter rep", "Quarterly report"}, // every word begins a word
		{"müller", "Quarterly report"},
		{"mül", "Quarterly report"},
		{"straßenbahn", "Quarterly report"},
		{"straßen", "Quarterly report"},
		{"wartungs", "Weekly summary"},
		{"hauptbahn", "Travel plan"},
		{"invoice müller", "Quarterly report"},
		{"launchcode", "Weekly summary"},
		{"uarterly", ""},      // the middle of a word
		{"quarterly zzz", ""}, // one word does not match
		{"muller", ""},        // accents as written
		{"Weekly Müller", ""}, // words in different records
	} {
		page := f.grid(f.admin, c.text)
		var titles []string
		for _, r := range page.Records {
			titles = append(titles, fmt.Sprint(r.Values[f.title.ID.String()]))
		}
		if c.want == "" {
			if len(titles) != 0 {
				t.Errorf("%q finds %v, want nothing", c.text, titles)
			}
		} else if len(titles) != 1 || titles[0] != c.want {
			t.Errorf("%q finds %v, want %q", c.text, titles, c.want)
		}
		if page.Matching != records.MatchingWords {
			t.Errorf("%q: matching = %q, want words", c.text, page.Matching)
		}
	}

	// Rich text is indexed as its plain text: markup is not a word.
	if got := f.gridTitles(f.admin, "straßenbahn invoice"); len(got) != 1 {
		t.Errorf("rich text words: %v", got)
	}
	if got := f.gridTitles(f.admin, "<i>"); len(got) != 0 {
		t.Errorf("a tag is found: %v", got)
	}
	if got := f.gridTitles(f.admin, "i"); len(got) == 0 {
		t.Errorf("a single letter finds nothing")
	}

	// The base search agrees with the grid, and says so.
	p := f.baseSearch(f.admin, "müll")
	if p.Matching != records.MatchingWords || len(p.NotSearched) != 0 {
		t.Errorf("base search: matching %q, not searched %v", p.Matching, p.NotSearched)
	}
	if got := described(p.Results); !slices.Contains(got, "record:Quarterly report") {
		t.Errorf("base search finds %v", got)
	}
	if got := described(f.baseSearch(f.admin, "uarterly").Results); slices.Contains(got, "record:Quarterly report") {
		t.Errorf("base search finds the middle of a word: %v", got)
	}

	// The count of the grid uses the same predicate.
	var counted api.RecordsPage
	f.admin.ok(http.MethodPost, url("tables", f.table.ID.String(), "records", "query"),
		api.RecordsQuery{Search: "müller", IncludeCount: true, Limit: 10}, &counted)
	if counted.Total == nil || *counted.Total != 1 {
		t.Errorf("count = %v", counted.Total)
	}
}

// The text of a search is never read as query syntax.
func TestFullTextSearchTextIsNeverQuerySyntax(t *testing.T) {
	f := newFTFixture(t, 1200)
	f.index(f.textFields()...)

	long := strings.Repeat("quarter ", 24) + "x"
	for _, text := range []string{
		"'", "''", "\\", "\\'", "'; DROP TABLE x; --", "a & b", "a | b", "!a", "!", "&", "|", "(", ")", "()", "<->", "<2>", ":*", "a:*", "a:b",
		"*", "'a'", "\"a\"", "a'b", "a\\b", "!!!", "...", "---", "   x", "x   y", strings.Repeat("(", 150), strings.Repeat("a ", 99),
		long, strings.Repeat("ü", 200), "\u0000", "\t\n", "😀", "foo@bar.com", "http://example.org/a?b=c", "a+b=c", "100%", "_", "%",
	} {
		if strings.ContainsRune(text, 0) {
			continue // not valid text in PostgreSQL; the API refuses it elsewhere
		}
		r := f.admin.send(http.MethodPost, url("tables", f.table.ID.String(), "records", "query"),
			api.RecordsQuery{Search: text, Limit: 5})
		if r.status != http.StatusOK {
			t.Errorf("search %q: status %d: %s", text, r.status, r.body)
			continue
		}
		b := f.admin.send(http.MethodGet, url("bases", f.base.ID.String(), "search")+"?q="+urlQuery(text), nil)
		if b.status != http.StatusOK && b.status != http.StatusBadRequest && b.status != http.StatusUnprocessableEntity {
			t.Errorf("base search %q: status %d: %s", text, b.status, b.body)
		}
	}

	// Only punctuation: no word, nothing found (and no error).
	for _, text := range []string{"!!!", "&|!", "'", "..."} {
		if page := f.grid(f.admin, text); len(page.Records) != 0 {
			t.Errorf("%q finds %d records", text, len(page.Records))
		}
	}
	// Operators are words' neighbours, not operators: "stop & think" holds the
	// words stop and think, and "!done" is the word done.
	if got := f.gridTitles(f.admin, "stop & think"); len(got) != 1 || got[0] != "Hostile" {
		t.Errorf("stop & think finds %v", got)
	}
	if got := f.gridTitles(f.admin, "!done | zzz"); len(got) != 0 {
		t.Errorf("| acts as or: %v", got)
	}
	if got := f.gridTitles(f.admin, "don't"); len(got) != 1 {
		t.Errorf("don't finds %v", got)
	}
	// The table is still there.
	if got := f.gridTitles(f.admin, "quarterly"); len(got) != 1 {
		t.Errorf("after hostile input: %v", got)
	}
}

func urlQuery(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}

// With one field indexed and another still without an index, the table falls
// back to the search of any part of a word; once the last index is ready it
// compares words.
func TestFullTextMixedStateFallsBack(t *testing.T) {
	f := newFTFixture(t, 1500)
	// The job must not index the last field while the test looks at it.
	if err := f.s.app.Settings.Update(context.Background(), userID(f.s, adminEmail), map[string]any{advisor.KeyAutoIndex: false}); err != nil {
		t.Fatal(err)
	}
	var others []uuid.UUID // every text field but the passport field
	for _, id := range f.textFields() {
		if id != f.passprt.ID {
			others = append(others, id)
		}
	}
	f.index(others...)

	page := f.grid(f.admin, "uarterly")
	if page.Matching != "" || len(page.Records) != 1 {
		t.Fatalf("mixed state: matching %q, %d records", page.Matching, len(page.Records))
	}
	if got := f.gridTitles(f.admin, "1234567"); len(got) != 1 {
		t.Errorf("the not indexed field is not searched: %v", got)
	}

	// The health finding names the field that is missing.
	snap := f.snapshot()
	found := f.s.app.FullText.Source().Findings(context.Background(), snap)
	if len(found) != 1 || found[0].Kind != search.FindingSlow || found[0].Action == nil || found[0].Action.Kind != search.ActionIndex {
		t.Fatalf("findings = %+v", found)
	}
	if len(found[0].FieldIDs) != 1 || found[0].FieldIDs[0] != f.passprt.ID {
		t.Errorf("finding fields = %v, want the passport field", found[0].FieldIDs)
	}

	f.index(f.passprt.ID)
	if page := f.grid(f.admin, "passport"); page.Matching != records.MatchingWords {
		t.Errorf("all indexed: matching = %q", page.Matching)
	}
	if got := f.gridTitles(f.admin, "uarterly"); len(got) != 0 {
		t.Errorf("a part of a word is found with every index ready: %v", got)
	}
	if again := f.s.app.FullText.Source().Findings(context.Background(), f.snapshot()); len(again) != 0 {
		t.Errorf("the finding stays: %+v", again)
	}
}

func (f *ftFixture) snapshot() tablehealth.Snapshot {
	f.s.t.Helper()
	ctx := context.Background()
	table, err := f.s.app.Tables.Load(ctx, f.table.ID)
	if err != nil {
		f.s.t.Fatal(err)
	}
	snap, err := f.s.app.TableHealth.SnapshotOf(ctx, table)
	if err != nil {
		f.s.t.Fatal(err)
	}
	snap.Table = table
	return snap
}

// The job asks for the indexes of a large table when automatic indexes are
// on, and leaves them to the health finding when they are off.
func TestFullTextIsAskedForAutomaticallyOrOnAClick(t *testing.T) {
	f := newFTFixture(t, 1500)
	ctx := context.Background()
	user := userID(f.s, adminEmail)

	if err := f.s.app.Settings.Update(ctx, user, map[string]any{advisor.KeyAutoIndex: false}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.app.FullText.Maintain(ctx); err != nil {
		t.Fatal(err)
	}
	if list, _ := f.s.app.Advisor.List(ctx, f.table.ID); len(list) != 0 {
		t.Fatalf("an index is built with automatic indexes off: %+v", list)
	}
	found := f.s.app.FullText.Source().Findings(ctx, f.snapshot())
	if len(found) != 1 || found[0].Action == nil || found[0].Action.Auto {
		t.Fatalf("finding = %+v, want one with a button and no automatic action", found)
	}
	if found[0].Severity != tablehealth.Advice || len(found[0].FieldIDs) != len(f.textFields()) {
		t.Errorf("finding = %+v", found[0])
	}

	// The button.
	if err := f.s.app.FullText.Source().Apply(ctx, aiActor(f.s), found[0]); err != nil {
		t.Fatal(err)
	}
	f.waitReady(f.textFields()...)
	var by *uuid.UUID
	if err := f.s.pool.QueryRow(ctx, `SELECT created_by FROM deskdb.managed_indexes WHERE table_id = $1 LIMIT 1`, f.table.ID).Scan(&by); err != nil || by == nil {
		t.Errorf("created_by = %v, %v: a click is a person's", by, err)
	}
	if n := f.s.count(`SELECT count(*) FROM deskdb.managed_indexes WHERE table_id = $1 AND kind = 'fulltext' AND state = 'ready'`, f.table.ID); n != len(f.textFields()) {
		t.Errorf("%d ready full-text indexes, want one per field (one per text field)", n)
	}

	// Automatic: a text field added to the large table gets its index.
	if err := f.s.app.Settings.Update(ctx, user, map[string]any{advisor.KeyAutoIndex: true}); err != nil {
		t.Fatal(err)
	}
	extra := addField(f.admin, f.table.ID, "Extra", "text", nil)
	if err := f.s.app.FullText.Maintain(ctx); err != nil {
		t.Fatal(err)
	}
	f.waitReady(extra.ID)
	var system bool
	if err := f.s.pool.QueryRow(ctx, `SELECT created_by IS NULL FROM deskdb.managed_indexes WHERE table_id = $1 AND field_ids = $2`, f.table.ID, []uuid.UUID{extra.ID}).Scan(&system); err != nil || !system {
		t.Errorf("the automatic index is a system one: %v, %v", system, err)
	}

	// A deleted field is in the trash and no longer searched, and the table
	// keeps its word search; purging the field drops its index with it.
	f.admin.ok(http.MethodDelete, url("fields", extra.ID.String()), nil, nil)
	f.waitReady(f.textFields()...)
	if page := f.grid(f.admin, "quarterly"); page.Matching != records.MatchingWords {
		t.Errorf("after deleting a field: matching = %q", page.Matching)
	}
	if r := purge(f.admin, trashItem(f.admin, f.ws.ID, "field", extra.ID)); r.status != http.StatusNoContent && r.status != http.StatusOK {
		t.Fatalf("purge: %d %s", r.status, r.body)
	}
	if n := f.s.count(`SELECT count(*) FROM deskdb.managed_indexes WHERE field_ids @> ARRAY[$1]::uuid[]`, extra.ID); n != 0 {
		t.Errorf("%d indexes of the deleted field remain", n)
	}
}

// A field the caller cannot see is not searched, whether it is hidden by a
// rule or holds personal data they may not read, with and without indexes.
func TestFullTextNeverSearchesWhatTheCallerCannotSee(t *testing.T) {
	f := newFTFixture(t, 1500)
	viewer := f.s.member(f.ws.ID, "ft-viewer@example.org", "Viewer", authz.RoleViewer)
	f.admin.ok(http.MethodPut, url("tables", f.table.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: f.secret.ID, Access: api.RoleFieldAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}}},
	}, nil)
	f.admin.ok(http.MethodPatch, url("fields", f.passprt.ID.String()), map[string]any{"personalData": true}, nil)

	check := func(state string) {
		t.Helper()
		if got := f.gridTitles(f.admin, "launchcode"); len(got) != 1 {
			t.Errorf("%s: the owner does not find the hidden field's word: %v", state, got)
		}
		if got := f.gridTitles(f.admin, "p1234567"); len(got) != 1 {
			t.Errorf("%s: the owner does not find the personal field's word: %v", state, got)
		}
		for _, word := range []string{"launchcode", "p1234567", "launch", "p12345"} {
			if p := f.grid(viewer, word); len(p.Records) != 0 {
				t.Errorf("%s: a viewer finds %q in a field they cannot read: %d records", state, word, len(p.Records))
			}
			if got := described(f.baseSearch(viewer, word).Results); len(got) != 0 {
				t.Errorf("%s: a viewer finds %q through the base search: %v", state, word, got)
			}
			if body := f.admin.send(http.MethodGet, url("bases", f.base.ID.String(), "search")+"?q="+word, nil); body.status != 200 {
				t.Errorf("owner search: %d", body.status)
			}
		}
		// What they may read is searched as for anyone.
		if got := f.gridTitles(viewer, "quarterly"); len(got) != 1 {
			t.Errorf("%s: a viewer does not find a visible word: %v", state, got)
		}
	}
	check("without indexes")
	// The viewer's search needs only the indexes of the fields they can read.
	f.index(f.textFields()...)
	check("with indexes")
	if p := f.grid(viewer, "quarterly"); p.Matching != records.MatchingWords {
		t.Errorf("a viewer's matching = %q", p.Matching)
	}
}

// A large table without an index that cannot be searched within the limit is
// reported as not searched, and the rest of the base is searched.
func TestFullTextBaseSearchKeepsItsTimeBound(t *testing.T) {
	f := newFTFixture(t, 60_000)
	// A second, small table with a hit.
	small := createTable(f.admin, f.base.ID, "Small notes")
	addRecords(f.admin, small, "Quarterly plan")
	f.s.app.FullText.SetTableLimit(time.Millisecond)

	start := time.Now()
	p := f.baseSearch(f.admin, "zzabsent")
	if time.Since(start) > 10*time.Second {
		t.Errorf("the base search took %v", time.Since(start))
	}
	if len(p.NotSearched) != 1 || p.NotSearched[0].TableID != f.table.ID || p.NotSearched[0].Reason != search.ReasonNoIndex {
		tb, _ := f.s.app.Tables.Load(context.Background(), f.table.ID)
		t.Fatalf("not searched = %+v; class %v; results %d", p.NotSearched, f.s.app.TableHealth.SizeClass(context.Background(), tb), len(p.Results))
	}
	if got := described(f.baseSearch(f.admin, "quarterly").Results); !slices.Contains(got, "record:Quarterly plan") {
		t.Errorf("the small table is not searched: %v", got)
	}

	// While the index is built the reason says so.
	ctx := context.Background()
	table, _ := f.s.app.Tables.Load(ctx, f.table.ID)
	if _, err := f.s.app.FullText.Ask(ctx, table, f.textFields(), nil); err != nil {
		t.Fatal(err)
	}
	for range 100 {
		list, _ := f.s.app.Advisor.List(ctx, f.table.ID)
		building := false
		for _, x := range list {
			building = building || x.State == advisor.StateBuilding
		}
		if building {
			p := f.baseSearch(f.admin, "zzabsent")
			if len(p.NotSearched) == 1 && p.NotSearched[0].Reason != search.ReasonBuilding {
				// The build may have ended between the two calls.
				if !f.s.app.Advisor.Ready(ctx, f.table.ID, advisor.KindFullText, []uuid.UUID{f.title.ID}) {
					t.Errorf("while building: not searched = %+v", p.NotSearched)
				}
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	f.s.app.FullText.SetTableLimit(search.DefaultTableLimit)
	f.waitReady(f.textFields()...)
	p = f.baseSearch(f.admin, "gardening")
	if len(p.NotSearched) != 0 || p.Matching != records.MatchingWords {
		t.Errorf("after the build: not searched %v, matching %q", p.NotSearched, p.Matching)
	}
}

// The index is used by the plan, and the expression the search writes is the
// one the index holds.
func TestFullTextPlanUsesTheIndex(t *testing.T) {
	f := newFTFixture(t, 3000)
	f.index(f.textFields()...)
	ctx := context.Background()
	table, err := f.s.app.Tables.Load(ctx, f.table.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range f.textFields() {
		field, _ := table.Field(id)
		sql := fmt.Sprintf(`EXPLAIN SELECT id FROM %s WHERE %s @@ to_tsquery('simple', 'quarter:*')`, f.qualified(), records.FullTextVector(table, field))
		tx, err := f.s.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
			t.Fatal(err)
		}
		rows, err := tx.Query(ctx, sql)
		if err != nil {
			t.Fatal(err)
		}
		var plan strings.Builder
		for rows.Next() {
			var line string
			_ = rows.Scan(&line)
			plan.WriteString(line + "\n")
		}
		rows.Close()
		_ = tx.Rollback(ctx)
		if !strings.Contains(plan.String(), "di_") || strings.Contains(plan.String(), "Seq Scan") {
			t.Errorf("the plan for %s does not use its index:\n%s", field.Name, plan.String())
		}
	}
}

// One million records: the word search answers in milliseconds. It takes
// minutes to prepare, so it runs only when DESKDB_FULLTEXT_ROWS is set.
func TestFullTextOneMillionRecords(t *testing.T) {
	raw := os.Getenv("DESKDB_FULLTEXT_ROWS")
	if raw == "" {
		t.Skip("set DESKDB_FULLTEXT_ROWS=1000000 to run the large timing test")
	}
	rows, err := strconv.Atoi(raw)
	if err != nil || rows < 1 {
		t.Fatalf("DESKDB_FULLTEXT_ROWS = %q", raw)
	}
	f := newFTFixture(t, rows)
	f.index(f.textFields()...)
	// The job collects the statistics the planner needs for the new indexes.
	if err := f.s.app.FullText.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}

	var worst time.Duration
	for _, text := range []string{"quarterly", "müll", "note 777", "gardening 5000", "wartungs"} {
		start := time.Now()
		page := f.grid(f.admin, text)
		d := time.Since(start)
		worst = max(worst, d)
		t.Logf("%q: %d records in %v (%s)", text, len(page.Records), d, page.Matching)
		if page.Matching != records.MatchingWords {
			t.Errorf("matching = %q", page.Matching)
		}
	}
	start := time.Now()
	p := f.baseSearch(f.admin, "quarterly")
	t.Logf("base search: %v, matching %s", time.Since(start), p.Matching)
	if worst > 2*time.Second {
		t.Errorf("slowest search %v", worst)
	}
}

// The full-text index of a time series is built partition by partition, and
// each partition's index names the column without the parent's name.
func TestFullTextIndexOnATimeSeries(t *testing.T) {
	s := startConfigured(t, nil)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Logs base")
	var created api.Table
	admin.ok(http.MethodPost, apiPrefix+"/bases/"+base.ID.String()+"/tables", map[string]any{"name": "Logs", "storage": map[string]any{
		"kind": "time_series", "timeFieldName": "At", "partitionWidth": "day",
	}}, &created)
	note := addField(admin, created.ID, "Note", "text", nil)
	logs := getTable(admin, created.ID)
	at := fieldNamed(admin, logs, "At")
	day := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	var inputs []api.RecordInput
	for i := 0; i < 3; i++ {
		inputs = append(inputs, api.RecordInput{Values: map[string]any{
			at.ID.String(): day.AddDate(0, 0, i*40).Format(time.RFC3339), note.ID.String(): fmt.Sprintf("pump %d stopped", i),
		}})
	}
	addRecordsWith(admin, logs.ID, inputs)
	schema, phys := s.physical(logs.ID)
	if n := s.count(`SELECT count(*) FROM pg_inherits i JOIN pg_class p ON p.oid = i.inhparent JOIN pg_namespace n ON n.oid = p.relnamespace
		WHERE n.nspname = $1 AND p.relname = $2`, schema, phys); n < 3 {
		t.Fatalf("the table has %d partitions, the test needs several", n)
	}

	ctx := context.Background()
	table, err := s.app.Tables.Load(ctx, logs.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.app.FullText.Ask(ctx, table, []uuid.UUID{note.ID}, nil); err != nil {
		t.Fatal(err)
	}
	testutil.EventuallyState(t, 120*time.Second, "the full-text index", func() (bool, string) {
		if s.app.Advisor.Ready(ctx, logs.ID, advisor.KindFullText, []uuid.UUID{note.ID}) {
			return true, ""
		}
		list, _ := s.app.Advisor.List(ctx, logs.ID)
		return false, fmt.Sprintf("%+v", list)
	})
	// Every partition has its valid index, attached to the parent's.
	if n := s.count(`SELECT count(*) FROM pg_inherits h
		JOIN pg_class p ON p.oid = h.inhparent JOIN pg_namespace n ON n.oid = p.relnamespace
		JOIN pg_index x ON x.indrelid = h.inhrelid
		WHERE n.nspname = $1 AND p.relname = $2 AND x.indisvalid AND pg_get_indexdef(x.indexrelid) LIKE '%to_tsvector%'`, schema, phys); n < 3 {
		t.Fatalf("%d partitions have a valid full-text index, want all", n)
	}
}
