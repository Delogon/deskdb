package integration

import (
	"net/http"
	neturl "net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

// searchBase answers a base search for term. query holds the other parameters.
func searchBase(c *client, baseID uuid.UUID, term string, query neturl.Values) response {
	c.t.Helper()
	params := neturl.Values{}
	for k, v := range query {
		params[k] = v
	}
	params.Set("q", term)
	return c.send(http.MethodGet, url("bases", baseID.String(), "search")+"?"+params.Encode(), nil)
}

// searchPage returns one page of a search, or stops the test when it is refused.
func searchPage(c *client, baseID uuid.UUID, term string, limit int, cursor string) api.SearchPage {
	c.t.Helper()
	query := neturl.Values{"limit": {strconv.Itoa(limit)}}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	var page api.SearchPage
	r := searchBase(c, baseID, term, query)
	r.wantStatus(http.StatusOK)
	r.into(&page)
	if page.Results == nil {
		c.t.Fatalf("a page of results is null, want a list")
	}
	return page
}

// searchAll runs every page of a base search and returns the results in order.
func searchAll(c *client, baseID uuid.UUID, term string, limit int) []api.SearchResult {
	c.t.Helper()
	var all []api.SearchResult
	cursor := ""
	for range 100 {
		page := searchPage(c, baseID, term, limit, cursor)
		all = append(all, page.Results...)
		if page.NextCursor == "" {
			return all
		}
		if len(page.Results) == 0 {
			c.t.Fatalf("an empty page still has a cursor")
		}
		cursor = page.NextCursor
	}
	c.t.Fatal("the search never ends")
	return nil
}

// described lists results as "kind:name", which tells them apart.
func described(results []api.SearchResult) []string {
	out := make([]string, 0, len(results))
	for _, r := range results {
		out = append(out, r.Kind+":"+r.Name)
	}
	return out
}

// without removes named results from a list.
func without(list []string, gone ...string) []string {
	out := make([]string, 0, len(list))
	for _, item := range list {
		if !slices.Contains(gone, item) {
			out = append(out, item)
		}
	}
	return out
}

// samePages says whether two searches were cut into the same pages.
func samePages(a, b [][]string) bool {
	return slices.EqualFunc(a, b, slices.Equal)
}

func TestBaseSearchFindsRecordsTablesViewsAndFieldsInOrder(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "CRM")
	first := firstTable(admin, base.ID)
	contacts := createTable(admin, base.ID, "Acme contacts")
	deals := createTable(admin, base.ID, "Deals")
	acmeID := addField(admin, deals.ID, "Acme ID", "number", nil)
	notes := addField(admin, deals.ID, "Remarks", "longText", map[string]any{"richText": true})
	var personal api.View
	admin.ok(http.MethodPost, url("tables", contacts.ID.String(), "views"), map[string]any{
		"name": "Acme private", "kind": "list", "personal": true,
	}, &personal)
	shared := createView(admin, deals.ID, "Acme pipeline")
	contactName := primary(admin, contacts).ID.String()
	addRecordsWith(admin, contacts.ID, []api.RecordInput{
		{Values: map[string]any{contactName: "Acme Corp"}},
		{Values: map[string]any{contactName: "Globex"}},
	})
	dealName := primary(admin, deals).ID.String()
	addRecordsWith(admin, deals.ID, []api.RecordInput{
		{Values: map[string]any{dealName: "Renewal", notes.ID.String(): "<p>Talk to <b>Acme</b> about it</p>"}},
		{Values: map[string]any{dealName: "ACME renewal"}},
		{Values: map[string]any{dealName: "Unrelated"}},
	})
	// The first table holds nothing that matches, so a page has to look
	// past it.
	addRecordsWith(admin, first.ID, []api.RecordInput{
		{Values: map[string]any{primary(admin, getTable(admin, first.ID)).ID.String(): "Nothing here"}},
	})

	// Tables, then views, fields and records; each where its table comes.
	// The text matches ignoring case and surrounding space, as the search of
	// a grid does.
	want := []string{
		"table:Acme contacts", "view:Acme private", "view:Acme pipeline", "field:Acme ID",
		"record:Acme Corp", "record:Renewal", "record:ACME renewal",
	}
	for _, term := range []string{"acme", "  ACME  "} {
		if got := described(searchAll(admin, base.ID, term, 20)); !slices.Equal(got, want) {
			t.Fatalf("search %q = %v, want %v", term, got, want)
		}
	}
	// The page size changes where pages end, not what they hold.
	if got := described(searchAll(admin, base.ID, "acme", 2)); !slices.Equal(got, want) {
		t.Fatalf("pages of two = %v, want %v", got, want)
	}

	results := searchAll(admin, base.ID, "acme", 20)
	byName := map[string]api.SearchResult{}
	for _, r := range results {
		byName[r.Kind+":"+r.Name] = r
	}
	if r := byName["table:Acme contacts"]; r.ID != contacts.ID || r.TableID != contacts.ID ||
		r.TableName != "Acme contacts" || r.Detail != "" || r.Personal {
		t.Fatalf("table = %+v", r)
	}
	if r := byName["view:Acme private"]; r.ID != personal.ID || r.TableID != contacts.ID ||
		r.TableName != "Acme contacts" || r.Detail != "list" || !r.Personal {
		t.Fatalf("personal view = %+v", r)
	}
	if r := byName["view:Acme pipeline"]; r.ID != shared.ID || r.TableID != deals.ID ||
		r.Detail != "grid" || r.Personal {
		t.Fatalf("shared view = %+v", r)
	}
	if r := byName["field:Acme ID"]; r.ID != acmeID.ID || r.TableID != deals.ID ||
		r.TableName != "Deals" || r.Detail != "number" {
		t.Fatalf("field = %+v", r)
	}
	// A record is named by its primary value, whatever matched. The rich text
	// matched through its markup, which the search strips.
	if r := byName["record:Renewal"]; r.ID == uuid.Nil || r.TableID != deals.ID ||
		r.TableName != "Deals" || r.Detail != "" || r.Personal {
		t.Fatalf("record matched by its notes = %+v", r)
	}

	// Nothing in the base matches: an empty page, not an error.
	response := searchBase(admin, base.ID, "no-such-thing-anywhere", nil)
	var empty api.SearchPage
	response.wantStatus(http.StatusOK)
	response.into(&empty)
	if empty.Results == nil || len(empty.Results) != 0 || empty.NextCursor != "" {
		t.Fatalf("search without a match = %+v", empty)
	}
	if !strings.Contains(string(response.body), `"results":[]`) {
		t.Fatalf("an empty page is not an empty list: %s", response.body)
	}

	// The text and the page size are bounded, in the words of the other
	// searches and pages.
	admin.send(http.MethodGet, url("bases", base.ID.String(), "search"), nil).
		refused(http.StatusUnprocessableEntity, "search text")
	searchBase(admin, base.ID, "   ", nil).refused(http.StatusUnprocessableEntity, "search text")
	searchBase(admin, base.ID, strings.Repeat("a", 201), nil).
		refused(http.StatusUnprocessableEntity, "at most 200 characters")
	searchBase(admin, base.ID, "acme", neturl.Values{"limit": {"51"}}).
		refused(http.StatusUnprocessableEntity, "between 1 and 50")
	searchBase(admin, base.ID, "acme", neturl.Values{"limit": {"-1"}}).
		refused(http.StatusUnprocessableEntity, "between 1 and 50")
	searchBase(admin, base.ID, "acme", neturl.Values{"cursor": {"not-a-cursor"}}).
		refused(http.StatusUnprocessableEntity, "cursor")
	// Someone without a session is asked to sign in before anything else.
	s.browser().send(http.MethodGet, url("bases", base.ID.String(), "search")+"?q=acme", nil).
		wantStatus(http.StatusUnauthorized)
}

func TestBaseSearchPagesInStableOrder(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Pipeline")
	deals := createTable(admin, base.ID, "Deals")
	board := createView(admin, deals.ID, "Deal board")
	addField(admin, deals.ID, "Deal size", "number", nil)
	addRecords(admin, deals, "Deal A", "Deal B")

	// A page ends in every kind of result, and the next one continues in
	// order: the kinds in their order, and inside a kind by table and id.
	var pages [][]string
	cursor := ""
	for {
		page := searchPage(admin, base.ID, "deal", 2, cursor)
		pages = append(pages, described(page.Results))
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	want := [][]string{
		{"table:Deals", "view:Deal board"},
		{"field:Deal size", "record:Deal A"},
		{"record:Deal B"},
	}
	if !samePages(pages, want) {
		t.Fatalf("pages of two = %v, want %v", pages, want)
	}

	// Records page through their table, by id. A record that arrives between
	// two pages has a later id, so it comes last and nothing is shown twice.
	leads := createTable(admin, base.ID, "Leads")
	addRecords(admin, leads, "Lead 1", "Lead 2", "Lead 3", "Lead 4", "Lead 5", "Lead 6", "Lead 7", "Other")
	p1 := searchPage(admin, base.ID, "lead", 3, "")
	addRecords(admin, leads, "Lead 8")
	p2 := searchPage(admin, base.ID, "lead", 3, p1.NextCursor)
	p3 := searchPage(admin, base.ID, "lead", 3, p2.NextCursor)
	p4 := searchPage(admin, base.ID, "lead", 3, p3.NextCursor)
	got := [][]string{described(p1.Results), described(p2.Results), described(p3.Results), described(p4.Results)}
	want = [][]string{
		{"table:Leads", "record:Lead 1", "record:Lead 2"},
		{"record:Lead 3", "record:Lead 4", "record:Lead 5"},
		{"record:Lead 6", "record:Lead 7", "record:Lead 8"},
		{},
	}
	if !samePages(got, want) || p1.NextCursor == "" || p2.NextCursor == "" || p3.NextCursor == "" || p4.NextCursor != "" {
		t.Fatalf("pages of three = %v (cursors %q %q %q %q), want %v",
			got, p1.NextCursor, p2.NextCursor, p3.NextCursor, p4.NextCursor, want)
	}
	// Nine results remain. A page that ends exactly where the results end
	// still says so, and the page after it is the last, empty one.
	full := searchPage(admin, base.ID, "lead", 9, "")
	if n := len(full.Results); n != 9 || full.NextCursor == "" {
		t.Fatalf("a full page of %d results, cursor %q", n, full.NextCursor)
	}
	if last := searchPage(admin, base.ID, "lead", 9, full.NextCursor); len(last.Results) != 0 || last.NextCursor != "" {
		t.Fatalf("the page after a full one = %v, cursor %q", described(last.Results), last.NextCursor)
	}
	if over := searchPage(admin, base.ID, "lead", 10, ""); len(over.Results) != 9 || over.NextCursor != "" {
		t.Fatalf("a page of ten = %v, cursor %q", described(over.Results), over.NextCursor)
	}

	// A cursor that names what the base no longer has is refused, rather
	// than continued from somewhere else: a view, or the table of records.
	createView(admin, deals.ID, "Deal list")
	p := searchPage(admin, base.ID, "deal", 2, "")
	if got := described(p.Results); !slices.Equal(got, []string{"table:Deals", "view:Deal board"}) {
		t.Fatalf("a page that ends inside the views = %v", got)
	}
	admin.send(http.MethodDelete, url("views", board.ID.String()), nil).wantStatus(http.StatusNoContent)
	searchBase(admin, base.ID, "deal", neturl.Values{"limit": {"2"}, "cursor": {p.NextCursor}}).
		refused(http.StatusUnprocessableEntity, "no longer matches the base")
	leadsCursor := searchPage(admin, base.ID, "lead", 3, "").NextCursor
	admin.send(http.MethodDelete, url("tables", leads.ID.String()), nil).wantStatus(http.StatusNoContent)
	searchBase(admin, base.ID, "lead", neturl.Values{"limit": {"3"}, "cursor": {leadsCursor}}).
		refused(http.StatusUnprocessableEntity, "no longer matches the base")
}

func TestBaseSearchHidesTrashedAndInaccessibleContent(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	const editorEmail = "editor@example.org"
	editor := s.stranger(editorEmail, "Editor")
	if _, err := s.pool.Exec(t.Context(), `
		INSERT INTO deskdb.memberships (workspace_id, user_id, role)
		SELECT $1, id, 'editor' FROM deskdb.users WHERE email = $2`, ws.ID, editorEmail); err != nil {
		t.Fatal(err)
	}

	base := createBase(admin, ws.ID, "Alpha")
	zeta := createTable(admin, base.ID, "Zeta table")
	other := createTable(admin, base.ID, "Other")
	shared := createView(admin, zeta.ID, "Zeta view")
	var mine api.View
	admin.ok(http.MethodPost, url("tables", zeta.ID.String(), "views"),
		map[string]any{"name": "Zeta mine", "personal": true}, &mine)
	zetaField := addField(admin, zeta.ID, "Zeta field", "text", nil)
	secret := addField(admin, other.ID, "Secret zeta", "text", nil)
	addRecords(admin, zeta, "Zeta A")
	addRecordsWith(admin, zeta.ID, []api.RecordInput{
		{Values: map[string]any{primary(admin, zeta).ID.String(): "Plain B", zetaField.ID.String(): "zeta"}},
	})
	addRecordsWith(admin, other.ID, []api.RecordInput{
		{Values: map[string]any{primary(admin, other).ID.String(): "Plain C", secret.ID.String(): "zeta"}},
	})
	d := addRecords(admin, other, "Zeta D")
	addRecords(admin, other, "Plain E")

	// Another base of the same workspace holds a match of its own.
	elsewhere := createBase(admin, ws.ID, "Beta")
	far := createTable(admin, elsewhere.ID, "Zeta elsewhere")
	farRecord := addRecords(admin, far, "zeta in another base")

	everything := []string{
		"table:Zeta table", "view:Zeta view", "view:Zeta mine", "field:Zeta field", "field:Secret zeta",
		"record:Zeta A", "record:Plain B", "record:Plain C", "record:Zeta D",
	}
	if got := described(searchAll(admin, base.ID, "zeta", 2)); !slices.Equal(got, everything) {
		t.Fatalf("the owner's search = %v, want %v", got, everything)
	}
	// Another user's personal view is invisible, and so not found.
	if got := described(searchAll(editor, base.ID, "zeta", 20)); !slices.Equal(got, without(everything, "view:Zeta mine")) {
		t.Fatalf("the editor's search = %v, want %v", got, without(everything, "view:Zeta mine"))
	}

	// Each base holds its own results.
	farHit := searchAll(admin, elsewhere.ID, "zeta", 20)
	if !slices.Equal(described(farHit), []string{"table:Zeta elsewhere", "record:zeta in another base"}) ||
		farHit[1].ID != farRecord[0].ID || farHit[1].TableID != far.ID {
		t.Fatalf("the other base's search = %+v", farHit)
	}

	// A field in the trash keeps its column, but its values are not
	// searched: the record that matched through it no longer does.
	admin.send(http.MethodDelete, url("fields", secret.ID.String()), nil).wantStatus(http.StatusNoContent)
	var column string
	if err := s.pool.QueryRow(t.Context(),
		`SELECT physical_name FROM deskdb.fields WHERE id = $1`, secret.ID).Scan(&column); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.columns(other.ID)[column]; !ok {
		t.Fatalf("the column of %q is gone; the test assumes a trashed field keeps it", secret.Name)
	}
	want := without(everything, "field:Secret zeta", "record:Plain C")
	if got := described(searchAll(admin, base.ID, "zeta", 20)); !slices.Equal(got, want) {
		t.Fatalf("after trashing the field = %v, want %v", got, want)
	}
	// Nor are a trashed view, a deleted record and a trashed table, with
	// everything in it.
	admin.send(http.MethodDelete, url("views", shared.ID.String()), nil).wantStatus(http.StatusNoContent)
	if n := deleteRecords(admin, other.ID, d[0].ID); n != 1 {
		t.Fatalf("%d records deleted, want 1", n)
	}
	want = without(want, "view:Zeta view", "record:Zeta D")
	if got := described(searchAll(admin, base.ID, "zeta", 20)); !slices.Equal(got, want) {
		t.Fatalf("after trashing the view and the record = %v, want %v", got, want)
	}
	admin.send(http.MethodDelete, url("tables", zeta.ID.String()), nil).wantStatus(http.StatusNoContent)
	if got := searchAll(admin, base.ID, "zeta", 20); len(got) != 0 {
		t.Fatalf("after trashing the table = %v, want nothing", described(got))
	}

	// A base in the trash, a base that does not exist, and a base of a
	// workspace the viewer does not belong to are all simply not found.
	admin.send(http.MethodDelete, url("bases", elsewhere.ID.String()), nil).wantStatus(http.StatusNoContent)
	searchBase(admin, elsewhere.ID, "zeta", nil).refused(http.StatusNotFound, "not found")
	searchBase(admin, uuid.New(), "zeta", nil).refused(http.StatusNotFound, "not found")
	s.stranger("stranger@example.org", "Stranger").send(http.MethodGet,
		url("bases", base.ID.String(), "search")+"?q=zeta", nil).refused(http.StatusNotFound, "not found")
}
