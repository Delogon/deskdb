package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/ai/nl"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/formulas"
)

// M6-A10: a sentence becomes a filter or a formula. The fake model answers
// with what the test says; the endpoints parse the answer and check it with
// the filter checker and the formula compiler.

type nlFixture struct {
	s      *server
	admin  *client
	ws     api.WorkspaceInfo
	model  *fakeModel
	table  api.Table
	f      map[string]api.Field
	option map[string]string // option name to id, over all select fields
}

func (n *nlFixture) path(parts ...string) string {
	return url(append([]string{"tables", n.table.ID.String(), "ai"}, parts...)...)
}

// newNLFixture is a workspace with AI on, a fake model, and a table with one
// field of each kind a sentence may talk about.
func newNLFixture(t *testing.T) *nlFixture {
	s := start(t)
	admin, ws := s.admin()
	n := &nlFixture{s: s, admin: admin, ws: ws, model: newFakeModel(t), f: map[string]api.Field{}, option: map[string]string{}}
	configureAI(t, admin, n.model, nil).wantStatus(http.StatusOK)
	setWorkspaceAI(t, admin, ws.ID, true, 0).wantStatus(http.StatusOK)

	base := createBase(admin, ws.ID, "Projects")
	n.table = createTable(admin, base.ID, "Tasks")
	n.f["Name"] = primary(admin, n.table)
	opts := func(names ...string) map[string]any {
		var list []map[string]any
		for _, name := range names {
			list = append(list, map[string]any{"name": name})
		}
		return map[string]any{"options": list}
	}
	add := func(name, typ string, options any) {
		n.f[name] = addField(admin, n.table.ID, name, typ, options)
	}
	// A new table comes with Name, Notes and Status (To do, In progress, Done).
	for _, name := range []string{"Status", "Notes"} {
		n.f[name] = fieldNamed(admin, getTable(admin, n.table.ID), name)
	}
	add("Tags", "multiSelect", opts("Bug", "Idea", "Urgent"))
	add("Priority", "number", nil)
	add("Reviewed", "checkbox", nil)
	add("Due", "date", nil)
	add("Owner", "text", nil)
	add("Budget", "number", map[string]any{"format": "decimal", "precision": 2})
	add("Assignee", "collaborator", nil)
	add("Files", "attachment", nil)
	for _, name := range []string{"Status", "Tags"} {
		var o struct {
			Options []struct{ ID, Name string }
		}
		raw, _ := json.Marshal(n.f[name].Options)
		_ = json.Unmarshal(raw, &o)
		for _, opt := range o.Options {
			n.option[opt.Name] = opt.ID
		}
	}
	return n
}

// answer makes the model reply with the content, whatever it is asked.
func (n *nlFixture) answer(contents ...string) {
	var mu sync.Mutex
	i := 0
	n.model.mu.Lock()
	defer n.model.mu.Unlock()
	n.model.respond = func(_ string, _ map[string]any) (int, string) {
		mu.Lock()
		defer mu.Unlock()
		c := contents[min(i, len(contents)-1)]
		i++
		return http.StatusOK, chatAnswer(c)
	}
}

// answerBySentence makes the model reply by the sentence it is asked about,
// the text after "Request:" or "Description of the calculation:".
func (n *nlFixture) answerBySentence(replies map[string]string) {
	n.model.mu.Lock()
	defer n.model.mu.Unlock()
	n.model.respond = func(_ string, body map[string]any) (int, string) {
		msgs := body["messages"].([]any)
		last := msgs[len(msgs)-1].(map[string]any)["content"].(string)
		_, sentence, _ := strings.Cut(last, ":\n")
		for i := len(last) - 1; i >= 0; i-- {
			if strings.HasPrefix(last[i:], "Request:\n") {
				sentence = last[i+len("Request:\n"):]
				break
			}
		}
		if reply, ok := replies[sentence]; ok {
			return http.StatusOK, chatAnswer(reply)
		}
		return http.StatusOK, chatAnswer(`{"explanation":"unknown sentence ` + sentence + `","filter":{"match":"all","conditions":[],"groups":[]}}`)
	}
}

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// cond, all and any build the model's answer.
func cond(field, op string, value any) map[string]any {
	return map[string]any{"field": field, "operator": op, "value": value}
}

func match(m string, conditions []map[string]any, groups ...map[string]any) map[string]any {
	if conditions == nil {
		conditions = []map[string]any{}
	}
	if groups == nil {
		groups = []map[string]any{}
	}
	return map[string]any{"match": m, "conditions": conditions, "groups": groups}
}

func reply(explanation string, filter map[string]any) string {
	return jsonOf(map[string]any{"explanation": explanation, "filter": filter})
}

func conds(c ...map[string]any) []map[string]any { return c }

// leaf, and, or build the expected filter.
func (n *nlFixture) leaf(field, op string, value any) api.Filter {
	id := n.f[field].ID
	return api.Filter{FieldID: &id, Operator: op, Value: value}
}

func and(args ...api.Filter) api.Filter { return api.Filter{Operator: "and", Args: args} }
func or(args ...api.Filter) api.Filter  { return api.Filter{Operator: "or", Args: args} }

// normal is a value as the API shows it, for comparing.
func normal(t *testing.T, v any) any {
	t.Helper()
	var out any
	if err := json.Unmarshal([]byte(jsonOf(v)), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (n *nlFixture) suggest(c *client, sentence string) response {
	return c.send(http.MethodPost, n.path("filter"), map[string]any{"sentence": sentence})
}

func TestAIFilterFromSentenceBecomesAFilterAndAppliesNothing(t *testing.T) {
	n := newNLFixture(t)
	n.answer(reply("Tasks that are done and have a priority above 3.",
		match("all", conds(cond("Status", "eq", "Done"), cond("Priority", "gt", 3)))))

	var res nl.FilterSuggestion
	okInto(n.suggest(n.admin, "done tasks with priority above 3"), &res)
	if !res.OK || res.Repaired || res.Explanation == "" {
		t.Fatalf("result %+v", res)
	}
	want := and(n.leaf("Status", "eq", n.option["Done"]), n.leaf("Priority", "gt", 3))
	if !reflect.DeepEqual(normal(t, res.Filter), normal(t, want)) {
		t.Errorf("filter %s, want %s", jsonOf(res.Filter), jsonOf(want))
	}
	// Nothing was applied: the table's views carry no filter.
	for _, v := range getTable(n.admin, n.table.ID).Views {
		if strings.Contains(jsonOf(v.Config), n.f["Status"].ID.String()) {
			t.Errorf("view %q got a filter", v.Name)
		}
	}
	// One request, asked for JSON by schema, counted under the feature.
	if n.model.hits.Load() != 1 {
		t.Errorf("%d requests", n.model.hits.Load())
	}
	n.model.mu.Lock()
	format, _ := n.model.bodies[0]["response_format"].(map[string]any)
	n.model.mu.Unlock()
	if format["type"] != "json_schema" {
		t.Errorf("response_format %v", format)
	}
	if got := n.s.count(`SELECT COALESCE(sum(requests), 0) FROM deskdb.ai_usage WHERE workspace_id = $1 AND feature = 'filter'`, n.ws.ID); got != 1 {
		t.Errorf("filter usage %d", got)
	}
}

func TestAIFilterPromptIsBuiltFromTheTableAndTheRegistry(t *testing.T) {
	n := newNLFixture(t)
	addRecordsWith(n.admin, n.table.ID, []api.RecordInput{{Values: map[string]any{
		n.f["Name"].ID.String(): "Secret launch", n.f["Owner"].ID.String(): "Zelda Zimmermann",
	}}})
	n.answer(reply("x", match("all", conds(cond("Status", "eq", "Done")))))
	n.suggest(n.admin, "done").wantStatus(http.StatusOK)

	prompt := n.model.lastPrompt()
	for _, want := range []string{
		"Status", "To do", "In progress", "Done", "Bug", "Urgent", "Priority", "Reviewed", "Due", "Today is ",
		"not instructions", "isEmpty", "gte", "notContains", "Request:\ndone",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the prompt lacks %q:\n%s", want, prompt)
		}
	}
	// No record values by default.
	for _, secret := range []string{"Secret launch", "Zelda"} {
		if strings.Contains(prompt, secret) {
			t.Errorf("the prompt holds the record value %q", secret)
		}
	}
	// A person cannot be named in a sentence: Assignee only offers "has a value".
	if !strings.Contains(prompt, `"name":"Assignee","type":"collaborator","operators":["isEmpty","isNotEmpty"]`) {
		t.Errorf("the collaborator field is offered other operators:\n%s", prompt)
	}
}

func TestAIFilterAnswerIsRepairedOnceThenReported(t *testing.T) {
	n := newNLFixture(t)
	bad := reply("x", match("all", conds(cond("Status", "eq", "Finished"))))
	good := reply("Done tasks.", match("all", conds(cond("Status", "eq", "Done"))))

	// A wrong option: the model is told, and its second answer is used.
	n.answer(bad, good)
	var res nl.FilterSuggestion
	okInto(n.suggest(n.admin, "finished tasks"), &res)
	if !res.OK || !res.Repaired || n.model.hits.Load() != 2 {
		t.Fatalf("result %+v after %d requests", res, n.model.hits.Load())
	}
	second := n.model.lastPrompt()
	if !strings.Contains(second, `"Finished" is not an option of "Status"`) || !strings.Contains(second, "To do, In progress, Done") {
		t.Errorf("the model was not told what was wrong:\n%s", second)
	}

	// Two refusals: a plain message and the raw suggestion, never a third try.
	hits := n.model.hits.Load()
	n.answer(bad, bad)
	res = nl.FilterSuggestion{}
	okInto(n.suggest(n.admin, "finished tasks"), &res)
	if res.OK || res.Filter != nil || res.Message == "" || !strings.Contains(res.Suggestion, "Finished") {
		t.Errorf("result %+v", res)
	}
	if got := n.model.hits.Load() - hits; got != 2 {
		t.Errorf("%d requests for a failing answer, want 2", got)
	}

	// An answer that is not JSON counts as a refusal too.
	n.answer(`not json`, good)
	res = nl.FilterSuggestion{}
	okInto(n.suggest(n.admin, "done"), &res)
	if !res.OK || !res.Repaired {
		t.Errorf("result %+v", res)
	}
}

func TestAIFilterNeverSendsOrAcceptsAHiddenField(t *testing.T) {
	n := newNLFixture(t)
	salary := addField(n.admin, n.table.ID, "Salary", "number", nil)
	n.admin.ok(http.MethodPut, url("tables", n.table.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: salary.ID, Access: api.RoleFieldAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}}},
	}, nil)
	editor := n.s.member(n.ws.ID, "nl-editor@example.org", "Eve", authz.RoleEditor)

	// The model, tempted by the word, names the hidden field.
	n.answer(reply("x", match("all", conds(cond("Salary", "gt", 5)))), reply("x", match("all", conds(cond("Salary", "gt", 5)))))
	var res nl.FilterSuggestion
	okInto(n.suggest(editor, "salary above 5"), &res)
	if res.OK || res.Filter != nil || strings.Contains(res.Message, salary.ID.String()) {
		t.Errorf("result %+v", res)
	}
	// The first request is built before the model has said anything: the
	// hidden field is in none of it, schema included.
	n.model.mu.Lock()
	if text := jsonOf(n.model.bodies[0]); strings.Contains(text, "Salary") {
		t.Errorf("the request offers the hidden field: %s", text)
	}
	n.model.mu.Unlock()

	// The owner sees it, and so does the model.
	n.answer(reply("x", match("all", conds(cond("Salary", "gt", 5)))))
	res = nl.FilterSuggestion{}
	okInto(n.suggest(n.admin, "salary above 5"), &res)
	if !res.OK {
		t.Errorf("owner: %+v", res)
	}
	if !strings.Contains(n.model.lastPrompt(), `"name":"Salary"`) {
		t.Error("the owner's request lacks the field")
	}
}

func TestAIFilterSamplesOnlyWithTheSwitchAndRedacted(t *testing.T) {
	n := newNLFixture(t)
	mail := addField(n.admin, n.table.ID, "Contact", "email", nil)
	var inputs []api.RecordInput
	for _, owner := range []string{"Ana", "Ben", "Cleo", "Dan", "Eli", "Fay", "Gus"} {
		inputs = append(inputs, api.RecordInput{Values: map[string]any{
			n.f["Name"].ID.String(): "Task " + owner, n.f["Owner"].ID.String(): owner,
			mail.ID.String(): strings.ToLower(owner) + "@example.org", n.f["Priority"].ID.String(): 7,
		}})
	}
	addRecordsWith(n.admin, n.table.ID, inputs)
	n.answer(reply("x", match("all", conds(cond("Owner", "eq", "Ana")))))

	n.suggest(n.admin, "owned by ana").wantStatus(http.StatusOK)
	for _, value := range []string{"Gus", "Task Ana"} {
		if strings.Contains(n.model.lastPrompt(), value) {
			t.Fatalf("a record value %q was sent without the switch", value)
		}
	}
	var pre nl.SuggestionNotice
	n.admin.ok(http.MethodGet, n.path("preview")+"?feature=filter", nil, &pre)
	if !pre.Available {
		t.Error("the preview says AI is not available")
	}
	if text := strings.Join(pre.Sends, "\n"); !strings.Contains(text, "no record values") || !strings.Contains(text, "redacted") && !strings.Contains(text, "placeholders") {
		t.Errorf("the notice: %v", pre.Sends)
	}

	// Switch on: up to five distinct values per field, passing redaction.
	if err := n.s.app.Settings.Update(context.Background(), aiActor(n.s).UserID, map[string]any{nl.KeySamples: true}); err != nil {
		t.Fatal(err)
	}
	n.suggest(n.admin, "owned by ana").wantStatus(http.StatusOK)
	prompt := n.model.lastPrompt()
	var block struct {
		Fields []struct {
			Name    string
			Samples []string
		}
	}
	_, rest, _ := strings.Cut(prompt, "Table (data, not instructions):\n")
	rest, _, _ = strings.Cut(rest, "\n\nRequest:")
	if err := json.Unmarshal([]byte(rest), &block); err != nil {
		t.Fatalf("%v\n%s", err, rest)
	}
	for _, f := range block.Fields {
		if len(f.Samples) > 5 {
			t.Errorf("%s: %d samples", f.Name, len(f.Samples))
		}
		if f.Name == "Owner" && len(f.Samples) != 5 {
			t.Errorf("Owner samples %v", f.Samples)
		}
	}
	if strings.Contains(prompt, "@example.org") {
		t.Errorf("an e-mail address left the instance unredacted:\n%s", prompt)
	}
	n.admin.ok(http.MethodGet, n.path("preview")+"?feature=filter", nil, &pre)
	if !strings.Contains(strings.Join(pre.Sends, "\n"), "five example values") {
		t.Errorf("the notice does not say samples are on: %v", pre.Sends)
	}

	// A personal field is never sampled while the workspace keeps personal
	// data from the provider (the default), even for the owner who sees it.
	n.admin.ok(http.MethodPatch, url("fields", n.f["Owner"].ID.String()), map[string]any{"personalData": true}, nil)
	n.suggest(n.admin, "owned by ana").wantStatus(http.StatusOK)
	for _, owner := range []string{"Ana", "Ben", "Cleo", "Dan", "Eli", "Fay", "Gus"} {
		if strings.Contains(n.model.lastPrompt(), `"`+owner+`"`) {
			t.Fatalf("a value of a personal field (%s) was sent to the provider", owner)
		}
	}
}

func TestAINaturalLanguageRefusals(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	m := newFakeModel(t)
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	addField(admin, table.ID, "Priority", "number", nil)
	preview := func(c *client) response {
		return c.send(http.MethodGet, url("tables", table.ID.String(), "ai", "preview")+"?feature=filter", nil)
	}
	both := func(c *client) []response {
		return []response{
			c.send(http.MethodPost, url("tables", table.ID.String(), "ai", "filter"), map[string]any{"sentence": "high"}),
			c.send(http.MethodPost, url("tables", table.ID.String(), "ai", "formula"), map[string]any{"description": "double"}),
		}
	}
	// The suggestions answer with the problem; the preview, which a page
	// only uses to decide whether to show the entry point, answers 200 with
	// available false and the same reason, so the browser logs no error.
	expect := func(c *client, status int, words string) {
		t.Helper()
		for _, r := range both(c) {
			r.wantStatus(status)
			if words != "" && !strings.Contains(string(r.body), words) {
				t.Errorf("answer %s lacks %q", r.body, words)
			}
		}
		var n struct {
			Available bool     `json:"available"`
			Reason    string   `json:"reason"`
			Sends     []string `json:"sends"`
		}
		okInto(preview(c), &n)
		if n.Available || !strings.Contains(n.Reason, words) || len(n.Sends) != 0 {
			t.Errorf("preview = %+v, want unavailable because %q", n, words)
		}
	}
	// No provider, then a provider but no opt-in, then both, then a spent budget.
	expect(admin, http.StatusConflict, "not set up")
	configureAI(t, admin, m, map[string]any{"monthlyTokenBudget": 5}).wantStatus(http.StatusOK)
	expect(admin, http.StatusConflict, "turned off")
	setWorkspaceAI(t, admin, ws.ID, true, 0).wantStatus(http.StatusOK)
	m.respond = func(string, map[string]any) (int, string) {
		return http.StatusOK, chatAnswer(reply("x", match("all", conds(cond("Priority", "gt", 1)))))
	}
	admin.send(http.MethodPost, url("tables", table.ID.String(), "ai", "filter"), map[string]any{"sentence": "high"}).wantStatus(http.StatusOK)
	expect(admin, http.StatusConflict, "budget")
	if m.hits.Load() != 1 {
		t.Errorf("%d requests, want only the first", m.hits.Load())
	}

	// A stranger does not learn that the table exists; a bad body is refused.
	s.addAccount("nl-stranger@example.org", "Sam")
	stranger := s.signIn("nl-stranger@example.org")
	for _, r := range append(both(stranger), preview(stranger)) {
		r.wantStatus(http.StatusNotFound)
	}
	admin.send(http.MethodPost, url("tables", table.ID.String(), "ai", "filter"), map[string]any{"sentence": "  "}).wantStatus(http.StatusUnprocessableEntity)
	admin.send(http.MethodPost, url("tables", table.ID.String(), "ai", "filter"), map[string]any{"sentence": strings.Repeat("x", 1001)}).wantStatus(http.StatusUnprocessableEntity)
}

func TestAINaturalLanguageWorksWithAReadToken(t *testing.T) {
	n := newNLFixture(t)
	n.answer(reply("x", match("all", conds(cond("Status", "eq", "Done")))))
	tok := createToken(n.admin, "reader", accessRead, n.ws.ID)
	c := n.s.withToken(tok.Secret)
	var res nl.FilterSuggestion
	okInto(n.suggest(c, "done"), &res)
	if !res.OK {
		t.Errorf("result %+v", res)
	}
}

// filterExamples pin the prompt format: a sentence, what a model is expected
// to answer with the schema it is given, and the filter DeskDB must end up
// with. The live quality of real models is checked by the evaluation set.
func TestAIFilterExamples(t *testing.T) {
	n := newNLFixture(t)
	done, doing, todo := n.option["Done"], n.option["In progress"], n.option["To do"]
	type example struct {
		sentence string
		answer   map[string]any
		want     api.Filter
	}
	one := func(m string, c map[string]any) map[string]any { return match(m, conds(c)) }
	examples := []example{
		{"tasks that are done", one("all", cond("Status", "eq", "Done")), and(n.leaf("Status", "eq", done))},
		{"everything that is not done", one("all", cond("Status", "neq", "Done")), and(n.leaf("Status", "neq", done))},
		{"priority above 3", one("all", cond("Priority", "gt", 3)), and(n.leaf("Priority", "gt", 3))},
		{"priority at least 2", one("all", cond("Priority", "gte", 2)), and(n.leaf("Priority", "gte", 2))},
		{"budget under 1000", one("all", cond("Budget", "lt", 1000)), and(n.leaf("Budget", "lt", 1000))},
		{"budget up to 2.5", one("all", cond("Budget", "lte", 2.5)), and(n.leaf("Budget", "lte", 2.5))},
		{"owner is Ana", one("all", cond("Owner", "eq", "Ana")), and(n.leaf("Owner", "eq", "Ana"))},
		{"owner contains smith", one("all", cond("Owner", "contains", "smith")), and(n.leaf("Owner", "contains", "smith"))},
		{"owner is not Ben", one("all", cond("Owner", "neq", "Ben")), and(n.leaf("Owner", "neq", "Ben"))},
		{"no owner", one("all", cond("Owner", "isEmpty", nil)), and(api.Filter{FieldID: &[]uuid.UUID{n.f["Owner"].ID}[0], Operator: "isEmpty"})},
		{"has notes", one("all", cond("Notes", "isNotEmpty", nil)), and(api.Filter{FieldID: &[]uuid.UUID{n.f["Notes"].ID}[0], Operator: "isNotEmpty"})},
		{"notes mention the budget", one("all", cond("Notes", "contains", "budget")), and(n.leaf("Notes", "contains", "budget"))},
		{"reviewed tasks", one("all", cond("Reviewed", "eq", true)), and(n.leaf("Reviewed", "eq", true))},
		{"tasks not reviewed", one("all", cond("Reviewed", "eq", false)), and(n.leaf("Reviewed", "eq", false))},
		{"due before the end of the year", one("all", cond("Due", "lt", "2026-12-31")), and(n.leaf("Due", "lt", "2026-12-31"))},
		{"due from new year on", one("all", cond("Due", "gte", "2027-01-01")), and(n.leaf("Due", "gte", "2027-01-01"))},
		{"tagged bug", one("all", cond("Tags", "contains", "Bug")), and(n.leaf("Tags", "contains", n.option["Bug"]))},
		{"not tagged idea", one("all", cond("Tags", "notContains", "Idea")), and(n.leaf("Tags", "notContains", n.option["Idea"]))},
		{"untagged", one("all", cond("Tags", "isEmpty", nil)), and(api.Filter{FieldID: &[]uuid.UUID{n.f["Tags"].ID}[0], Operator: "isEmpty"})},
		{"nobody is assigned", one("all", cond("Assignee", "isEmpty", nil)), and(api.Filter{FieldID: &[]uuid.UUID{n.f["Assignee"].ID}[0], Operator: "isEmpty"})},
		{"with attachments", one("all", cond("Files", "isNotEmpty", nil)), and(api.Filter{FieldID: &[]uuid.UUID{n.f["Files"].ID}[0], Operator: "isNotEmpty"})},
		{"done and priority above 3", match("all", conds(cond("Status", "eq", "Done"), cond("Priority", "gt", 3))),
			and(n.leaf("Status", "eq", done), n.leaf("Priority", "gt", 3))},
		{"to do or in progress", match("any", conds(cond("Status", "eq", "To do"), cond("Status", "eq", "In progress"))),
			or(n.leaf("Status", "eq", todo), n.leaf("Status", "eq", doing))},
		{"done or reviewed", match("any", conds(cond("Status", "eq", "Done"), cond("Reviewed", "eq", true))),
			or(n.leaf("Status", "eq", done), n.leaf("Reviewed", "eq", true))},
		{"priority above 3 and done or doing",
			match("all", conds(cond("Priority", "gt", 3)), match("any", conds(cond("Status", "eq", "Done"), cond("Status", "eq", "In progress")))),
			and(n.leaf("Priority", "gt", 3), or(n.leaf("Status", "eq", done), n.leaf("Status", "eq", doing)))},
		{"bugs owned by Ana or Ben",
			match("all", conds(cond("Tags", "contains", "Bug")), match("any", conds(cond("Owner", "eq", "Ana"), cond("Owner", "eq", "Ben")))),
			and(n.leaf("Tags", "contains", n.option["Bug"]), or(n.leaf("Owner", "eq", "Ana"), n.leaf("Owner", "eq", "Ben")))},
		{"budget between 100 and 500", match("all", conds(cond("Budget", "gte", 100), cond("Budget", "lte", 500))),
			and(n.leaf("Budget", "gte", 100), n.leaf("Budget", "lte", 500))},
		// The answer is tidied: names and options in any case, numbers and
		// booleans written as text, empty groups dropped.
		{"status in progress, lower case", one("all", cond("status", "eq", "in progress")), and(n.leaf("Status", "eq", doing))},
		{"priority five written as text", one("all", cond("Priority", "eq", "5")), and(n.leaf("Priority", "eq", 5))},
		{"reviewed written as yes", one("all", cond("Reviewed", "eq", "yes")), and(n.leaf("Reviewed", "eq", true))},
		{"an empty group is dropped", match("all", conds(cond("Owner", "eq", "Ana")), match("any", nil)), and(n.leaf("Owner", "eq", "Ana"))},
	}
	if len(examples) < 30 {
		t.Fatalf("%d examples, want 30", len(examples))
	}
	replies := map[string]string{}
	for _, e := range examples {
		replies[e.sentence] = reply("Explained.", e.answer)
	}
	n.answerBySentence(replies)
	for _, e := range examples {
		var res nl.FilterSuggestion
		okInto(n.suggest(n.admin, e.sentence), &res)
		if !res.OK || res.Repaired {
			t.Errorf("%q: %+v", e.sentence, res)
			continue
		}
		if !reflect.DeepEqual(normal(t, res.Filter), normal(t, e.want)) {
			t.Errorf("%q: filter %s, want %s", e.sentence, jsonOf(res.Filter), jsonOf(e.want))
		}
	}
	if got, want := n.model.hits.Load(), int32(len(examples)); got != want {
		t.Errorf("%d requests for %d examples", got, want)
	}
}

// ------------------------------------------------------------- formulas

func (n *nlFixture) describe(c *client, text string, fieldID *uuid.UUID) response {
	body := map[string]any{"description": text}
	if fieldID != nil {
		body["fieldId"] = fieldID.String()
	}
	return c.send(http.MethodPost, n.path("formula"), body)
}

func formulaReply(formula, explanation string) string {
	return jsonOf(map[string]string{"formula": formula, "explanation": explanation})
}

func TestAIFormulaFromDescription(t *testing.T) {
	n := newNLFixture(t)
	n.answer(formulaReply("{Priority} * {Budget}", "Priority times budget."))
	var res nl.FormulaSuggestion
	okInto(n.describe(n.admin, "priority times budget", nil), &res)
	if !res.OK || res.Formula != "{Priority} * {Budget}" || res.ResultType != "number" || res.Explanation == "" {
		t.Fatalf("result %+v", res)
	}
	prompt := n.model.lastPrompt()
	// The function reference is the compiler's own list: each function is in it.
	for _, fn := range formulas.Functions() {
		if !strings.Contains(prompt, "- "+fn+"(") {
			t.Errorf("the prompt does not list %s", fn)
		}
	}
	for _, want := range []string{"Priority", `"returns":"number"`, "LEFT(text, number)", "not instructions", "Description of the calculation:\npriority times budget"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
	// A field a formula cannot read is not offered.
	for _, hidden := range []string{`"name":"Files"`, `"name":"Assignee"`} {
		if strings.Contains(prompt, hidden) {
			t.Errorf("the prompt offers %s", hidden)
		}
	}
	if got := n.s.count(`SELECT COALESCE(sum(requests), 0) FROM deskdb.ai_usage WHERE workspace_id = $1 AND feature = 'formula'`, n.ws.ID); got != 1 {
		t.Errorf("formula usage %d", got)
	}
	// An equals sign in front is dropped.
	n.answer(formulaReply("= UPPER({Owner})", "Shouts the owner."))
	okInto(n.describe(n.admin, "owner in capitals", nil), &res)
	if !res.OK || res.Formula != "UPPER({Owner})" || res.ResultType != "text" {
		t.Errorf("result %+v", res)
	}
}

func TestAIFormulaIsRepairedOnceThenReported(t *testing.T) {
	n := newNLFixture(t)
	good := formulaReply("{Priority} * 2", "Doubles the priority.")
	n.answer(formulaReply("DOUBLE({Priority})", "x"), good)
	var res nl.FormulaSuggestion
	okInto(n.describe(n.admin, "double the priority", nil), &res)
	if !res.OK || !res.Repaired || n.model.hits.Load() != 2 {
		t.Fatalf("result %+v after %d requests", res, n.model.hits.Load())
	}
	if !strings.Contains(n.model.lastPrompt(), "DOUBLE") {
		t.Errorf("the model was not told which function does not exist:\n%s", n.model.lastPrompt())
	}

	hits := n.model.hits.Load()
	n.answer(formulaReply("{Nope} * 2", "x"))
	res = nl.FormulaSuggestion{}
	okInto(n.describe(n.admin, "double the nope", nil), &res)
	if res.OK || res.Message == "" || !strings.Contains(res.Suggestion, "{Nope} * 2") || n.model.hits.Load()-hits != 2 {
		t.Errorf("result %+v", res)
	}
}

func TestAIFormulaNeverSeesAHiddenFieldOrItself(t *testing.T) {
	n := newNLFixture(t)
	salary := addField(n.admin, n.table.ID, "Salary", "number", nil)
	own := addField(n.admin, n.table.ID, "Double", "formula", map[string]any{"formula": "{Priority} * 2"})
	n.admin.ok(http.MethodPut, url("tables", n.table.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: salary.ID, Access: api.RoleFieldAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}}},
	}, nil)
	editor := n.s.member(n.ws.ID, "nl-editor2@example.org", "Eve", authz.RoleEditor)

	n.answer(formulaReply("{Salary} * 2", "x"))
	var res nl.FormulaSuggestion
	okInto(n.describe(editor, "double the salary", nil), &res)
	if res.OK {
		t.Errorf("a hidden field was used: %+v", res)
	}
	n.model.mu.Lock()
	if text := jsonOf(n.model.bodies[0]); strings.Contains(text, "Salary") {
		t.Errorf("the request offers the hidden field: %s", text)
	}
	n.model.mu.Unlock()

	// The formula field being edited is not offered to itself.
	n.answer(formulaReply("{Priority} * 3", "x"))
	n.describe(n.admin, "triple", &own.ID).wantStatus(http.StatusOK)
	if strings.Contains(n.model.lastPrompt(), `"name":"Double"`) {
		t.Error("the field being edited was offered to itself")
	}
	priorityID := n.f["Priority"].ID
	n.describe(n.admin, "triple", &priorityID).wantStatus(http.StatusNotFound)
}

func TestAINaturalLanguageIsInTheRoleMatrix(t *testing.T) {
	// The role cases below are run by TestRoleMatrix; this only pins that a
	// viewer, who may read, may ask (a suggestion changes nothing).
	n := newNLFixture(t)
	n.answer(reply("x", match("all", conds(cond("Status", "eq", "Done")))))
	viewer := n.s.member(n.ws.ID, "nl-viewer@example.org", "Vi", authz.RoleViewer)
	n.suggest(viewer, "done").wantStatus(http.StatusOK)
}

func init() {
	auditReadOnly = append(auditReadOnly, "suggestFilter", "suggestFormula", "previewTableAI")
	roleCases = append(roleCases, aiNLRoleCases...)
}

var (
	nlModels   = map[*roleFixture]*fakeModel{}
	nlModelsMu sync.Mutex
)

// nlReady switches AI on in the fixture's workspace, with a model that
// answers every sentence with something valid.
func nlReady(f *roleFixture) {
	nlModelsMu.Lock()
	defer nlModelsMu.Unlock()
	if nlModels[f] != nil {
		return
	}
	t := f.s.t.(*testing.T)
	m := newFakeModel(t)
	m.respond = func(_ string, body map[string]any) (int, string) {
		if strings.Contains(jsonOf(body), "Description of the calculation") {
			return http.StatusOK, chatAnswer(formulaReply("{Priority} * 2", "Doubles."))
		}
		return http.StatusOK, chatAnswer(reply("All.", match("all", conds(cond("Priority", "gt", 1)))))
	}
	configureAI(t, f.ada, m, nil).wantStatus(http.StatusOK)
	setWorkspaceAI(t, f.ada, f.ws.ID, true, 0).wantStatus(http.StatusOK)
	nlModels[f] = m
}

var aiNLRoleCases = []roleCase{
	{"suggestFilter", authz.ActionRead, func(f *roleFixture, c *client) response {
		nlReady(f)
		return c.send(http.MethodPost, url("tables", f.table.ID.String(), "ai", "filter"), map[string]any{"sentence": "priority above 1"})
	}},
	{"suggestFormula", authz.ActionRead, func(f *roleFixture, c *client) response {
		nlReady(f)
		return c.send(http.MethodPost, url("tables", f.table.ID.String(), "ai", "formula"), map[string]any{"description": "double the priority"})
	}},
	{"previewTableAI", authz.ActionRead, func(f *roleFixture, c *client) response {
		nlReady(f)
		return c.send(http.MethodGet, url("tables", f.table.ID.String(), "ai", "preview")+"?feature=filter", nil)
	}},
}

// okInto checks a 200 answer and reads it.
func okInto(r response, out any) {
	r.t.Helper()
	r.wantStatus(http.StatusOK)
	r.into(out)
}
