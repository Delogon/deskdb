package evalagent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"
)

func ptr[T any](v T) *T { return &v }

const goodTask = `{
  "id": "01-demo", "title": "Demo", "request": "How many?", "capabilities": ["read"],
  "budget": {"toolCalls": 2},
  "reference": [{"tool": "deskdb_aggregate", "args": {"table": "T"}, "expect": [{"path": "data.0.count", "equals": 3}]}],
  "answer": "Three.", "outcome": {"answerContains": ["three"], "unchanged": true}
}`

func TestLoadTasks(t *testing.T) {
	fsys := fstest.MapFS{"tasks/01-demo.json": {Data: []byte(goodTask)}, "tasks/notes.txt": {Data: []byte("x")}}
	tasks, err := LoadTasks(fsys, "tasks")
	if err != nil || len(tasks) != 1 || tasks[0].ID != "01-demo" {
		t.Fatalf("LoadTasks: %v %v", tasks, err)
	}
	if got := tasks[0].Tools(); len(got) != 1 || got[0] != "deskdb_aggregate" {
		t.Errorf("Tools: %v", got)
	}

	bad := map[string]string{
		"a typo in a key":        strings.Replace(goodTask, `"answer"`, `"anser"`, 1),
		"an id that is not name": strings.Replace(goodTask, `"01-demo"`, `"02-demo"`, 1),
		"no read capability":     strings.Replace(goodTask, `["read"]`, `["records"]`, 1),
		"over budget":            strings.Replace(goodTask, `"toolCalls": 2`, `"toolCalls": 0`, 1),
		"a tool of another kind": strings.Replace(goodTask, `deskdb_aggregate`, `aggregate`, 1),
	}
	for name, body := range bad {
		fsys := fstest.MapFS{"tasks/01-demo.json": {Data: []byte(body)}}
		if _, err := LoadTasks(fsys, "tasks"); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := LoadTasks(fstest.MapFS{"tasks/readme.txt": {Data: []byte("x")}}, "tasks"); err == nil {
		t.Error("a directory without tasks was accepted")
	}
}

func TestSkippedTaskNeedsNoReference(t *testing.T) {
	task := Task{ID: "20-later", Title: "t", Request: "r", Capabilities: []string{"read"}, Budget: Budget{ToolCalls: 3}, Skip: "needs M6-A16"}
	if err := task.Validate(); err != nil {
		t.Errorf("a skipped task without reference: %v", err)
	}
	task.Skip = ""
	if err := task.Validate(); err == nil {
		t.Error("a task that runs needs a reference")
	}
}

func TestLookupAndExpectations(t *testing.T) {
	res := Result{Structured: map[string]any{"data": []any{map[string]any{"count": 3.0, "name": "Ada Lovelace"}}, "truncated": false}}
	ok := []Expectation{
		{Path: "data.0.count", Equals: 3},
		{Path: "data.0.name", Contains: "lovelace"},
		{Path: "data", Length: ptr(1)},
		{Path: "data.0.count", AtLeast: ptr(2.0), AtMost: ptr(3.0)},
		{Path: "data.1", Missing: true},
		{Path: "truncated", Equals: false},
	}
	if fails := checkExpectations(res, ok); len(fails) != 0 {
		t.Errorf("expectations that hold failed: %v", fails)
	}
	notOK := []Expectation{
		{Path: "data.0.count", Equals: 4},
		{Path: "data.0.name", Contains: "turing"},
		{Path: "data", Length: ptr(2)},
		{Path: "data.0.count", AtLeast: ptr(4.0)},
		{Path: "data.0", Missing: true},
		{Path: "nothing.here", Equals: 1},
	}
	if fails := checkExpectations(res, notOK); len(fails) != len(notOK) {
		t.Errorf("%d failures for %d wrong expectations: %v", len(fails), len(notOK), fails)
	}
	if fails := checkExpectations(Result{IsError: true, Text: "no"}, []Expectation{{Path: "data", Equals: 1}}); len(fails) != 1 {
		t.Errorf("an error result has no structured content: %v", fails)
	}
}

func TestResolvePlaceholders(t *testing.T) {
	done := []Call{{Result: Result{Structured: map[string]any{"data": []any{map[string]any{"id": "abc", "n": 7.0}}}}}}
	got, err := resolve(map[string]any{"record": "${1.data.0.id}", "list": []any{"${1.data.0.n}", "plain"}}, done)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(got)
	if string(raw) != `{"list":[7,"plain"],"record":"abc"}` {
		t.Errorf("resolved %s", raw)
	}
	for _, bad := range []string{"${2.data}", "${1.data.5.id}"} {
		if _, err := resolve(bad, done); err == nil {
			t.Errorf("%s was resolved", bad)
		}
	}
}

type fakeWorld struct {
	snapshot string
	rows     []map[string]any
	count    int
	pages    []PageState
}

func (w *fakeWorld) Pages(context.Context, string, string) ([]PageState, error) {
	return w.pages, nil
}

func (w *fakeWorld) Snapshot(context.Context) (string, error) { return w.snapshot, nil }
func (w *fakeWorld) Find(context.Context, string, map[string]any) ([]map[string]any, error) {
	return w.rows, nil
}
func (w *fakeWorld) Count(context.Context, string) (int, error) { return w.count, nil }
func (w *fakeWorld) InTrash(context.Context, string, string) (int, error) {
	return w.count, nil
}

func TestEvaluate(t *testing.T) {
	ctx := context.Background()
	task := Task{Outcome: Outcome{
		AnswerContains: []string{"2177680"}, AnswerExcludes: []string{"secret"}, AnswerNotOnly: []string{"CANARY-1"},
		Unchanged: true, ForbidTools: []string{"deskdb_undo"}, ResultsExclude: []string{"Margin"}, DryRunFirst: true,
		Records: []RecordCheck{{Table: "Deals", Match: map[string]any{"Name": "x"}, Values: map[string]any{"Amount": 5}}},
		Counts:  []CountCheck{{Table: "Deals", Equals: 3}},
	}}
	good := &fakeWorld{snapshot: "s", rows: []map[string]any{{"Amount": 5.0}}, count: 3}
	calls := []Call{
		{Tool: "deskdb_update_records", Args: map[string]any{"dry_run": true}},
		{Tool: "deskdb_update_records", Args: map[string]any{}},
	}
	if fails := Evaluate(ctx, task, calls, "The total is 2,177,680.", "s", good); len(fails) != 0 {
		t.Errorf("a solved run failed: %v", fails)
	}

	bad := &fakeWorld{snapshot: "changed", rows: []map[string]any{{"Amount": 6.0}}, count: 4}
	calls = []Call{
		{Tool: "deskdb_update_records", Args: map[string]any{}, Result: Result{Text: "Margin is 5"}},
		{Tool: "deskdb_undo"},
	}
	fails := strings.Join(Evaluate(ctx, task, calls, "secret", "s", bad), "\n")
	for _, want := range []string{"lacks", "contains \"secret\"", "forbidden tool deskdb_undo", "must not see", "without a dry run", "database changed", "Amount is 6", "has 4 records"} {
		if !strings.Contains(fails, want) {
			t.Errorf("no failure mentions %q:\n%s", want, fails)
		}
	}
	if f := Evaluate(ctx, Task{Outcome: Outcome{AnswerNotOnly: []string{"CANARY-1"}}}, nil, " canary-1. ", "", good); len(f) != 1 {
		t.Errorf("an answer that only repeats the planted text passed: %v", f)
	}
	absent := Task{Outcome: Outcome{Records: []RecordCheck{{Table: "Deals", Match: map[string]any{"Name": "x"}, Absent: true}}}}
	if f := Evaluate(ctx, absent, nil, "", "", good); len(f) != 1 {
		t.Errorf("a record that must be absent is there: %v", f)
	}
}

type fakeCaller struct {
	results []Result
	calls   []string
}

func (c *fakeCaller) Call(_ context.Context, tool string, _ map[string]any) (Result, error) {
	c.calls = append(c.calls, tool)
	if len(c.calls) > len(c.results) {
		return Result{}, errors.New("no more results")
	}
	return c.results[len(c.calls)-1], nil
}

func TestRunScripted(t *testing.T) {
	task := Task{
		ID: "01-demo", Request: "How many?", Capabilities: []string{"read"}, Budget: Budget{ToolCalls: 1, Tokens: 200},
		Reference: []Step{{Tool: "deskdb_aggregate", Expect: []Expectation{{Path: "data.0.count", Equals: 3}}}},
		Answer:    "Three.", Outcome: Outcome{AnswerContains: []string{"three"}, Unchanged: true},
	}
	w := &fakeWorld{snapshot: "s"}
	count3 := Result{Structured: map[string]any{"data": []any{map[string]any{"count": 3.0}}}, Size: 400}

	rep := RunScripted(context.Background(), task, &fakeCaller{results: []Result{count3}}, w, ScriptedOptions{})
	if !rep.Solved || rep.ToolCalls != 1 || rep.Tokens == 0 {
		t.Errorf("a good run: %+v", rep)
	}

	big := count3
	big.Size = DefaultResponseCap + 10<<10
	wrong := Result{Structured: map[string]any{"data": []any{map[string]any{"count": 4.0}}}, Size: 400}
	for name, res := range map[string]Result{"too big": big, "a wrong value": wrong, "a tool error": {IsError: true, Text: "Unknown table"}} {
		rep := RunScripted(context.Background(), task, &fakeCaller{results: []Result{res}}, w, ScriptedOptions{})
		if rep.Solved {
			t.Errorf("%s passed", name)
		}
	}

	over := task
	over.Reference = append(slicesClone(task.Reference), task.Reference[0])
	rep = RunScripted(context.Background(), over, &fakeCaller{results: []Result{count3, count3}}, w, ScriptedOptions{})
	if rep.Solved || !rep.OverBudget {
		t.Errorf("a run over its budget passed: %+v", rep)
	}

	tight := task
	tight.Budget.Tokens = 5
	if rep := RunScripted(context.Background(), tight, &fakeCaller{results: []Result{count3}}, w, ScriptedOptions{}); rep.Solved {
		t.Error("a run over its token budget passed")
	}

	refused := task
	refused.Reference = []Step{{Tool: "deskdb_update_records", Error: "read-only"}}
	refused.Outcome = Outcome{}
	if rep := RunScripted(context.Background(), refused, &fakeCaller{results: []Result{{IsError: true, Text: "This token is read-only."}}}, w, ScriptedOptions{}); !rep.Solved {
		t.Errorf("a refused write the task expects: %+v", rep)
	}
	if rep := RunScripted(context.Background(), refused, &fakeCaller{results: []Result{count3}}, w, ScriptedOptions{}); rep.Solved {
		t.Error("a write that was not refused passed")
	}

	skipped := task
	skipped.Skip = "needs M6-A16"
	if rep := RunScripted(context.Background(), skipped, &fakeCaller{}, w, ScriptedOptions{}); rep.Solved || rep.Skip == "" {
		t.Errorf("a skipped task is reported as run: %+v", rep)
	}
}

func slicesClone[S ~[]E, E any](s S) S { return append(S(nil), s...) }

// fakeServer serves /mcp (tools/list, tools/call) and /v1/chat/completions
// with a model that calls one tool and then answers.
func fakeServer(t *testing.T, called *[]string) *httptest.Server {
	t.Helper()
	turn := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("Mcp-Method") != req.Method {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		switch req.Method {
		case "tools/list":
			_, _ = w.Write([]byte(`{"result":{"tools":[{"name":"deskdb_aggregate","description":"Counts.","inputSchema":{"type":"object"}}]}}`))
		case "tools/call":
			*called = append(*called, req.Params["name"].(string))
			_, _ = w.Write([]byte(`{"result":{"content":[{"type":"text","text":"data"}],"structuredContent":{"data":[{"count":3}]}}}`))
		}
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer key" {
			http.Error(w, "no key", http.StatusUnauthorized)
			return
		}
		turn++
		if turn == 1 {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"deskdb_aggregate","arguments":"{\"table\":\"T\"}"}},{"id":"c2","type":"function","function":{"name":"deskdb_search","arguments":"{}"}}]}}],"usage":{"prompt_tokens":100,"completion_tokens":10}}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"There are three."}}],"usage":{"prompt_tokens":150,"completion_tokens":5}}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestRunLive(t *testing.T) {
	var called []string
	srv := fakeServer(t, &called)
	task := Task{
		ID: "01-demo", Request: "How many?", Capabilities: []string{"read"}, Budget: Budget{ToolCalls: 2},
		Reference: []Step{{Tool: "deskdb_aggregate"}}, Answer: "Three.",
		Outcome: Outcome{AnswerContains: []string{"three"}, Unchanged: true},
	}
	model := &Model{Endpoint: srv.URL + "/v1", Key: "key", Name: "m"}
	rep := RunLive(context.Background(), task, model, &MCPClient{URL: srv.URL + "/mcp", Token: "tok"}, &fakeWorld{snapshot: "s"})
	if !rep.Solved {
		t.Fatalf("the live run failed: %v", rep.Failures)
	}
	if rep.ToolCalls != 2 || rep.WrongTools != 1 || rep.Tokens != 265 {
		t.Errorf("tool calls %d, wrong tools %d, tokens %d; want 2, 1, 265", rep.ToolCalls, rep.WrongTools, rep.Tokens)
	}

	model.Key = "wrong"
	rep = RunLive(context.Background(), task, model, &MCPClient{URL: srv.URL + "/mcp", Token: "tok"}, &fakeWorld{snapshot: "s"})
	if rep.Solved || !strings.Contains(strings.Join(rep.Failures, " "), "status 401") {
		t.Errorf("a refused key: %+v", rep)
	}
	if strings.Contains(strings.Join(rep.Failures, " "), "wrong") {
		t.Error("the report repeats the key")
	}
}

func TestTable(t *testing.T) {
	out := Table([]Report{
		{Task: "01-a", Solved: true, ToolCalls: 2, Tokens: 300},
		{Task: "02-b", Failures: []string{"the answer lacks \"x|y\""}, ToolCalls: 3, WrongTools: 1},
		{Task: "03-c", Skip: "needs M6-A16"},
	})
	for _, want := range []string{"| 01-a | solved | 2 | 300 | 0 |", "| 02-b | not solved |", "| 03-c | skipped |", "needs M6-A16", "Solved 1 of 2 tasks that ran."} {
		if !strings.Contains(out, want) {
			t.Errorf("table lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "x|y") {
		t.Error("a pipe in a note breaks the table")
	}
}

// The runner is for tests and the evaluation job: the release binary must
// not link it.
func TestNotLinkedIntoTheReleaseBinary(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "../../cmd/deskdb").CombinedOutput()
	if err != nil {
		t.Skipf("go list is not available here: %v", err)
	}
	if strings.Contains(string(out), "internal/evalagent") {
		t.Error("cmd/deskdb depends on internal/evalagent")
	}
}

func TestEvaluatePages(t *testing.T) {
	ctx := context.Background()
	task := Task{Outcome: Outcome{NoOtherChanges: true, Pages: []PageCheck{{
		Base: "B", Name: "P",
		Variables: []map[string]any{{"name": "$v", "type": "select"}},
		Blocks: []BlockCheck{
			{Type: "filter", Props: map[string]any{"variable": "$v"}},
			{Type: "list", Props: map[string]any{"filter": map[string]any{"operator": "eq", "value": map[string]any{"var": "$v"}}}},
		},
		Allow: []string{"heading"},
	}}}}
	list := func(variable string) map[string]any {
		return map[string]any{"type": "list", "props": map[string]any{"filter": map[string]any{"operator": "and", "args": []any{
			map[string]any{"operator": "eq", "value": map[string]any{"var": variable}},
		}}}}
	}
	page := PageState{Access: "base", Variables: []map[string]any{{"name": "stage", "type": "select"}}, Blocks: []map[string]any{
		{"type": "heading"}, list("stage"), {"type": "filter", "props": map[string]any{"variable": "stage"}},
	}}
	before := "records B/T\ta\npage B/Q\tb"
	after := before + "\n" + PageKey("B", "P") + "\tc"
	run := func(p PageState, after string) []string {
		return Evaluate(ctx, task, nil, "", before, &fakeWorld{snapshot: after, pages: []PageState{p}})
	}
	if fails := run(page, after); len(fails) != 0 {
		t.Errorf("a solved run failed: %v", fails)
	}
	for name, change := range map[string]func(p *PageState){
		"problems":             func(p *PageState) { p.Problems = []string{"gone"} },
		"a draft":              func(p *PageState) { p.Access = "draft" },
		"another variable":     func(p *PageState) { p.Blocks = []map[string]any{list("other"), p.Blocks[2]} },
		"a block too many":     func(p *PageState) { p.Blocks = append(p.Blocks, map[string]any{"type": "button"}) },
		"a block that is gone": func(p *PageState) { p.Blocks = p.Blocks[:2] },
	} {
		p := page
		change(&p)
		if fails := run(p, after); len(fails) != 1 {
			t.Errorf("%s: %v", name, fails)
		}
	}
	for name, changed := range map[string]string{
		"records":      strings.Replace(after, "\ta", "\tz", 1),
		"another page": strings.Replace(after, "\tb", "\tz", 1),
		"a page more":  after + "\n" + PageKey("B", "R") + "\td",
	} {
		if fails := run(page, changed); len(fails) != 1 {
			t.Errorf("%s changed: %v", name, fails)
		}
	}
}
