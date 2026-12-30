package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/pages"
)

// The data of a page's blocks (M8-P02). Most of these tests are attacks: a
// page is written by somebody who sees more than the person who opens it, and
// the person who opens it chooses the values of its variables.

// readProps is a block of the tests that reads in every way a block can.
type readProps struct {
	TableID  uuid.UUID   `json:"tableId" ref:"table"`
	FieldIDs []uuid.UUID `json:"fieldIds,omitempty" ref:"field" of:"tableId"`
	Filter   *api.Filter `json:"filter,omitempty" of:"tableId"`
	Sort     []api.Sort  `json:"sort,omitempty" of:"tableId"`
	Limit    int         `json:"limit,omitempty"`
	Sum      *uuid.UUID  `json:"sum,omitempty" ref:"field" of:"tableId"`
	Distinct *uuid.UUID  `json:"distinct,omitempty" ref:"field" of:"tableId"`
	GroupBy  *uuid.UUID  `json:"groupBy,omitempty" ref:"field" of:"tableId"`
	Record   string      `json:"record,omitempty" ref:"variable"`
}

type readData struct {
	TableID uuid.UUID              `json:"tableId"`
	List    *pages.List            `json:"list,omitempty"`
	Total   *int64                 `json:"total,omitempty"`
	Record  *api.Record            `json:"record,omitempty"`
	Numbers *pages.AggregateResult `json:"numbers,omitempty"`
}

// blockHook runs in the block zz_hook, before it reads anything.
var blockHook atomic.Pointer[func(context.Context)]

func onBlock(t *testing.T, fn func(context.Context)) {
	blockHook.Store(&fn)
	t.Cleanup(func() { blockHook.Store(nil) })
}

func init() {
	pages.Define(pages.Def[readProps]{Name: "zz_read", Summary: "A block of the tests.",
		Data: func(ctx context.Context, r pages.DataRequest, p readProps) (any, error) {
			t, err := r.Table(ctx, p.TableID)
			if err != nil {
				return nil, err
			}
			out := readData{TableID: t.ID()}
			query := pages.ListQuery{Fields: p.FieldIDs, Filter: p.Filter, Sort: p.Sort, Limit: p.Limit, Cursor: r.Cursor}
			var metric *pages.AggregateMetric
			switch {
			case p.Sum != nil:
				metric = &pages.AggregateMetric{Operator: "sum", FieldID: *p.Sum}
			case p.Distinct != nil:
				metric = &pages.AggregateMetric{Operator: "distinct", FieldID: *p.Distinct}
			}
			if metric != nil || p.GroupBy != nil {
				spec := pages.AggregateSpec{Filter: p.Filter}
				if metric != nil {
					spec.Metrics = []pages.AggregateMetric{*metric}
				}
				if p.GroupBy != nil {
					spec.GroupFields = []uuid.UUID{*p.GroupBy}
				}
				numbers, err := t.Aggregate(ctx, nil, spec)
				out.Numbers = &numbers
				return out, err
			}
			if p.Record != "" {
				if id, ok := r.RecordID(p.Record); ok {
					record, err := t.Record(ctx, id, p.FieldIDs)
					out.Record = &record
					return out, err
				}
				return out, nil
			}
			if out.List, err = t.Page(ctx, query); err != nil {
				return nil, err
			}
			total, _, ok, err := t.Count(ctx, query)
			if ok {
				out.Total = &total
			}
			if errors.Is(err, pages.ErrNotAvailable) {
				err = nil // the list says it with filterIncomplete
			}
			return out, err
		}})
	pages.Define(pages.Def[struct{}]{Name: "zz_hook", Summary: "A block of the tests.",
		Data: func(ctx context.Context, _ pages.DataRequest, _ struct{}) (any, error) {
			if fn := blockHook.Load(); fn != nil {
				(*fn)(ctx)
			}
			return map[string]any{"code": "sly", "dropped": "sly", "hooked": true}, nil
		}})

	roleCases = append(roleCases, roleCase{"readPageData", authz.ActionPageRead, func(f *roleFixture, c *client) response {
		for _, p := range listPages(f.ada, f.base.ID) {
			if p.Icon == "data" {
				return c.send(http.MethodPost, pagePath(p.ID)+"/data", api.PageDataRequest{})
			}
		}
		var p pages.Page
		f.ada.ok(http.MethodPost, url("bases", f.base.ID.String(), "pages"), pages.CreateInput{Name: f.name("Data"), Icon: "data"}, &p)
		return c.send(http.MethodPost, pagePath(p.ID)+"/data", api.PageDataRequest{})
	}})
	auditReadOnly = append(auditReadOnly, "readPageData")
}

// blockAnswer is the answer of any block of these tests.
type blockAnswer struct {
	OK      bool
	Code    string
	Message string
	Dropped []pages.Dropped
	// the view block
	pages.List
	TableID        uuid.UUID
	Name, Kind     string
	PersonalNotice bool
	// zz_read
	Listed  *pages.List `json:"list"`
	Total   *int64      `json:"total"`
	Record  *api.Record
	Numbers *struct {
		Groups []struct {
			Values      []any
			Count       int64
			Metrics     []any
			CountHidden bool
		}
	}
}

type pageAnswer struct {
	Blocks           map[string]json.RawMessage
	IgnoredVariables []string
	body             []byte
}

func (a pageAnswer) block(t *testing.T, id string) blockAnswer {
	t.Helper()
	raw, ok := a.Blocks[id]
	if !ok {
		t.Fatalf("no answer for block %s: %s", id, a.body)
	}
	var out blockAnswer
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("block %s: %v: %s", id, err, raw)
	}
	return out
}

// good is block for one that has to have data.
func (a pageAnswer) good(t *testing.T, id string) blockAnswer {
	t.Helper()
	out := a.block(t, id)
	if !out.OK {
		t.Fatalf("block %s has no data: %s", id, a.Blocks[id])
	}
	return out
}

func pageData(c *client, pageID uuid.UUID, variables map[string]any, blocks ...string) pageAnswer {
	c.t.Helper()
	body := map[string]any{"variables": variables}
	if variables == nil {
		delete(body, "variables")
	}
	if len(blocks) > 0 {
		body["blocks"] = blocks
	}
	r := c.send(http.MethodPost, pagePath(pageID)+"/data", body)
	r.wantStatus(http.StatusOK)
	out := pageAnswer{body: r.body}
	r.into(&out)
	return out
}

func readBlock(id string, y int, p readProps) pages.Block { return pageBlock(id, "zz_read", y, p) }

func viewBlock(id string, y int, v api.View, filter *api.Filter) pages.Block {
	return pageBlock(id, "view", y, map[string]any{"tableId": v.TableID, "viewId": v.ID, "filter": filter})
}

func createPageWith(c *client, baseID uuid.UUID, variables []pages.Variable, blocks ...pages.Block) pages.Page {
	c.t.Helper()
	var p pages.Page
	c.ok(http.MethodPost, url("bases", baseID.String(), "pages"), pages.CreateInput{Name: "Page", Document: &pages.Document{
		Version: 1, Variables: variables, Blocks: blocks}}, &p)
	return p
}

func fieldIs(f api.Field, op string, value any) *api.Filter {
	return &api.Filter{Operator: op, FieldID: &f.ID, Value: value}
}

func pageVar(name string) map[string]any { return map[string]any{"var": name} }

func allOf(filters ...*api.Filter) *api.Filter {
	out := &api.Filter{Operator: "and"}
	for _, f := range filters {
		out.Args = append(out.Args, *f)
	}
	return out
}

// Whatever a page asks for, a member gets what they see, and nothing in the
// answer says that there is more.
func TestPageDataNeverShowsWhatIsHidden(t *testing.T) {
	h := newHRBase(t)
	view := h.sharedView(t)
	secretView := createView(h.ada, h.secret.ID, "Codes")
	wellPaid := fieldIs(h.salary, "gt", 1000000) // true for nobody
	everything := []uuid.UUID{h.name.ID, h.salary.ID, h.bonus.ID, h.vault.ID, h.vaultCode.ID, h.email.ID}
	page := createPageWith(h.ada, h.base.ID, []pages.Variable{{Name: "pay", Type: pages.VarNumber, Default: json.RawMessage("987654")},
		{Name: "code", Type: pages.VarRecord, TableID: &h.secret.ID}},
		viewBlock("view", 0, view, wellPaid),
		readBlock("list", 1, readProps{TableID: h.people.ID, FieldIDs: everything, Filter: wellPaid, Sort: []api.Sort{{FieldID: h.salary.ID, Direction: "desc"}}}),
		readBlock("guess", 2, readProps{TableID: h.people.ID, FieldIDs: everything, Filter: fieldIs(h.salary, "neq", pageVar("pay"))}),
		readBlock("sum", 3, readProps{TableID: h.people.ID, Sum: &h.salary.ID}),
		readBlock("sumOfFormula", 4, readProps{TableID: h.people.ID, Sum: &h.bonus.ID}),
		readBlock("sumOfRollup", 5, readProps{TableID: h.teams.ID, Sum: &h.payroll.ID}),
		readBlock("groups", 6, readProps{TableID: h.people.ID, GroupBy: &h.salary.ID}),
		readBlock("teams", 7, readProps{TableID: h.teams.ID, FieldIDs: []uuid.UUID{h.payroll.ID, h.members.ID}}),
		readBlock("vault", 8, readProps{TableID: h.secret.ID}),
		viewBlock("vaultView", 9, secretView, nil),
		readBlock("vaultRecord", 10, readProps{TableID: h.secret.ID, Record: "code"}),
		readBlock("onlyHidden", 11, readProps{TableID: h.people.ID, FieldIDs: []uuid.UUID{h.salary.ID}}),
	)
	vault := query(h.ada, h.secret.ID, api.RecordsQuery{}).Records[0]

	for role, c := range h.restricted() {
		t.Run(string(role), func(t *testing.T) {
			got := pageData(c, page.ID, map[string]any{"code": vault.ID})
			h.noSecret(t, "the page data", got.body)
			if strings.Contains(string(got.body), vault.ID.String()) || strings.Contains(string(got.body), "dropped") || strings.Contains(string(got.body), "message") {
				t.Errorf("the answer tells more than it should: %s", got.body)
			}
			// A condition and an order on a hidden field count for nothing: the
			// one person is there, and whether they match cannot be guessed.
			if v := got.good(t, "view"); len(v.Records) != 1 || !v.FilterIncomplete || v.TableID != h.people.ID || slices.Contains(v.FieldIDs, h.salary.ID) {
				t.Errorf("the view: %s", got.Blocks["view"])
			}
			for _, id := range []string{"list", "guess"} {
				if b := got.good(t, id); b.Listed == nil || b.Total != nil || len(b.Listed.Records) != 1 || !b.Listed.FilterIncomplete || !slices.Equal(b.Listed.FieldIDs, []uuid.UUID{h.name.ID, h.email.ID}) {
					t.Errorf("%s: %s", id, got.Blocks[id])
				}
			}
			for _, id := range []string{"sum", "sumOfFormula", "sumOfRollup", "groups", "vault", "vaultView", "vaultRecord"} {
				if string(got.Blocks[id]) != `{"code":"not_available","ok":false}` {
					t.Errorf("%s: %s", id, got.Blocks[id])
				}
			}
			// Naming only hidden fields does not fall back to all of them.
			if b := got.good(t, "onlyHidden"); len(b.Listed.Records) != 1 || len(b.Listed.Records[0].Values) != 0 {
				t.Errorf("only a hidden field: %s", got.Blocks["onlyHidden"])
			}
			if !slices.Equal(got.IgnoredVariables, []string{"code"}) {
				t.Errorf("ignored %v", got.IgnoredVariables)
			}
		})
	}

	// The same page for the people who see everything.
	for _, c := range []*client{h.ada, h.roles[authz.RoleAdmin]} {
		got := pageData(c, page.ID, map[string]any{"code": vault.ID})
		if v := got.good(t, "view"); len(v.Records) != 0 {
			t.Errorf("the condition of the block does not count: %s", got.Blocks["view"])
		}
		if b := got.good(t, "guess"); len(b.Listed.Records) != 0 {
			t.Errorf("the variable does not count: %s", got.Blocks["guess"])
		}
		if b := got.good(t, "sum"); fmt.Sprint(b.Numbers.Groups[0].Metrics) != "[987654]" {
			t.Errorf("the sum: %s", got.Blocks["sum"])
		}
		if b := got.good(t, "vaultRecord"); b.Record == nil || b.Record.ID != vault.ID || got.IgnoredVariables != nil {
			t.Errorf("the record: %s", got.body)
		}
	}
}

// A hidden table and one that does not exist answer the same, and the hidden
// one is not even touched: with its metadata locked by a change, a member's
// answer does not wait for it.
func TestAHiddenTableAnswersLikeAMissingOne(t *testing.T) {
	h := newHRBase(t)
	gone := createTable(h.ada, h.base.ID, "Gone")
	page := createPageWith(h.ada, h.base.ID, nil,
		readBlock("hidden", 0, readProps{TableID: h.secret.ID}), readBlock("missing", 1, readProps{TableID: gone.ID}))
	h.ada.ok(http.MethodDelete, url("tables", gone.ID.String()), nil, nil)
	viewer := h.roles[authz.RoleViewer]

	time50 := func(block string) time.Duration {
		var took []time.Duration
		for range 41 {
			started := time.Now()
			got := pageData(viewer, page.ID, nil, block)
			took = append(took, time.Since(started))
			if string(got.Blocks[block]) != `{"code":"not_available","ok":false}` {
				t.Fatalf("%s: %s", block, got.body)
			}
		}
		slices.Sort(took)
		return took[len(took)/2]
	}
	hidden, missing := time50("hidden"), time50("missing")
	t.Logf("median: hidden %s, missing %s", hidden, missing)
	if diff := (hidden - missing).Abs(); diff > max(hidden, missing)/2 && diff > 5*time.Millisecond {
		t.Errorf("a hidden table takes %s and a missing one %s", hidden, missing)
	}

	tx, err := h.s.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM deskdb.tables WHERE id = $1 FOR UPDATE`, h.secret.ID); err != nil {
		t.Fatal(err)
	}
	h.s.app.PageData.SetLimits(pages.DataLimits{Concurrency: 1, Total: 3 * time.Second, Block: time.Second})
	if got := pageData(viewer, page.ID, nil, "hidden").block(t, "hidden"); got.Code != "not_available" {
		t.Fatalf("while the hidden table is locked: %+v", got)
	}
	if got := pageData(h.ada, page.ID, nil, "hidden").block(t, "hidden"); got.Code != "timeout" {
		t.Fatalf("the lock does not hold: %+v", got)
	}
}

// The values of variables come from the address of the page, so anybody can
// send anything.
func TestPageVariablesAreChecked(t *testing.T) {
	f := newPageFixture(t)
	stage := addField(f.ada, f.tasks.ID, "State", "singleSelect", map[string]any{"options": []map[string]any{{"name": "Open"}, {"name": "Done"}}})
	var options struct{ Options []struct{ ID string } }
	if err := json.Unmarshal(toJSON(stage.Options), &options); err != nil {
		t.Fatal(err)
	}
	open, done := options.Options[0].ID, options.Options[1].ID
	owner := addField(f.ada, f.tasks.ID, "Owner", "collaborator", nil)
	created := tableField(t, getTable(f.ada, f.tasks.ID), "Created")
	bob := f.s.member(f.ws.ID, "bob@example.org", "Bob", authz.RoleViewer)
	bobID, adaID := userID(f.s, "bob@example.org"), f.ada.session().User.ID
	tasks := addRecordsWith(f.ada, f.tasks.ID, []api.RecordInput{
		{Values: map[string]any{f.title.ID.String(): "one", f.count.ID.String(): 1, stage.ID.String(): open, owner.ID.String(): bobID}},
		{Values: map[string]any{f.title.ID.String(): "two", f.count.ID.String(): 2, stage.ID.String(): done, owner.ID.String(): adaID}},
		{Values: map[string]any{f.title.ID.String(): "three", f.count.ID.String(): 3}},
	})
	logged := addRecords(f.ada, f.log, "entry")[0]

	// Another workspace with a record of its own.
	eve := f.s.stranger("eve@example.org", "Eve")
	var other api.WorkspaceInfo
	eve.ok(http.MethodPost, url("workspaces"), map[string]any{"name": "Elsewhere"}, &other)
	theirs := createTable(eve, createBase(eve, other.ID, "Theirs").ID, "Things")
	foreign := addRecords(eve, theirs, "secret thing")[0]

	list := func(id string, y int, filter *api.Filter) pages.Block {
		return readBlock(id, y, readProps{TableID: f.tasks.ID, FieldIDs: []uuid.UUID{f.title.ID}, Filter: filter})
	}
	page := createPageWith(f.ada, f.base.ID, []pages.Variable{
		{Name: "stage", Type: pages.VarSelect, TableID: &f.tasks.ID, FieldID: &stage.ID, Default: toJSON(open)},
		{Name: "task", Type: pages.VarRecord, TableID: &f.tasks.ID}, {Name: "least", Type: pages.VarNumber}, {Name: "word", Type: pages.VarText},
	},
		list("stage", 0, fieldIs(stage, "eq", pageVar("stage"))),
		list("mine", 1, fieldIs(owner, "eq", pageVar("me"))),
		readBlock("task", 2, readProps{TableID: f.tasks.ID, FieldIDs: []uuid.UUID{f.title.ID}, Record: "task"}),
		list("least", 3, fieldIs(f.count, "gte", pageVar("least"))),
		list("today", 4, fieldIs(created, "eq", pageVar("today"))),
		list("later", 5, fieldIs(created, "gt", pageVar("now"))),
		list("word", 6, fieldIs(f.title, "contains", pageVar("word"))),
	)
	titles := func(a pageAnswer, id string) string {
		t.Helper()
		var out []string
		for _, r := range a.good(t, id).Listed.Records {
			out = append(out, fmt.Sprint(r.Values[f.title.ID.String()]))
		}
		return strings.Join(out, " ")
	}
	all := "one two three"

	got := pageData(bob, page.ID, nil)
	for id, want := range map[string]string{"stage": "one", "mine": "one", "least": all, "today": all, "later": "", "word": all} {
		if have := titles(got, id); have != want {
			t.Errorf("without values, %s shows %q, want %q", id, have, want)
		}
	}
	if b := got.good(t, "task"); b.Record != nil || got.IgnoredVariables != nil {
		t.Errorf("no task is chosen: %s", got.body)
	}
	if have := titles(pageData(bob, page.ID, map[string]any{"stage": nil}), "stage"); have != all {
		t.Errorf("null does not unset a default: %q", have)
	}
	if have := titles(pageData(bob, page.ID, map[string]any{"stage": []string{done, open}}), "stage"); have != "one two" {
		t.Errorf("two options: %q", have)
	}
	got = pageData(bob, page.ID, map[string]any{"task": tasks[1].ID, "least": json.Number("2")})
	if b := got.good(t, "task"); b.Record == nil || b.Record.Values[f.title.ID.String()] != "two" || titles(got, "least") != "two three" {
		t.Errorf("good values: %s", got.body)
	}

	// The built-in variables are the server's.
	got = pageData(bob, page.ID, map[string]any{"me": adaID, "today": "2001-01-01", "now": "2001-01-01T00:00:00Z", "nobody": 1})
	if titles(got, "mine") != "one" || titles(got, "today") != all || titles(got, "later") != "" {
		t.Errorf("a value given replaces a built-in one: %s", got.body)
	}

	// A value that does not fit, or that nobody could have chosen, is none.
	for name, values := range map[string][]any{
		"task":  {foreign.ID, logged.ID, uuid.New(), theirs.ID, "x", 1, []any{tasks[0].ID}, map[string]any{"var": "me"}, "' OR 1=1 --"},
		"stage": {"gone", open + "x", []string{open, "gone"}, 7, map[string]any{"$ne": ""}},
		"least": {"2", true, []int{1}, map[string]any{"var": "least"}},
		"word":  {5, "a\x00b", strings.Repeat("x", 5000), []string{"one"}},
	} {
		for _, value := range values {
			got := pageData(bob, page.ID, map[string]any{name: value})
			if !slices.Equal(got.IgnoredVariables, []string{name}) {
				t.Errorf("%s = %.60v is not refused: %.300s", name, value, got.body)
			}
			if strings.Contains(string(got.body), "secret thing") {
				t.Errorf("%s = %v reads another workspace: %s", name, value, got.body)
			}
			if name == "task" {
				if b := got.good(t, "task"); b.Record != nil {
					t.Errorf("task = %v shows %s", value, got.Blocks["task"])
				}
			} else if have := titles(got, name); have != all {
				t.Errorf("%s = %.60v shows %q", name, value, have)
			}
		}
	}
	// Quotes and wildcards in a text are only text.
	for _, word := range []string{"%", "_", `\`, `'; DROP TABLE x; --`} {
		if have := titles(pageData(bob, page.ID, map[string]any{"word": word}), "word"); have != "" {
			t.Errorf("the word %s finds %q", word, have)
		}
	}
}

// The page is somebody else's draft, or in another workspace: not found.
func TestPageDataNeedsThePage(t *testing.T) {
	f := newPageFixture(t)
	bob := f.s.member(f.ws.ID, "bob@example.org", "Bob", authz.RoleEditor)
	eve := f.s.stranger("eve@example.org", "Eve")
	p := createPageWith(f.ada, f.base.ID, nil, heading("b1", 0, "Hi"), readBlock("b2", 1, readProps{TableID: f.tasks.ID}))
	path := pagePath(p.ID) + "/data"
	f.s.browser().send(http.MethodPost, path, map[string]any{}).wantStatus(http.StatusUnauthorized)
	eve.send(http.MethodPost, path, map[string]any{}).wantStatus(http.StatusNotFound)

	// Only blocks with data answer, and ids the page does not have say nothing.
	got := pageData(bob, p.ID, nil)
	if len(got.Blocks) != 1 || !got.block(t, "b2").OK {
		t.Fatalf("all blocks: %s", got.body)
	}
	if got = pageData(bob, p.ID, nil, "b1", "b9", "b2", "b2"); len(got.Blocks) != 1 {
		t.Fatalf("chosen blocks: %s", got.body)
	}
	f.ada.ok(http.MethodPatch, pagePath(p.ID), map[string]any{"access": "draft"}, nil)
	bob.send(http.MethodPost, path, map[string]any{}).wantStatus(http.StatusNotFound)
	pageData(f.ada, p.ID, nil)
	f.ada.ok(http.MethodDelete, pagePath(p.ID), nil, nil)
	f.ada.send(http.MethodPost, path, map[string]any{}).wantStatus(http.StatusNotFound)
}

func TestPageDataReducesPersonalDataPerViewer(t *testing.T) {
	h := newReducedBase(t)
	view := createView(h.ada, h.people.ID, "By e-mail")
	h.ada.ok(http.MethodPatch, urlPathView(view.ID.String()), map[string]any{"config": map[string]any{
		"filter": fieldIs(h.email, "eq", "ada@example.org"),
	}}, nil)
	fields := []uuid.UUID{h.name.ID, h.email.ID, h.phone.ID, h.salary.ID}
	page := createPageWith(h.ada, h.base.ID, []pages.Variable{{Name: "mail", Type: pages.VarText}},
		viewBlock("view", 0, view, nil),
		readBlock("list", 1, readProps{TableID: h.people.ID, FieldIDs: fields}),
		readBlock("guess", 2, readProps{TableID: h.people.ID, FieldIDs: fields, Filter: fieldIs(h.email, "eq", pageVar("mail"))}),
		readBlock("sum", 3, readProps{TableID: h.people.ID, Sum: &h.salary.ID}),
		readBlock("distinct", 4, readProps{TableID: h.people.ID, Distinct: &h.email.ID}),
		readBlock("distinctMasked", 5, readProps{TableID: h.people.ID, Distinct: &h.phone.ID}),
		readBlock("byCode", 6, readProps{TableID: h.people.ID, GroupBy: &h.email.ID}),
		readBlock("byMask", 7, readProps{TableID: h.people.ID, GroupBy: &h.phone.ID}),
	)
	weak := h.s.withToken(createGrantToken(h.ada, "weak", api.TokenGrant{WorkspaceID: h.ws.ID, Capabilities: []string{"read"}}).Secret)

	for who, c := range map[string]*client{"viewer": h.roles[authz.RoleViewer], "editor": h.roles[authz.RoleEditor], "a token without personal": weak} {
		t.Run(who, func(t *testing.T) {
			got := pageData(c, page.ID, map[string]any{"mail": "ada@example.org"})
			// The value they sent is theirs; the page sends no other back.
			h.noRaw(t, "the page data", got.body)
			first := got.good(t, "list").Listed.Records[0].Values
			if first[h.email.ID.String()] != h.code(t, h.email, "ada@example.org") || !reflect.DeepEqual(first[h.phone.ID.String()], map[string]any{"masked": true}) {
				t.Errorf("the reduced forms: %v", first)
			}
			// As in the app: a condition on a reduced field does not count, so
			// an address cannot be guessed, and the view says why.
			if v := got.good(t, "view"); len(v.Records) != 4 || !v.PersonalNotice {
				t.Errorf("the view: %s", got.Blocks["view"])
			}
			if b := got.good(t, "guess"); len(b.Listed.Records) != 4 {
				t.Errorf("a guess: %s", got.Blocks["guess"])
			}
			for _, id := range []string{"sum", "distinctMasked", "byMask"} {
				if got.block(t, id).Code != "not_available" {
					t.Errorf("%s: %s", id, got.Blocks[id])
				}
			}
			if b := got.good(t, "distinct"); fmt.Sprint(b.Numbers.Groups[0].Metrics) != "[2]" {
				t.Errorf("distinct codes: %s", got.Blocks["distinct"])
			}
			for _, g := range got.good(t, "byCode").Numbers.Groups {
				if !g.CountHidden || g.Count != 0 {
					t.Errorf("a small group shows its size: %s", got.Blocks["byCode"])
				}
			}
		})
	}
	got := pageData(h.ada, page.ID, map[string]any{"mail": "ada@example.org"})
	if len(got.good(t, "view").Records) != 2 || len(got.good(t, "guess").Listed.Records) != 2 || !got.good(t, "sum").OK {
		t.Errorf("for the owner: %s", got.body)
	}
}

// The rights are read once for a page. A field that appears while its blocks
// are read, and shows something hidden, does not slip through.
func TestAFieldMadeWhileAPageIsReadStaysHidden(t *testing.T) {
	h := newHRBase(t)
	view := createView(h.ada, h.people.ID, "Everybody")
	page := createPageWith(h.ada, h.base.ID, nil, pageBlock("first", "zz_hook", 0, map[string]any{}), viewBlock("second", 1, view, nil))
	h.s.app.PageData.SetLimits(pages.DataLimits{Concurrency: 1, Total: 20 * time.Second, Block: 10 * time.Second})
	var raise api.Field
	onBlock(t, func(context.Context) {
		raise = addField(h.ada, h.people.ID, "Raise", "formula", map[string]any{"formula": "{Salary} + 0"})
	})
	got := pageData(h.roles[authz.RoleViewer], page.ID, nil)
	h.noSecret(t, "the page data", got.body)
	if raise.ID == uuid.Nil || strings.Contains(string(got.body), raise.ID.String()) || len(got.good(t, "second").Records) != 1 {
		t.Fatalf("the new field %s: %s", raise.ID, got.body)
	}
	if body := string(pageData(h.ada, page.ID, nil, "second").body); !strings.Contains(body, raise.ID.String()) {
		t.Fatalf("the owner does not see the new field: %s", body)
	}
	// A block cannot overwrite what the server says about it.
	if b := string(got.Blocks["first"]); b != `{"hooked":true,"ok":true}` {
		t.Errorf("the block's own code: %s", b)
	}
}

// What a block can no longer use is left out, and only somebody who can
// repair the page is told.
func TestEditorsLearnWhatABlockDropped(t *testing.T) {
	f := newPageFixture(t)
	addRecords(f.ada, f.tasks, "one", "two")
	viewer := f.s.member(f.ws.ID, "bob@example.org", "Bob", authz.RoleViewer)
	page := createPageWith(f.ada, f.base.ID, nil,
		readBlock("b1", 0, readProps{TableID: f.tasks.ID, FieldIDs: []uuid.UUID{f.title.ID, f.count.ID},
			Filter: allOf(fieldIs(f.title, "eq", "one"), fieldIs(f.count, "gt", 5)), Sort: []api.Sort{{FieldID: f.count.ID}}}),
		readBlock("b2", 1, readProps{TableID: f.tasks.ID, Sum: &f.count.ID}))
	f.ada.ok(http.MethodDelete, url("fields", f.count.ID.String()), nil, nil)

	b := pageData(f.ada, page.ID, nil).good(t, "b1")
	want := []pages.Dropped{{Part: "fields", FieldID: f.count.ID}, {Part: "sort", FieldID: f.count.ID}, {Part: "filter", FieldID: f.count.ID}}
	if !slices.Equal(b.Dropped, want) || len(b.Listed.Records) != 1 {
		t.Errorf("for an editor: %+v", b)
	}
	got := pageData(viewer, page.ID, nil)
	if b := got.good(t, "b1").Listed; len(b.Records) != 1 || !b.FilterIncomplete || strings.Contains(string(got.body), f.count.ID.String()) || strings.Contains(string(got.body), "dropped") {
		t.Errorf("for a viewer: %s", got.body)
	}
	if got.block(t, "b2").Code != "not_available" {
		t.Errorf("a sum of a field that is gone: %s", got.body)
	}
}

// One block that hangs or fails does not take the others with it.
func TestABadBlockDoesNotFailThePage(t *testing.T) {
	f := newPageFixture(t)
	addRecords(f.ada, f.tasks, "one")
	viewer := f.s.member(f.ws.ID, "bob@example.org", "Bob", authz.RoleViewer)
	page := createPageWith(f.ada, f.base.ID, nil,
		pageBlock("bad", "zz_hook", 0, map[string]any{}), readBlock("slow", 1, readProps{TableID: f.log.ID}),
		readBlock("good", 2, readProps{TableID: f.tasks.ID, FieldIDs: []uuid.UUID{f.title.ID}}))
	f.s.app.PageData.SetLimits(pages.DataLimits{Concurrency: 2, Total: 5 * time.Second, Block: 700 * time.Millisecond})
	onBlock(t, func(context.Context) { panic("a bug in a block with " + secretCode) })

	tx, err := f.s.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM deskdb.tables WHERE id = $1 FOR UPDATE`, f.log.ID); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	got := pageData(viewer, page.ID, nil)
	if string(got.Blocks["bad"]) != `{"code":"error","ok":false}` || string(got.Blocks["slow"]) != `{"code":"timeout","ok":false}` || !got.good(t, "good").OK {
		t.Errorf("the page: %s", got.body)
	}
	if took := time.Since(started); took > 3*time.Second {
		t.Errorf("it took %s", took)
	}

	// The time of the whole page is over before the last block has a turn.
	f.s.app.PageData.SetLimits(pages.DataLimits{Concurrency: 1, Total: 600 * time.Millisecond, Block: 5 * time.Second})
	if got = pageData(viewer, page.ID, nil); got.block(t, "slow").Code != "timeout" || got.block(t, "good").Code != "timeout" {
		t.Errorf("past the time of the page: %s", got.body)
	}
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.s.app.PageData.SetLimits(pages.DefaultDataLimits(kernel.ProfileStandard))
	if got = pageData(viewer, page.ID, nil); !got.good(t, "slow").OK {
		t.Errorf("after the lock: %s", got.body)
	}

	body := string(f.ada.send(http.MethodGet, "/metrics", nil).body)
	for _, line := range []string{"deskdb_page_data_seconds_count 3", `deskdb_page_data_blocks_total{block="zz_read",outcome="timeout"} 3`,
		`deskdb_page_data_blocks_total{block="zz_hook",outcome="error"} 3`} {
		if !strings.Contains(body, line) {
			t.Errorf("/metrics misses %s", line)
		}
	}
}

func TestTheViewBlock(t *testing.T) {
	f := newPageFixture(t)
	inputs := []api.RecordInput{}
	for i := range 7 {
		inputs = append(inputs, api.RecordInput{Values: map[string]any{f.title.ID.String(): fmt.Sprintf("Task %d", i), f.count.ID.String(): i}})
	}
	addRecordsWith(f.ada, f.tasks.ID, inputs)
	f.ada.ok(http.MethodPatch, urlPathView(f.view.ID.String()), map[string]any{"config": map[string]any{
		"filter": fieldIs(f.count, "gte", 1), "sorts": []map[string]any{{"fieldId": f.count.ID, "direction": "desc"}},
		"columns": map[string]any{"hidden": []uuid.UUID{f.status.ID}, "order": []uuid.UUID{f.count.ID, f.title.ID}},
	}}, nil)
	block := pageBlock("b1", "view", 0, map[string]any{"tableId": f.tasks.ID, "viewId": f.view.ID, "pageSize": 2, "filter": fieldIs(f.count, "lt", pageVar("below"))})
	page := createPageWith(f.ada, f.base.ID, []pages.Variable{{Name: "below", Type: pages.VarNumber}}, block)

	vars := map[string]any{"below": 6}
	b := pageData(f.ada, page.ID, vars).good(t, "b1")
	counts := []string{}
	for range 5 {
		for _, r := range b.Records {
			counts = append(counts, fmt.Sprint(r.Values[f.count.ID.String()]))
		}
		if b.Next == "" {
			break
		}
		var next pageAnswer
		f.ada.ok(http.MethodPost, pagePath(page.ID)+"/data", map[string]any{"variables": vars, "blocks": []string{"b1"}, "cursors": map[string]string{"b1": b.Next}}, &next)
		b = next.good(t, "b1")
	}
	if strings.Join(counts, " ") != "5 4 3 2 1" || !slices.Equal(b.FieldIDs[:2], []uuid.UUID{f.count.ID, f.title.ID}) || slices.Contains(b.FieldIDs, f.status.ID) || b.Kind != "grid" || b.Name != "Open" || b.TableID != f.tasks.ID {
		t.Fatalf("counts %v of %+v", counts, b)
	}
	var bad pageAnswer
	f.ada.ok(http.MethodPost, pagePath(page.ID)+"/data", map[string]any{"cursors": map[string]string{"b1": "nonsense"}}, &bad)
	if b := bad.block(t, "b1"); b.Code != "invalid" || b.Message == "" {
		t.Errorf("a bad cursor: %+v", b)
	}

	// The page is checked: the view is of the table, and the condition fits.
	other := createView(f.ada, f.log.ID, "Other")
	wantProblems(t, sendPage(f.ada, f.base.ID, "Bad", pageBlock("b1", "view", 0, map[string]any{"tableId": f.tasks.ID, "viewId": other.ID})), pages.CodeUnknownView)
	r := f.ada.send(http.MethodPost, url("bases", f.base.ID.String(), "pages"), pages.CreateInput{Name: "Bad", Document: &pages.Document{Version: 1,
		Variables: []pages.Variable{{Name: "below", Type: pages.VarText}}, Blocks: []pages.Block{block}}})
	wantProblems(t, r, pages.CodeFilter)

	// A personal view is nobody else's, and a view in the trash is gone.
	f.ada.ok(http.MethodDelete, urlPathView(f.view.ID.String()), nil, nil)
	if got := pageData(f.ada, page.ID, nil).block(t, "b1"); got.Code != "not_available" {
		t.Errorf("a view in the trash: %+v", got)
	}
}

// Twelve blocks on a small computer: two at a time, all within the time.
func TestTwelveBlocksOnThePi(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.Profile = kernel.ProfilePi })
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Shop")
	table := createTable(ada, base.ID, "Orders")
	title := primary(ada, table)
	amount := addField(ada, table.ID, "Amount", "number", nil)
	schema, physical := s.physical(table.ID)
	column := func(f api.Field) (name string) {
		if err := s.pool.QueryRow(t.Context(), `SELECT physical_name FROM deskdb.fields WHERE id = $1`, f.ID).Scan(&name); err != nil {
			t.Fatal(err)
		}
		return name
	}
	const rows = 20000
	if _, err := s.pool.Exec(t.Context(), fmt.Sprintf(`INSERT INTO %q.%q (id, %q, %q) SELECT gen_random_uuid(), 'Order ' || i, i %% 100 FROM generate_series(1, %d) i`,
		schema, physical, column(title), column(amount), rows)); err != nil {
		t.Fatal(err)
	}
	view := createView(ada, table.ID, "All")
	var running, most atomic.Int32
	onBlock(t, func(context.Context) {
		n := running.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		running.Add(-1)
	})
	var blocks []pages.Block
	for i := range 4 {
		filter := fieldIs(amount, "gte", i*10)
		blocks = append(blocks,
			readBlock(fmt.Sprintf("list%d", i), 3*i, readProps{TableID: table.ID, FieldIDs: []uuid.UUID{title.ID, amount.ID}, Filter: filter,
				Sort: []api.Sort{{FieldID: amount.ID, Direction: "desc"}, {FieldID: title.ID}}}),
			readBlock(fmt.Sprintf("sum%d", i), 3*i+1, readProps{TableID: table.ID, Sum: &amount.ID, Filter: filter}),
			viewBlock(fmt.Sprintf("view%d", i), 3*i+2, view, filter))
	}
	page := createPageWith(ada, base.ID, nil, blocks...)
	started := time.Now()
	got := pageData(ada, page.ID, nil)
	took := time.Since(started)
	t.Logf("12 blocks over %d records took %s", rows, took)
	for _, b := range blocks {
		got.good(t, b.ID)
	}
	if limit := pages.DefaultDataLimits(kernel.ProfilePi); len(got.Blocks) != 12 || took > limit.Total || limit.Concurrency != 2 {
		t.Errorf("%d blocks in %s", len(got.Blocks), took)
	}
	blocks = nil
	for i := range 8 {
		blocks = append(blocks, pageBlock(fmt.Sprintf("b%d", i), "zz_hook", i, map[string]any{}))
	}
	pageData(ada, createPageWith(ada, base.ID, nil, blocks...).ID, nil)
	if most.Load() != 2 {
		t.Errorf("%d blocks ran at the same time", most.Load())
	}
}
