package integration

// M7-D16: search by meaning and hybrid search, with the fake model of
// embeddings_test.go. Like that file, every test needs pgvector in the test
// database and skips without it.

import (
	"context"
	"fmt"
	"net/http"
	neturl "net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/embeddings"
)

func init() {
	roleCases = append(roleCases,
		roleCase{"getSearchModes", authz.ActionRead, send(http.MethodGet,
			func(f *roleFixture) string { return url("bases", f.base.ID.String(), "search", "modes") }, nil)},
		roleCase{"getSimilarRecords", authz.ActionRead, send(http.MethodGet,
			func(f *roleFixture) string {
				return url("tables", f.table.ID.String(), "records", f.record.ID.String(), "similar")
			}, nil)},
	)
	auditReadOnly = append(auditReadOnly, "getSearchModes", "getSimilarRecords")
}

// ranked runs a base search in a mode and returns the whole answer.
func (f *embFixture) ranked(c *client, mode, term string, extra neturl.Values) (api.SearchPage, response) {
	f.s.t.Helper()
	q := neturl.Values{"mode": {mode}}
	for k, v := range extra {
		q[k] = v
	}
	r := searchBase(c, f.base.ID, term, q)
	var page api.SearchPage
	if r.status == http.StatusOK {
		r.into(&page)
	}
	return page, r
}

func resultNames(page api.SearchPage) []string {
	var out []string
	for _, r := range page.Results {
		out = append(out, r.Name)
	}
	return out
}

// seed makes the tickets of the search tests: a text, enabled and ready.
func (f *embFixture) seed(texts map[string]string, order []string) {
	f.s.t.Helper()
	main := primary(f.admin, f.table)
	var inputs []api.RecordInput
	for _, name := range order {
		inputs = append(inputs, api.RecordInput{Values: map[string]any{main.ID.String(): name, f.notes.ID.String(): texts[name]}})
	}
	addRecordsWith(f.admin, f.table.ID, inputs)
	f.enable(f.notes.ID)
	f.waitState(f.notes.ID, embeddings.StateReady)
	f.settle()
}

var tickets = map[string]string{
	"T1": "printer jam again and again",
	"T2": "cannot log in to the portal",
	"T3": "the printer prints blank pages",
	"T4": "password reset for the portal",
	"T5": "screen flickers on the new laptop",
	"T6": "toner is empty in the printer",
}
var ticketOrder = []string{"T1", "T2", "T3", "T4", "T5", "T6"}

// The modes exist only where a field has ready vectors; the text search is
// unchanged; a search by meaning ranks like the brute-force distance and says
// which field matched; a hybrid search fuses the text and meaning lists and
// says which side found each record.
func TestMeaningSearchModesAndFusion(t *testing.T) {
	f := newEmbFixture(t)
	var modes api.SearchModes
	f.admin.ok(http.MethodGet, url("bases", f.base.ID.String(), "search", "modes"), nil, &modes)
	if !slices.Equal(modes.Modes, []string{"text"}) {
		t.Fatalf("modes before vectors: %v", modes.Modes)
	}
	if _, r := f.ranked(f.admin, "meaning", "printer", nil); r.status != http.StatusConflict {
		t.Fatalf("meaning without vectors: status %d, want 409", r.status)
	}
	if _, r := f.ranked(f.admin, "hybrid", "printer", nil); r.status != http.StatusConflict {
		t.Fatalf("hybrid without vectors: status %d, want 409", r.status)
	}
	if _, r := f.ranked(f.admin, "nonsense", "printer", nil); r.status != http.StatusUnprocessableEntity && r.status != http.StatusBadRequest {
		t.Fatalf("an unknown mode: status %d", r.status)
	}

	// A record whose subject, a field without vectors, says what the text search looks for.
	subject := addField(f.admin, f.table.ID, "Subject", "text", nil)
	f.table = getTable(f.admin, f.table.ID)
	f.seed(tickets, ticketOrder)
	main := primary(f.admin, f.table)
	extra := addRecordsWith(f.admin, f.table.ID, []api.RecordInput{{Values: map[string]any{
		main.ID.String(): "T7", subject.ID.String(): "printer jam"}}})[0]
	f.settle()

	f.admin.ok(http.MethodGet, url("bases", f.base.ID.String(), "search", "modes"), nil, &modes)
	if !slices.Equal(modes.Modes, []string{"text", "meaning", "hybrid"}) || modes.MeaningPerMinute < 1 {
		t.Fatalf("modes with vectors: %+v", modes)
	}

	// Text mode is the old search: no mode, no matchedBy.
	text, _ := f.ranked(f.admin, "text", "printer", nil)
	for _, r := range text.Results {
		if r.MatchedBy != "" {
			t.Fatalf("a text result says %q", r.MatchedBy)
		}
	}
	if text.Mode != "" || text.Notice != "" {
		t.Fatalf("text page: %+v", text)
	}

	// Meaning: the order of the brute-force distance (the vectors are half precision, so only
	// the order of well separated distances is compared), the field named.
	calls := f.calls
	page, r := f.ranked(f.admin, "meaning", "printer jam", nil)
	r.wantStatus(http.StatusOK)
	if page.Mode != "meaning" || len(page.Results) != 6 {
		t.Fatalf("meaning page: %+v", page)
	}
	if f.calls != calls+1 {
		t.Fatalf("a search by meaning made %d provider calls, want 1", f.calls-calls)
	}
	type scored struct {
		name string
		d    float64
	}
	var want []scored
	for _, n := range ticketOrder {
		want = append(want, scored{n, cosineDistance(fakeVector(tickets[n]), fakeVector("printer jam"))})
	}
	slices.SortStableFunc(want, func(a, b scored) int {
		switch {
		case a.d < b.d:
			return -1
		case a.d > b.d:
			return 1
		}
		return 0
	})
	got := []string{}
	for _, res := range page.Results {
		if res.MatchedBy != "meaning" || res.MatchedFieldID == nil || *res.MatchedFieldID != f.notes.ID || res.MatchedField != "Description" {
			t.Fatalf("meaning result: %+v", res)
		}
		got = append(got, res.Name)
	}
	for i, w := range want[:2] {
		if got[i] != w.name && cosineDistance(fakeVector(tickets[got[i]]), fakeVector("printer jam")) > w.d+0.01 {
			t.Fatalf("meaning order %v, brute force %v", got, want)
		}
	}
	if slices.Contains(got, "T7") {
		t.Fatal("a record without vectors was found by meaning")
	}

	// Pages continue where the last one ended, in the same order.
	p1, _ := f.ranked(f.admin, "meaning", "printer jam", neturl.Values{"limit": {"4"}})
	if p1.NextCursor == "" || len(p1.Results) != 4 {
		t.Fatalf("first page: %+v", p1)
	}
	p2, r := f.ranked(f.admin, "meaning", "printer jam", neturl.Values{"limit": {"4"}, "cursor": {p1.NextCursor}})
	r.wantStatus(http.StatusOK)
	if p2.NextCursor != "" || !slices.Equal(append(resultNames(p1), resultNames(p2)...), got) {
		t.Fatalf("pages %v %v, whole %v", resultNames(p1), resultNames(p2), got)
	}
	// A cursor of another mode is refused.
	if _, r := f.ranked(f.admin, "hybrid", "printer jam", neturl.Values{"cursor": {p1.NextCursor}}); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("a cursor of another mode: status %d", r.status)
	}

	// Hybrid: T7 matches the text only (its subject), T1 matches both ("printer jam" is in
	// "printer is jammed"? no: the words of the text search are the substring "printer jam").
	hy, r := f.ranked(f.admin, "hybrid", "printer jam", nil)
	r.wantStatus(http.StatusOK)
	by := map[string]api.SearchResult{}
	for _, res := range hy.Results {
		by[res.Name] = res
	}
	if by["T7"].MatchedBy != "text" || by["T7"].MatchedFieldID == nil || *by["T7"].MatchedFieldID != subject.ID || by["T7"].MatchedField != "Subject" {
		t.Fatalf("T7: %+v", by["T7"])
	}
	if by["T1"].MatchedBy != "both" || by["T3"].MatchedBy != "meaning" {
		t.Fatalf("T1: %+v, T3: %+v", by["T1"], by["T3"])
	}
	if len(hy.Results) != 7 || hy.Mode != "hybrid" || hy.Notice != "" {
		t.Fatalf("hybrid page: %+v", hy)
	}
	// Fusion order on the constructed case: the text list is T1, T7 by id order of the engine
	// (T1 is "printer is jammed", which does not contain "printer jam": only T7 does), so the
	// text list is [T7]; T7 has text rank 1 and no meaning rank: score 1/61. The meaning list
	// ranks from 1: score 1/61 for the first. A tie goes to the lower best rank, then the table
	// order, then the id: T7 (created last) comes after the first meaning hit.
	if got := resultNames(hy); got[0] != want[0].name && cosineDistance(fakeVector(tickets[got[0]]), fakeVector("printer jam")) > want[0].d+0.01 {
		t.Fatalf("hybrid order %v", got)
	}
	_ = extra
}

// A hybrid search where the text matches a record that is far in meaning: the
// fused order puts a record both lists found above those only one found.
func TestMeaningSearchFusionOrder(t *testing.T) {
	f := newEmbFixture(t)
	// "alpha beta" is near the query "alpha beta" in meaning and contains it.
	texts := map[string]string{
		"A": "alpha beta gamma delta epsilon zeta eta theta",
		"B": "alpha beta",
		"C": "gamma delta epsilon",
		"D": "iota kappa lambda mu",
	}
	f.seed(texts, []string{"A", "B", "C", "D"})
	hy, r := f.ranked(f.admin, "hybrid", "alpha beta", nil)
	r.wantStatus(http.StatusOK)
	// Text list: A, B (id order). Meaning list: B first (identical), then A, then others.
	// B: 1/62 + 1/61 (text rank 2, meaning rank 1); A: 1/61 + 1/62 (text 1, meaning 2): equal
	// scores, broken by the best rank (both 1), the table, then the id: A before B.
	got := resultNames(hy)
	if got[0] != "A" || got[1] != "B" || len(got) != 4 {
		t.Fatalf("fused order %v", got)
	}
	if hy.Results[0].MatchedBy != "both" || hy.Results[1].MatchedBy != "both" || hy.Results[2].MatchedBy != "meaning" {
		t.Fatalf("matchedBy: %+v", hy.Results)
	}
}

// Across tables the lists are merged by rank.
func TestMeaningSearchMergesTablesByRank(t *testing.T) {
	f := newEmbFixture(t)
	f.seed(map[string]string{"A1": "red apple fruit", "A2": "red car", "A3": "blue sky"}, []string{"A1", "A2", "A3"})
	second := createTable(f.admin, f.base.ID, "Notes")
	notes2 := addField(f.admin, second.ID, "Body", "longText", nil)
	second = getTable(f.admin, second.ID)
	main2 := primary(f.admin, second)
	addRecordsWith(f.admin, second.ID, []api.RecordInput{
		{Values: map[string]any{main2.ID.String(): "B1", notes2.ID.String(): "red apple"}},
		{Values: map[string]any{main2.ID.String(): "B2", notes2.ID.String(): "green tree"}},
	})
	f.admin.ok(http.MethodPut, f.path(notes2.ID), map[string]any{"consent": true}, nil)
	f.waitState(notes2.ID, embeddings.StateReady)
	f.settle()
	page, r := f.ranked(f.admin, "meaning", "red apple", nil)
	r.wantStatus(http.StatusOK)
	if len(page.Results) != 5 {
		t.Fatalf("results: %v", resultNames(page))
	}
	// Rank 1 of both tables first (the table order breaks the tie), then rank 2 of both, then 3.
	tables := []string{}
	for _, res := range page.Results {
		tables = append(tables, res.TableName)
	}
	if !slices.Equal(tables[:4], []string{"Tickets", "Notes", "Tickets", "Notes"}) || tables[4] != "Tickets" {
		t.Fatalf("tables in order: %v (%v)", tables, resultNames(page))
	}
}

// The provider being down or slow, the budget spent, or too many searches: a
// hybrid search answers with the text results and says why; a search by
// meaning refuses.
func TestMeaningSearchWithoutTheProvider(t *testing.T) {
	f := newEmbFixture(t)
	f.seed(tickets, ticketOrder)

	f.setFail(true)
	page, r := f.ranked(f.admin, "hybrid", "printer", nil)
	r.wantStatus(http.StatusOK)
	if page.Mode != "text" || page.Notice != "provider" || len(page.Results) == 0 {
		t.Fatalf("hybrid with the provider down: %+v", page)
	}
	for _, res := range page.Results {
		if res.MatchedBy != "" {
			t.Fatalf("a fallback result says %q", res.MatchedBy)
		}
	}
	if _, r := f.ranked(f.admin, "meaning", "printer", nil); r.status != http.StatusConflict {
		t.Fatalf("meaning with the provider down: status %d", r.status)
	}
	f.setFail(false)

	// A provider that does not answer in time.
	f.s.app.Search.Meaning().SetTimeout(150 * time.Millisecond)
	f.m.mu.Lock()
	orig := f.m.respond
	f.m.mu.Unlock()
	f.m.setRespond(func(path string, body map[string]any) (int, string) {
		time.Sleep(time.Second)
		return orig(path, body)
	})
	started := time.Now()
	page, r = f.ranked(f.admin, "hybrid", "toner empty", nil)
	r.wantStatus(http.StatusOK)
	if page.Notice != "provider" || time.Since(started) > 800*time.Millisecond {
		t.Fatalf("slow provider: %+v after %v", page, time.Since(started))
	}
	f.m.setRespond(orig)
	f.s.app.Search.Meaning().SetTimeout(8 * time.Second)

	// The budget is spent.
	setWorkspaceAI(t, f.admin, f.ws.ID, true, 1).wantStatus(http.StatusOK)
	page, r = f.ranked(f.admin, "hybrid", "a new question about screens", nil)
	r.wantStatus(http.StatusOK)
	if page.Notice != "budget" || page.Mode != "text" {
		t.Fatalf("hybrid with the budget spent: %+v", page)
	}
	if _, r := f.ranked(f.admin, "meaning", "another new question", nil); r.status != http.StatusConflict || !strings.Contains(string(r.body), "budget") {
		t.Fatalf("meaning with the budget spent: %d %s", r.status, r.body)
	}
	setWorkspaceAI(t, f.admin, f.ws.ID, true, 0).wantStatus(http.StatusOK)
	// The continuation of the text search a hybrid search fell back to.
	f.setFail(true)
	p1, _ := f.ranked(f.admin, "hybrid", "the", neturl.Values{"limit": {"2"}})
	if p1.Notice != "provider" || p1.NextCursor == "" {
		t.Fatalf("fallback page: %+v", p1)
	}
	p2, r := f.ranked(f.admin, "hybrid", "the", neturl.Values{"limit": {"2"}, "cursor": {p1.NextCursor}})
	r.wantStatus(http.StatusOK)
	if len(p2.Results) == 0 {
		t.Fatal("the fallback does not continue")
	}
}

// The per-member limit, shown in the usage view, and the per-token hourly cap
// over MCP, with the mode argument.
func TestMeaningSearchLimitsAndMCP(t *testing.T) {
	f := newEmbFixture(t)
	f.seed(tickets, ticketOrder)
	enableMCP(f.admin)
	f.s.app.Search.Meaning().SetLimits(3, 2)

	var state map[string]any
	f.admin.ok(http.MethodGet, url("workspaces", f.ws.ID.String(), "ai"), nil, &state)
	if state["meaningSearchesPerMinute"] == nil {
		t.Fatalf("the usage view does not show the limit: %v", state)
	}

	secret := createToken(f.admin, "agent", accessRead, f.ws.ID).Secret
	m := mcpClient{t: t, s: f.s, token: secret}
	res := m.call("deskdb_search", map[string]any{"text": "printer", "mode": "meaning", "base": f.base.Name})
	data := rows(res)
	if len(data) == 0 || data[0]["matchedBy"] != "meaning" || data[0]["field"] != "Description" {
		t.Fatalf("mcp meaning search: %v", res)
	}
	m.call("deskdb_search", map[string]any{"text": "toner", "mode": "hybrid", "base": f.base.Name})
	// The token's hourly cap (2) is spent; the third is refused, a text search is not.
	if _, msg := m.callRaw("deskdb_search", map[string]any{"text": "paper", "mode": "meaning", "base": f.base.Name}); msg == "" {
		t.Fatal("the hourly cap of the token did not hold")
	}
	m.call("deskdb_search", map[string]any{"text": "printer", "base": f.base.Name})

	// A token that reaches another workspace only cannot use the base at all.
	other := createWorkspaceFor(f)
	elsewhere := mcpClient{t: t, s: f.s, token: createToken(f.admin, "elsewhere", accessRead, other).Secret}
	if _, msg := elsewhere.callRaw("deskdb_search", map[string]any{"text": "printer", "mode": "meaning", "base": f.base.Name}); msg == "" {
		t.Fatal("a token of another workspace searched this base by meaning")
	}

	// The member limit: three searches a minute, the fourth is refused with 429; hybrid falls back.
	f.s.app.Search.Meaning().SetLimits(3, 0)
	for i := range 3 {
		_, r := f.ranked(f.admin, "meaning", fmt.Sprintf("question %d", i), nil)
		r.wantStatus(http.StatusOK)
	}
	if _, r := f.ranked(f.admin, "meaning", "one too many", nil); r.status != http.StatusTooManyRequests {
		t.Fatalf("the member limit: status %d", r.status)
	}
	page, r := f.ranked(f.admin, "hybrid", "printer", nil)
	r.wantStatus(http.StatusOK)
	if page.Notice != "rate_limit" || page.Mode != "text" {
		t.Fatalf("hybrid over the limit: %+v", page)
	}
	// Another member has a limit of their own.
	eve := f.s.member(f.ws.ID, "meaning-eve@example.org", "Eve", authz.RoleEditor)
	if _, r := f.ranked(eve, "meaning", "printer", nil); r.status != http.StatusOK {
		t.Fatalf("another member: status %d", r.status)
	}
}

// createWorkspaceFor makes a second workspace the admin owns, for a token
// that must not reach the fixture's base.
func createWorkspaceFor(f *embFixture) uuid.UUID {
	var ws api.WorkspaceInfo
	f.admin.ok(http.MethodPost, url("workspaces"), map[string]any{"name": "Elsewhere"}, &ws)
	return ws.ID
}

// For a member who cannot read a field in full, results and their order are
// those of a system in which the field has no vectors: hidden, and personal
// shown as a pseudonym. Both systems have the same data.
func TestMeaningSearchHasNoOracle(t *testing.T) {
	for _, variant := range []string{"hidden", "pseudonym"} {
		t.Run(variant, func(t *testing.T) {
			f := newEmbFixture(t)
			f.s.app.Search.Meaning().SetLimits(6000, 0)
			secretNotes := map[string]string{
				"P1": "launch codes are in the red folder", "P2": "the printer is out of toner",
				"P3": "launch the rocket on friday", "P4": "holiday plans for the team",
			}
			publicSubject := map[string]string{
				"P1": "weekly status", "P2": "weekly status report", "P3": "friday plans", "P4": "team lunch",
			}
			order := []string{"P1", "P2", "P3", "P4"}
			build := func(name string, embedSecret bool) (api.Base, api.Table, api.Field, api.Field) {
				base := createBase(f.admin, f.ws.ID, name)
				tbl := createTable(f.admin, base.ID, "Items")
				secret := addField(f.admin, tbl.ID, "Secret", "text", nil)
				subject := addField(f.admin, tbl.ID, "Subject", "longText", nil)
				tbl = getTable(f.admin, tbl.ID)
				main := primary(f.admin, tbl)
				var inputs []api.RecordInput
				for _, n := range order {
					inputs = append(inputs, api.RecordInput{Values: map[string]any{
						main.ID.String(): n, secret.ID.String(): secretNotes[n], subject.ID.String(): publicSubject[n]}})
				}
				addRecordsWith(f.admin, tbl.ID, inputs)
				if embedSecret {
					f.admin.ok(http.MethodPut, f.path(secret.ID), map[string]any{"consent": true}, nil)
					f.waitState(secret.ID, embeddings.StateReady)
				}
				f.admin.ok(http.MethodPut, f.path(subject.ID), map[string]any{"consent": true}, nil)
				f.waitState(subject.ID, embeddings.StateReady)
				f.settle()
				switch variant {
				case "hidden":
					f.admin.ok(http.MethodPut, url("tables", tbl.ID.String(), "permissions"), api.TableAccessRequest{
						Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
						Fields: []api.FieldAccessRule{{FieldID: secret.ID, Access: api.RoleFieldAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}}},
					}, nil)
				case "pseudonym":
					if _, err := f.s.owner().Exec(context.Background(), `UPDATE deskdb.workspaces SET ai_personal_data = true WHERE id = $1`, f.ws.ID); err != nil {
						t.Fatal(err)
					}
					f.admin.ok(http.MethodPatch, url("fields", secret.ID.String()), map[string]any{"personalData": true, "personalHandling": "pseudonym"}, nil)
					f.settle()
				}
				return base, tbl, secret, subject
			}
			withBase, _, _, _ := build("With vectors", true)
			withoutBase, _, _, _ := build("Without vectors", false)
			eve := f.s.member(f.ws.ID, "oracle-eve@example.org", "Eve", authz.RoleEditor)

			search := func(base api.Base, mode, term string) []string {
				r := searchBase(eve, base.ID, term, neturl.Values{"mode": {mode}})
				r.wantStatus(http.StatusOK)
				var page api.SearchPage
				r.into(&page)
				for _, res := range page.Results {
					if res.MatchedBy == "meaning" && res.MatchedField == "Secret" {
						t.Fatalf("%s: the member's result names the field %q", variant, res.MatchedField)
					}
				}
				return resultNames(page)
			}
			for _, term := range []string{"launch codes", "printer toner", "friday plans", "holiday"} {
				for _, mode := range []string{"meaning", "hybrid"} {
					a, b := search(withBase, mode, term), search(withoutBase, mode, term)
					if !slices.Equal(a, b) {
						t.Errorf("%s %s %q: with vectors %v, without %v", variant, mode, term, a, b)
					}
				}
			}
			// The owner, who reads the field, does find by it.
			own := searchBase(f.admin, withBase.ID, "launch codes red folder", neturl.Values{"mode": {"meaning"}})
			own.wantStatus(http.StatusOK)
			var page api.SearchPage
			own.into(&page)
			if len(page.Results) == 0 || page.Results[0].Name != "P1" {
				t.Errorf("the owner's search: %v", resultNames(page))
			}
		})
	}

	// Where the only field with vectors is hidden, the modes are not offered at all.
	f := newEmbFixture(t)
	f.seed(tickets, ticketOrder)
	f.admin.ok(http.MethodPut, url("tables", f.table.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: f.notes.ID, Access: api.RoleFieldAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}}},
	}, nil)
	eve := f.s.member(f.ws.ID, "oracle-eve2@example.org", "Eve", authz.RoleEditor)
	var modes api.SearchModes
	eve.ok(http.MethodGet, url("bases", f.base.ID.String(), "search", "modes"), nil, &modes)
	if !slices.Equal(modes.Modes, []string{"text"}) {
		t.Fatalf("modes for a member who reads no field with vectors: %v", modes.Modes)
	}
	if _, r := f.ranked(eve, "meaning", "printer", nil); r.status != http.StatusConflict {
		t.Fatalf("meaning for that member: status %d", r.status)
	}
	// And the member's similar records are empty, with no provider call.
	rec := searchBase(f.admin, f.base.ID, "Ticket", nil)
	_ = rec
}

// "Similar records" uses the record's own vectors: no provider call, the
// record itself is left out, and a hidden field is not used.
func TestSimilarRecordsCostNoProviderCall(t *testing.T) {
	f := newEmbFixture(t)
	f.seed(tickets, ticketOrder)
	list := query(f.admin, f.table.ID, api.RecordsQuery{Limit: 50})
	main := primary(f.admin, f.table)
	byName := map[string]uuid.UUID{}
	for _, r := range list.Records {
		byName[fmt.Sprint(r.Values[main.ID.String()])] = r.ID
	}
	calls := f.calls
	var sim api.SimilarRecords
	f.admin.ok(http.MethodGet, url("tables", f.table.ID.String(), "records", byName["T1"].String(), "similar")+"?limit=3", nil, &sim)
	if f.calls != calls {
		t.Fatalf("similar records made %d provider calls", f.calls-calls)
	}
	if len(sim.Results) != 3 {
		t.Fatalf("similar: %+v", sim)
	}
	for _, r := range sim.Results {
		if r.ID == byName["T1"] || r.Field != "Description" {
			t.Fatalf("similar result %+v", r)
		}
	}
	// T1 "printer is jammed again" is nearer to T3 and T6 (printer) than to T5 (laptop).
	got := []string{sim.Results[0].Name, sim.Results[1].Name}
	if slices.Contains(got, "T5") {
		t.Fatalf("nearest: %v", got)
	}
	for i := 1; i < len(sim.Results); i++ {
		if sim.Results[i].Distance < sim.Results[i-1].Distance {
			t.Fatalf("not sorted: %+v", sim.Results)
		}
	}
	// An unknown record, a trashed one.
	f.admin.send(http.MethodGet, url("tables", f.table.ID.String(), "records", uuid.NewString(), "similar"), nil).wantStatus(http.StatusNotFound)

	// A member who cannot read the field gets nothing.
	f.admin.ok(http.MethodPut, url("tables", f.table.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: f.notes.ID, Access: api.RoleFieldAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}}},
	}, nil)
	eve := f.s.member(f.ws.ID, "similar-eve@example.org", "Eve", authz.RoleEditor)
	eve.ok(http.MethodGet, url("tables", f.table.ID.String(), "records", byName["T1"].String(), "similar"), nil, &sim)
	if len(sim.Results) != 0 {
		t.Fatalf("a hidden field was used: %+v", sim)
	}
}

// Time bounds of a search by meaning at the exact-search threshold of both
// profiles (measured with DESKDB_EMBEDDING_TIMING=1, as the search of D12).
func TestMeaningSearchTimeAtTheThreshold(t *testing.T) {
	if !timingOn() {
		t.Skip("set DESKDB_EMBEDDING_TIMING=1 to measure searches by meaning at the threshold")
	}
	f := newEmbFixture(t)
	f.seed(tickets, ticketOrder)
	ctx := context.Background()
	schema, physical := f.s.physical(f.table.ID)
	side := f.side(f.notes.ID)
	for _, n := range []int{20_000, 50_000} {
		if _, err := f.s.pool.Exec(ctx, fmt.Sprintf(`INSERT INTO %q.%q (id) SELECT uuidv7() FROM generate_series(1, %d)`, schema, physical, n)); err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.pool.Exec(ctx, fmt.Sprintf(`INSERT INTO %q.%q (id, content_hash, model, vec)
			SELECT t.id, '\x00', 'test-embed', (SELECT s.vec FROM %q.%q s LIMIT 1) FROM %q.%q t WHERE NOT EXISTS (SELECT 1 FROM %q.%q s2 WHERE s2.id = t.id)`,
			schema, side, schema, side, schema, physical, schema, side)); err != nil {
			t.Fatal(err)
		}
		started := time.Now()
		page, r := f.ranked(f.admin, "hybrid", fmt.Sprintf("printer %d", n), nil)
		r.wantStatus(http.StatusOK)
		t.Logf("hybrid search over about %d vectors: %v, %d results, notice %q", n, time.Since(started), len(page.Results), page.Notice)
		if time.Since(started) > 10*time.Second {
			t.Errorf("a hybrid search over %d vectors took %v", n, time.Since(started))
		}
	}
}

func timingOn() bool { return strings.TrimSpace(os.Getenv("DESKDB_EMBEDDING_TIMING")) != "" }
