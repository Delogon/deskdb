# Agent evaluation results

How to read this file: `docs/MCP.md`, "How the tools are evaluated". Each table comes from `make eval-agents` (the live tier) with the date and the model that made it. Compare tables of the same task set only: the set is in `eval/agents/tasks`, and the number of tasks that ran is under each table.

## Baseline

To be recorded at the release checks of the milestone (M6). The build environment of M6-A17 had no model key and no local model, so no live run was made. The scripted tier passes for every task that is not skipped (it runs on every pull request), which shows that the tools can solve the tasks, not that a model finds the way.

Record here, from the job summary or from the output of `make eval-agents`:

| Kind | Model | Date | Solved | Tool calls | Tokens |
|---|---|---|---|---|---|
| Hosted | to be recorded | | | | |
| Local | to be recorded | | | | |

## Skipped tasks

- `20-create-a-table` and `21-delete-records` are skipped while the tools of M6-A16 are not merged: remove `skip` from the task files when they are.
