// Package evalagent measures how well the MCP tools of DeskDB serve an agent.
// It is test and evaluation code: nothing under cmd/deskdb imports it, so it
// is not in the release binary (a test in this package checks that).
//
// A Task is one JSON file under eval/agents/tasks: the request in plain
// words, the capabilities of the token, a budget of tool calls, a reference
// sequence of tool calls and the outcome that counts as solved.
//
// Two tiers use the same tasks:
//
//   - The scripted tier replays the reference sequence through /mcp
//     (RunScripted). It proves the tools can solve each task, within the
//     response caps and the budget, and runs in the normal Go test run
//     (internal/integration, TestAgentEvalScripted). It tests the tools, not
//     a model.
//   - The live tier lets a real model solve the task with the tools (RunLive,
//     make eval-agents) and reports solved or not, tool calls, tokens and
//     wrong-tool picks.
//
// Both judge the end state with Evaluate, so a task means the same thing in
// each. The database is reached through the World interface, which the
// integration test implements with the REST API (a path that does not share
// code with the tools under test).
package evalagent
