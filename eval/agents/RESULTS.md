# Agent evaluation results

How to read this file: `docs/MCP.md`, "How the tools are evaluated". Each table comes from `make eval-agents` (the live tier) with the date and the model that made it. Compare tables of the same task set only: the set is in `eval/agents/tasks`, and the number of tasks that ran is under each table.

## Baseline

To be recorded at the release checks of the milestone (M6). The build environment of M6-A17 had no model key and no local model, so no live run was made. The scripted tier passes for every task that is not skipped (it runs on every pull request), which shows that the tools can solve the tasks, not that a model finds the way.

Record here, from the job summary or from the output of `make eval-agents`:

| Kind | Model | Date | Solved | Tool calls | Tokens |
|---|---|---|---|---|---|
| Hosted | to be recorded | | | | |
| Local | to be recorded | | | | |

## Data shapes (M7-D18)

Tasks 24 to 30 and the base Telemetry of the fixture (a time series of readings, a tree of departments, a network of stations, a large table of events) were added with M7. The scripted tier solves tasks 24 to 27 with 1 to 2 tool calls each (reference sequence: a bucketed `deskdb_aggregate`; a query and `deskdb_traverse` for "everything below" and for a shortest path; one `deskdb_aggregate` for the count on a large table). Task 28 asks a summary table (a daily summary of the readings in Telemetry: `deskdb_describe_base` shows it is current, one sorted `deskdb_query_records` finds the highest daily average). Tasks 29 and 30 search the tickets of Telemetry by meaning and by words and meaning together (`deskdb_search` with `mode`); they use the fake embedding model of the integration tests (a hashed bag of words, no provider), so the scripted tier needs the pgvector extension in the test database and the tasks carry `"needs": ["pgvector"]`: without it they are reported as skipped, never as passed. CI runs them in the go-pgvector job. In the live tier the same fake model answers the embeddings, so a live run tests the choice of mode, not the quality of a real model. No live run is recorded yet: the build environment had no model. Record the live scores of tasks 24 to 30 next to the M6 table above at the release checks.

| Kind | Model | Date | Solved of 24 to 30 | Tool calls | Tokens |
|---|---|---|---|---|---|
| Hosted | to be recorded | | | | |
| Local | to be recorded | | | | |

## Pages (M8-P10)

Task 31 builds a page with a heading and a filtered view: the blocks, the schema, a dry run, the page. The scripted tier solves it with 6 calls. No live run is recorded yet.

## Skipped tasks

- 29-search-by-meaning and 30-search-hybrid are skipped, and listed as skipped, where the test database has no pgvector (`needs`).
