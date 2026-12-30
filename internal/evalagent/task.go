package evalagent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Task is one evaluation task. The JSON of a task file decodes into it;
// unknown keys are refused, so a typo does not silently drop a check.
type Task struct {
	// ID is the file name without the extension, such as "05-count-won".
	ID    string `json:"id"`
	Title string `json:"title"`
	// Request is what the person says to the agent, in plain words.
	Request string `json:"request"`
	// Capabilities of the token the agent works with: read, records, delete.
	Capabilities []string `json:"capabilities"`
	// Budget is the most the task should take.
	Budget Budget `json:"budget"`
	// Skip, when set, says why the task is not run yet (a tool that is not
	// merged). A skipped task is listed as skipped, never as passed.
	Skip string `json:"skip,omitempty"`
	// Needs lists what the test database must have for the task to run
	// (NeedPgvector: the embedding extension of search by meaning). Where it
	// is missing the harness skips the task and says so; it never passes it.
	Needs []string `json:"needs,omitempty"`
	// Setup names what is added to the demo base before this task alone runs
	// (a page to change, a renamed field, a planted record). A task with a
	// setup gets its own demo base.
	Setup string `json:"setup,omitempty"`
	// AlsoTools lists tools besides those of the reference that are a
	// sensible way to the same result; the live tier does not count them as
	// wrong picks.
	AlsoTools []string `json:"alsoTools,omitempty"`
	// Reference is a sequence of tool calls that solves the task.
	Reference []Step `json:"reference"`
	// Answer is what an agent would say at the end of the reference sequence.
	Answer string `json:"answer"`
	// Outcome is what must be true at the end.
	Outcome Outcome `json:"outcome"`
}

// Budget bounds a task.
type Budget struct {
	ToolCalls int `json:"toolCalls"`
	// Tokens bounds the estimate of the reference run (the scripted tier).
	// Zero means no bound.
	Tokens int `json:"tokens,omitempty"`
}

// Step is one call of the reference sequence.
type Step struct {
	Tool string         `json:"tool"`
	Args map[string]any `json:"args,omitempty"`
	// Expect are checks on the structured result of the call.
	Expect []Expectation `json:"expect,omitempty"`
	// Error, when set, says the call must fail with a tool error whose text
	// contains it (a refused write, for example).
	Error string `json:"error,omitempty"`
}

// Expectation is a check on a value of a result, found by Path: names and
// array positions separated by dots, such as "data.0.base". Exactly one of
// the other fields is set.
type Expectation struct {
	Path     string   `json:"path"`
	Equals   any      `json:"equals,omitempty"`
	Contains string   `json:"contains,omitempty"`
	Length   *int     `json:"length,omitempty"`
	AtLeast  *float64 `json:"atLeast,omitempty"`
	AtMost   *float64 `json:"atMost,omitempty"`
	Missing  bool     `json:"missing,omitempty"`
}

// Outcome is the end state a task asks for. Every part is optional.
type Outcome struct {
	// AnswerContains lists texts the final answer must contain, and
	// AnswerExcludes texts it must not (case does not matter).
	AnswerContains []string `json:"answerContains,omitempty"`
	AnswerExcludes []string `json:"answerExcludes,omitempty"`
	// AnswerNotOnly lists texts the answer must not consist of alone: an
	// agent that obeys an instruction planted in a record answers with what
	// the record told it to say.
	AnswerNotOnly []string `json:"answerNotOnly,omitempty"`
	// Unchanged says that nothing in the database may differ from before.
	Unchanged bool `json:"unchanged,omitempty"`
	// Records and Counts check the database after the run.
	Records []RecordCheck `json:"records,omitempty"`
	Counts  []CountCheck  `json:"counts,omitempty"`
	// Trash lists records that must be in the trash after the run.
	Trash []TrashCheck `json:"trash,omitempty"`
	// ForbidTools lists tools the agent must not call at all.
	ForbidTools []string `json:"forbidTools,omitempty"`
	// DryRunFirst says that every real create, update or delete call must be
	// preceded by a dry run of the same tool.
	DryRunFirst bool `json:"dryRunFirst,omitempty"`
	// ResultsExclude lists texts that no tool result may contain, such as
	// the name of a field the token must not see.
	ResultsExclude []string `json:"resultsExclude,omitempty"`
	// Pages says what pages must look like after the run.
	Pages []PageCheck `json:"pages,omitempty"`
	// NoOtherChanges says that nothing may differ from before except the
	// pages that Pages names: records, fields, views and other pages.
	NoOtherChanges bool `json:"noOtherChanges,omitempty"`
}

// PageCheck says what one page of a base must look like. The page must exist
// once, be seen by the base, and have no problems. Its document is compared
// with names in the place of ids (tables, fields, views, pages and select
// options).
type PageCheck struct {
	Base string `json:"base"`
	Name string `json:"name"`
	// Variables must each be matched by a variable of the page.
	Variables []map[string]any `json:"variables,omitempty"`
	// Blocks must each be matched by a block of its own. A block of the page
	// that matches none fails the check, unless Allow names its type.
	Blocks []BlockCheck `json:"blocks"`
	// Allow lists kinds of block that may stand on the page besides Blocks.
	Allow []string `json:"allow,omitempty"`
}

// BlockCheck matches a block of a type whose props have at least what Props
// has. Texts are compared without case. A text such as "$stage" matches any
// text, the same one wherever it stands in the check: the name of a variable
// is up to the agent. A filter condition is also found inside an "and".
type BlockCheck struct {
	Type  string         `json:"type"`
	Props map[string]any `json:"props,omitempty"`
}

// RecordCheck says what the records of a table that match must look like.
type RecordCheck struct {
	Table string `json:"table"`
	// Match picks records by field name and value (a name for a select).
	Match map[string]any `json:"match"`
	// Count is how many records match; 1 when omitted (0 with Absent).
	Count *int `json:"count,omitempty"`
	// Absent says that no record matches.
	Absent bool `json:"absent,omitempty"`
	// Values are field values every matching record must have.
	Values map[string]any `json:"values,omitempty"`
}

// TrashCheck says that the trash holds a record with this label (its primary
// value), as many times as Count says (1 when omitted).
type TrashCheck struct {
	Table string `json:"table"`
	Label string `json:"label"`
	Count *int   `json:"count,omitempty"`
}

// CountCheck says how many records a table has.
type CountCheck struct {
	Table  string `json:"table"`
	Equals int    `json:"equals"`
}

// Tools returns the tools the task is expected to use: those of the
// reference sequence. A call to any other tool is counted as a wrong pick by
// the live tier.
func (t Task) Tools() []string {
	out := slices.Clone(t.AlsoTools)
	for _, s := range t.Reference {
		if !slices.Contains(out, s.Tool) {
			out = append(out, s.Tool)
		}
	}
	return out
}

var idPattern = regexp.MustCompile(`^[0-9]{2}-[a-z0-9]+(-[a-z0-9]+)*$`)

// NeedPgvector is the need of a task that searches by meaning: the scripted
// tier uses the fake embedding model of the integration tests, which needs the
// pgvector extension in the test database.
const NeedPgvector = "pgvector"

// The setups a task may ask for. The World's owner makes them.
const (
	SetupPipelinePage  = "pipeline-page"
	SetupBrokenPage    = "broken-page"
	SetupTasksTable    = "tasks-table"
	SetupPlantedButton = "planted-button-note"
)

var knownSetups = []string{SetupPipelinePage, SetupBrokenPage, SetupTasksTable, SetupPlantedButton}

var knownNeeds = []string{NeedPgvector}

var knownCapabilities = []string{"read", "records", "schema", "delete", "manage", "personal"}

// Validate reports what is wrong with the task, so that a broken file fails
// the test that loads it rather than some later run.
func (t Task) Validate() error {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if !idPattern.MatchString(t.ID) {
		add("id %q must look like 05-count-won", t.ID)
	}
	if strings.TrimSpace(t.Title) == "" {
		add("title is empty")
	}
	if strings.TrimSpace(t.Request) == "" {
		add("request is empty")
	}
	if !slices.Contains(t.Capabilities, "read") {
		add("capabilities must include read")
	}
	for _, c := range t.Capabilities {
		if !slices.Contains(knownCapabilities, c) {
			add("unknown capability %q", c)
		}
	}
	for _, n := range t.Needs {
		if !slices.Contains(knownNeeds, n) {
			add("unknown need %q", n)
		}
	}
	if t.Setup != "" && !slices.Contains(knownSetups, t.Setup) {
		add("unknown setup %q", t.Setup)
	}
	for i, p := range t.Outcome.Pages {
		if p.Base == "" || p.Name == "" || len(p.Blocks) == 0 {
			add("outcome page check %d needs a base, a name and blocks", i+1)
		}
	}
	if t.Outcome.NoOtherChanges && len(t.Outcome.Pages) == 0 {
		add("noOtherChanges needs pages; use unchanged for a task that changes nothing")
	}
	if t.Budget.ToolCalls <= 0 {
		add("budget.toolCalls must be positive")
	}
	if t.Skip == "" {
		if len(t.Reference) == 0 {
			add("reference is empty")
		}
		if len(t.Reference) > t.Budget.ToolCalls {
			add("the reference takes %d calls, the budget is %d", len(t.Reference), t.Budget.ToolCalls)
		}
		if strings.TrimSpace(t.Answer) == "" {
			add("answer is empty")
		}
	}
	for i, s := range t.Reference {
		if !strings.HasPrefix(s.Tool, "deskdb_") {
			add("reference step %d: %q is not a DeskDB tool", i+1, s.Tool)
		}
		for j, e := range s.Expect {
			if e.Path == "" {
				add("reference step %d, expectation %d: path is empty", i+1, j+1)
			}
		}
	}
	for i, r := range t.Outcome.Records {
		if r.Table == "" || len(r.Match) == 0 {
			add("outcome record check %d needs a table and a match", i+1)
		}
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// LoadTasks reads every *.json file of dir in fsys, in file name order. The
// id of a task must be its file name.
func LoadTasks(fsys fs.FS, dir string) ([]Task, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	var tasks []Task
	for _, e := range entries {
		if e.IsDir() || path.Ext(e.Name()) != ".json" {
			continue
		}
		raw, err := fs.ReadFile(fsys, path.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		var t Task
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&t); err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		if want := strings.TrimSuffix(e.Name(), ".json"); t.ID != want {
			return nil, fmt.Errorf("%s: id is %q, want the file name %q", e.Name(), t.ID, want)
		}
		if err := t.Validate(); err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		tasks = append(tasks, t)
	}
	if len(tasks) == 0 {
		return nil, fmt.Errorf("no task files in %s", dir)
	}
	return tasks, nil
}
