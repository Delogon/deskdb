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

Tasks 24 to 28 and the base Telemetry of the fixture (a time series of readings, a tree of departments, a network of stations, a large table of events) were added with M7. The scripted tier solves tasks 24 to 27 with 1 to 2 tool calls each (reference sequence: a bucketed `deskdb_aggregate`; a query and `deskdb_traverse` for "everything below" and for a shortest path; one `deskdb_aggregate` for the count on a large table). No live run is recorded yet: the build environment had no model. Record the live scores of tasks 24 to 28 next to the M6 table above at the release checks.

| Kind | Model | Date | Solved of 24 to 28 | Tool calls | Tokens |
|---|---|---|---|---|---|
| Hosted | to be recorded | | | | |
| Local | to be recorded | | | | |

## Skipped tasks

- 28-summary-table needs summary tables (M7-D14): its fixture table and reference sequence are added when D14 is merged.
- The two search-by-meaning tasks wait for M7-D16 in the integration branch.
