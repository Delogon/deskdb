package evalagent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// DefaultResponseCap is the largest answer a tool may send, as the server
// configures it by default (mcp.DefaultMaxResponseBytes).
const DefaultResponseCap = 256 << 10

// Report is the result of one task in one run.
type Report struct {
	Task   string
	Title  string
	Tier   string // "scripted" or "live"
	Skip   string // why the task did not run
	Solved bool
	// Failures says what went wrong when the task is not solved.
	Failures []string
	// ToolCalls is how many tools were called; OverBudget says that it is
	// more than the task allows.
	ToolCalls  int
	OverBudget bool
	// Tokens is the use of the run: as the model reported it (live) or an
	// estimate from the bytes exchanged (scripted).
	Tokens int
	// WrongTools counts calls to tools the task does not expect (live).
	WrongTools int
	// LargestResponse is the biggest tool answer, in bytes.
	LargestResponse int
}

// EstimateTokens estimates the tokens of a text: four bytes to a token,
// rounded up, as the AI layer does when an endpoint reports none.
func EstimateTokens(n int) int { return (n + 3) / 4 }

// ScriptedOptions configures RunScripted.
type ScriptedOptions struct {
	// ResponseCap is the largest answer a tool may send; zero means
	// DefaultResponseCap.
	ResponseCap int
	// Slack is what an answer may be over the cap for the JSON-RPC
	// envelope around the result.
	Slack int
}

// RunScripted replays the reference sequence of the task with caller, then
// judges the outcome in world. It checks each result against its
// expectations, the size of every answer against the cap, the number of
// calls against the budget and the estimate of tokens against the token
// budget.
func RunScripted(ctx context.Context, t Task, caller Caller, w World, opt ScriptedOptions) Report {
	rep := Report{Task: t.ID, Title: t.Title, Tier: "scripted", Skip: t.Skip}
	if t.Skip != "" {
		return rep
	}
	capBytes := opt.ResponseCap
	if capBytes == 0 {
		capBytes = DefaultResponseCap
	}
	slack := opt.Slack
	if slack == 0 {
		slack = 4 << 10
	}
	fail := func(format string, args ...any) {
		rep.Failures = append(rep.Failures, fmt.Sprintf(format, args...))
	}
	before, err := w.Snapshot(ctx)
	if err != nil {
		fail("snapshot before the run: %v", err)
		return rep
	}
	rep.Tokens = EstimateTokens(len(t.Request))
	var calls []Call
	for i, s := range t.Reference {
		args, err := resolve(s.Args, calls)
		if err != nil {
			fail("step %d (%s): %v", i+1, s.Tool, err)
			break
		}
		argMap, _ := args.(map[string]any)
		res, err := caller.Call(ctx, s.Tool, argMap)
		if err != nil {
			fail("step %d (%s): %v", i+1, s.Tool, err)
			break
		}
		calls = append(calls, Call{Tool: s.Tool, Args: argMap, Result: res})
		sent, _ := json.Marshal(argMap)
		rep.Tokens += EstimateTokens(len(sent)) + EstimateTokens(res.Size)
		rep.LargestResponse = max(rep.LargestResponse, res.Size)
		if res.Size > capBytes+slack {
			fail("step %d (%s): the answer is %d bytes, the cap is %d", i+1, s.Tool, res.Size, capBytes)
		}
		switch {
		case s.Error != "":
			if !res.IsError || !strings.Contains(strings.ToLower(res.Text), strings.ToLower(s.Error)) {
				fail("step %d (%s): wanted a tool error containing %q, got %q", i+1, s.Tool, s.Error, shorten(res.Text))
			}
		case res.IsError:
			fail("step %d (%s): the tool failed: %s", i+1, s.Tool, shorten(res.Text))
		}
		for _, f := range checkExpectations(res, s.Expect) {
			fail("step %d (%s): %s", i+1, s.Tool, f)
		}
	}
	rep.ToolCalls = len(calls)
	rep.OverBudget = rep.ToolCalls > t.Budget.ToolCalls
	if rep.OverBudget {
		fail("%d calls, the budget is %d", rep.ToolCalls, t.Budget.ToolCalls)
	}
	if t.Budget.Tokens > 0 && rep.Tokens > t.Budget.Tokens {
		fail("about %d tokens, the budget is %d", rep.Tokens, t.Budget.Tokens)
	}
	rep.Tokens += EstimateTokens(len(t.Answer))
	rep.Failures = append(rep.Failures, Evaluate(ctx, t, calls, t.Answer, before, w)...)
	rep.Solved = len(rep.Failures) == 0
	return rep
}

func shorten(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 160 {
		return s[:160] + "..."
	}
	return s
}
