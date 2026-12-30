package integration

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/evalagent"
)

// M6-A17: the agent evaluation set. eval/agents/tasks holds the tasks; this
// file runs them. The scripted tier replays each task's reference sequence
// through /mcp on every test run, so the tools are proven to solve every
// task. The live tier (make eval-agents) lets a real model try, and reports.

func loadEvalTasks(t testing.TB) []evalagent.Task {
	t.Helper()
	tasks, err := evalagent.LoadTasks(os.DirFS("../../eval/agents"), "tasks")
	if err != nil {
		t.Fatalf("load the evaluation tasks: %v", err)
	}
	return tasks
}

func TestAgentEvalTasksAreWellFormed(t *testing.T) {
	tasks := loadEvalTasks(t)
	if len(tasks) < 20 {
		t.Errorf("%d tasks, the set should have about 20", len(tasks))
	}
	ran := 0
	for _, task := range tasks {
		if task.Skip == "" {
			ran++
		}
	}
	if ran < 15 {
		t.Errorf("only %d tasks run in the scripted tier", ran)
	}
}

// evalGroups splits the tasks into those that change nothing, which share
// one database, and each task that changes data or has a setup, which gets a
// fresh one. Only
// one test server can use the test database at a time, so every group is a
// subtest and its server is stopped before the next starts.
func evalGroups(tasks []evalagent.Task, run func(t *testing.T, f *agentEval, task evalagent.Task), t *testing.T) {
	var readers []evalagent.Task
	var writers []evalagent.Task
	for _, task := range tasks {
		if task.Skip == "" && task.Outcome.Unchanged && task.Setup == "" {
			readers = append(readers, task)
		} else {
			writers = append(writers, task)
		}
	}
	t.Run("tasks that change nothing", func(t *testing.T) {
		f := newAgentEval(t)
		for _, task := range readers {
			t.Run(task.ID, func(t *testing.T) { run(t, f, task) })
		}
	})
	for _, task := range writers {
		t.Run(task.ID, func(t *testing.T) {
			if task.Skip != "" {
				run(t, nil, task)
				return
			}
			f := newAgentEval(t)
			f.setup(task.Setup)
			run(t, f, task)
		})
	}
}

// TestAgentEvalScripted replays the reference sequence of every task through
// /mcp: it proves that the tools can solve each task, with answers inside the
// response cap and the budget of calls. It tests the tools, not a model.
func TestAgentEvalScripted(t *testing.T) {
	var reports []evalagent.Report
	evalGroups(loadEvalTasks(t), func(t *testing.T, f *agentEval, task evalagent.Task) {
		if task.Skip != "" {
			reports = append(reports, evalagent.Report{Task: task.ID, Skip: task.Skip})
			t.Skip(task.Skip)
		}
		if why := f.unmet(task); why != "" {
			reports = append(reports, evalagent.Report{Task: task.ID, Skip: why})
			t.Skip(why)
		}
		rep := evalagent.RunScripted(context.Background(), task, f.mcpClient(task.Capabilities), f, evalagent.ScriptedOptions{})
		reports = append(reports, rep)
		for _, msg := range rep.Failures {
			t.Error(msg)
		}
	}, t)
	sort.Slice(reports, func(i, j int) bool { return reports[i].Task < reports[j].Task })
	t.Log("\n" + evalagent.Table(reports))
}

// TestAgentEvalScriptedCatchesWhatIsWrong shows that the checks bite: a
// reference that gives the wrong count, and a task that says it changes
// nothing but writes, both fail.
func TestAgentEvalScriptedCatchesWhatIsWrong(t *testing.T) {
	f := newAgentEval(t)
	var count, write evalagent.Task
	for _, task := range loadEvalTasks(t) {
		switch task.ID {
		case "05-count":
			count = task
		case "12-undo-a-create":
			write = task
		}
	}
	ctx := context.Background()

	count.Reference = append([]evalagent.Step(nil), count.Reference...)
	count.Reference[0].Expect = []evalagent.Expectation{{Path: "data.0.count", Equals: 62}}
	if rep := evalagent.RunScripted(ctx, count, f.mcpClient(count.Capabilities), f, evalagent.ScriptedOptions{}); rep.Solved {
		t.Error("a wrong expected count passed")
	}

	write.Outcome = evalagent.Outcome{Unchanged: true}
	write.Reference = write.Reference[:1] // create, and no undo
	rep := evalagent.RunScripted(ctx, write, f.mcpClient(write.Capabilities), f, evalagent.ScriptedOptions{})
	if rep.Solved || !strings.Contains(strings.Join(rep.Failures, " "), "database changed") {
		t.Errorf("a write in a task that allows none: %+v", rep)
	}
}

// TestAgentEvalLive lets a real model try every task: make eval-agents. It
// reports and never fails on an unsolved task (it does not gate anything);
// without DESKDB_EVAL_ENDPOINT it is skipped. DESKDB_EVAL_ONLY limits the
// run to task ids with that prefix, DESKDB_EVAL_SUMMARY names a file the
// table is appended to (the job summary of the nightly run).
func TestAgentEvalLive(t *testing.T) {
	endpoint := os.Getenv("DESKDB_EVAL_ENDPOINT")
	if endpoint == "" {
		t.Skip("DESKDB_EVAL_ENDPOINT is not set: the live tier needs a model endpoint (make eval-agents)")
	}
	model := &evalagent.Model{Endpoint: endpoint, Key: os.Getenv("DESKDB_EVAL_KEY"), Name: os.Getenv("DESKDB_EVAL_MODEL")}
	if model.Name == "" {
		t.Fatal("DESKDB_EVAL_MODEL is not set")
	}
	only := os.Getenv("DESKDB_EVAL_ONLY")
	var tasks []evalagent.Task
	for _, task := range loadEvalTasks(t) {
		if strings.HasPrefix(task.ID, only) {
			tasks = append(tasks, task)
		}
	}
	var reports []evalagent.Report
	evalGroups(tasks, func(t *testing.T, f *agentEval, task evalagent.Task) {
		if task.Skip != "" {
			reports = append(reports, evalagent.Report{Task: task.ID, Skip: task.Skip})
			t.Skip(task.Skip)
		}
		if why := f.unmet(task); why != "" {
			reports = append(reports, evalagent.Report{Task: task.ID, Skip: why})
			t.Skip(why)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		rep := evalagent.RunLive(ctx, task, model, f.mcpClient(task.Capabilities), f)
		reports = append(reports, rep)
		for _, msg := range rep.Failures {
			t.Logf("%s: %s", task.ID, msg) // reported, not a failure
		}
	}, t)
	sort.Slice(reports, func(i, j int) bool { return reports[i].Task < reports[j].Task })
	table := evalagent.Table(reports)
	header := fmt.Sprintf("### Agent evaluation, live tier\n\nModel `%s`, %s.\n\n", model.Name, time.Now().UTC().Format("2006-01-02"))
	t.Log("\n" + header + table)
	if path := os.Getenv("DESKDB_EVAL_SUMMARY"); path != "" {
		file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = file.Close() }()
		if _, err := file.WriteString(header + table); err != nil {
			t.Fatal(err)
		}
	}
}
