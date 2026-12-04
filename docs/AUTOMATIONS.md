# Automations

Status: milestone M3, issue #50 (engine, triggers, conditions and record
actions). The visual builder, the outbound actions (email, URL, in-app
notification), the webhook trigger and failure alerts follow in #54 on top of
this engine. Automations are not limited in the open edition.

An automation belongs to a base. It has **one trigger**, optional
**conditions**, and an ordered list of **actions**. When the trigger fires
and the conditions hold, the actions run one after the other, as the
automation's **owner**.

## The API

| Endpoint | |
|---|---|
| `GET /bases/{baseId}/automations` | List a base's automations |
| `POST /bases/{baseId}/automations` | Create one (`201`) |
| `GET /automations/{id}` | Read one |
| `PATCH /automations/{id}` | Change it, turn it on (`"enabled": true`) or off |
| `DELETE /automations/{id}` | Delete it with its run history (`204`) |
| `GET /automations/{id}/runs?limit=&cursor=` | Its runs, newest first |

Every endpoint checks `automations.manage`, which editors, admins and owners
have (docs/PERMISSIONS.md). A new automation is off unless `enabled` is true.

```json
{
  "name": "Log finished tasks",
  "enabled": true,
  "trigger": {"type": "record.updated", "tableId": "…tasks…", "fieldIds": ["…status…"]},
  "conditions": {"operator": "eq", "fieldId": "…status…", "value": "Done"},
  "actions": [
    {"type": "record.create", "tableId": "…log…", "values": {
      "…title…": {"ref": "trigger.record.values.…name…"},
      "…note…":  {"template": "{{trigger.record.values.…name…}} was {{trigger.previous.values.…status…}}"}
    }},
    {"type": "record.update", "tableId": "…tasks…", "recordId": {"ref": "trigger.record.id"},
     "values": {"…logged…": {"value": true}}}
  ],
  "loopLimit": 0
}
```

## Triggers

| Type | Settings | Fires when |
|---|---|---|
| `record.created` | `tableId` | A record is created: in the app, through the API, an import or a form, or restored from the trash. |
| `record.updated` | `tableId`, optional `fieldIds` | A record's values change, links included. With `fieldIds`, only when one of those fields changed. A write that changes nothing fires nothing. |
| `record.deleted` | `tableId` | A record is deleted (moved to the trash). |
| `form.submitted` | `viewId` (a shared form) | The form is submitted, in the app or through its public link. `tableId` is filled in from the form. |
| `schedule` | `schedule: {cron, timeZone}` or `schedule: {intervalMinutes}` | A five-field cron expression comes due, read as wall-clock time in the IANA time zone (default UTC), or every 5 minutes to 30 days. |

Record and form triggers are told about every write inside the transaction
that makes it (the records module's write hook, `records.Service.SetWriteHook`),
and queue their runs in that transaction: a run exists exactly when the change
that fired it commits, and one run is queued for each record a write touched,
at most 10,000 per write. The scheduler looks for due schedules every minute;
runs missed while the server was down are made up once. The next time is
shown as `nextRunAt`.

## Conditions

Conditions are a filter in the format saved views use (`docs/API.md`,
"Filters and sorts"), on the trigger's table. They are checked when the run
starts, against the record as it is then, read as the owner. A run whose
record does not match ends `skipped`. Conditions need a trigger whose record
still exists when the run starts: `record.created`, `record.updated` and
`form.submitted`. An empty group (`{"operator": "and", "args": []}`) removes
the conditions.

## Actions

| Type | Settings | Does |
|---|---|---|
| `record.create` | `tableId`, `values` | Creates a record in a table of the same base. |
| `record.update` | `tableId`, `recordId`, `values` | Changes the given values of one record. |
| `record.delete` | `tableId`, `recordId` | Moves one record to the trash. |

`values` maps field ids to values. At most 25 actions run per run, each in its
own transaction: a later step that fails does not undo an earlier one. The
first failing step ends the run.

### Values and references

Each value is one of:

- `{"value": …}`: a fixed value, as the records API takes it. Checked when
  the automation is saved.
- `{"ref": "path"}`: data of the run.
- `{"template": "text {{path}} text"}`: text with references filled in. A
  list shows its items separated by commas; a number or anything else shows
  as JSON.

| Path | |
|---|---|
| `trigger.type`, `trigger.firedAt` | Every trigger |
| `trigger.record.id`, `trigger.record.values.<fieldId>`, `trigger.record.createdAt` | Record and form triggers: the record as the run read it. For `record.deleted`, the values it had. |
| `trigger.tableId` | Record and form triggers |
| `trigger.previous.values.<fieldId>`, `trigger.changedFieldIds` | `record.updated`: the values before the change, and which fields changed |
| `trigger.viewId` | `form.submitted` |
| `trigger.scheduledAt` | `schedule` |
| `steps.<n>.record.id`, `steps.<n>.record.values.<fieldId>` | The record an earlier `record.create` or `record.update` step wrote (steps count from 0) |
| `steps.<n>.recordId` | The record an earlier `record.delete` step deleted |

References are checked when the automation is saved: a step may refer only to
the steps before it, and a field must exist. A path that leads to nothing at
run time is an empty value.

## Validation and schema drift

An automation is checked against the base when it is created, whenever its
trigger, conditions, actions or loop limit change, when it is turned on, and
again when each run starts. A run of an automation that no longer fits the
base, because a table or field it names was deleted, fails with the reason and
runs no step. Renaming it or turning it off works even then.

## Owner and permissions

A run acts as the automation's owner, with the owner's role at the time of
the run: whatever the owner may not do, the run may not do. Whoever creates an
automation, changes what it does, or turns it on becomes its owner, so an
automation never acts with more rights than the last person who set it up.
Before running, the owner must still be a member whose role allows
`automations.manage`; otherwise the run fails and says so. Writes appear in the
record history with the source `automation` and the owner as the actor, and in
the audit log as the owner's.

## Loops

A run's writes can fire automations again, its own included. Each run knows
the chain of runs that led to it. An automation's own writes may fire it again
at most `loopLimit` times in one chain (0 to 5, default 0: never), and a chain
ends after 8 runs whatever automations it passes through. Writes beyond that
start no run. A run's `depth` is the number of runs before it in its chain.

## Runs

A run is `queued`, `running`, `succeeded`, `failed` or `skipped`. It keeps the
trigger data, each step's type, input (after references were resolved),
output, error and duration, and its own duration. A run is limited to 60
seconds; a run still going then is stopped and fails. Runs execute on the job
queue (kind `automations.run`, docs/JOBS.md). A failed action is not retried;
a worker that dies mid-run leaves the run `failed` as interrupted on the next
attempt, so actions never run twice. Runs are kept for 30 days.

Creating, changing, turning on, turning off and deleting an automation write
the audit events `automation.create`, `automation.update`,
`automation.enable`, `automation.disable` and `automation.delete`.

## Extending: new triggers and actions

Triggers and actions are registries on `automations.Service`
(`RegisterTrigger`, `RegisterAction`), filled while the app is built. #54
adds its types this way, and adds their settings to `api.AutomationTrigger` /
`api.AutomationAction` and to the `type` enums there.

- A **trigger** implements `Trigger`: `Validate` checks and cleans its
  settings against the base (`Env` loads tables, fields and forms), and
  `Record` says whether it fires for a record. It fires in one of three ways:
  - `WriteTrigger.Fires` is asked about every record write to `tableId`;
  - `ScheduleTrigger.Next` gives the scheduler its next time;
  - anything else, such as a received webhook, calls `Service.Fire(ctx, tx,
    automationID, data)` with its own data, in the transaction of its change.
  Implement `RefChecker` to offer references beyond the common ones (for a
  webhook, `trigger.body.…`).
- An **action** implements `Action`: `Validate` checks its settings (use
  `Env.CheckValue` for every value so references are checked), and `Run`
  carries it out as `run.Owner`, resolving values with `run.Resolve`, and
  returns its input and output for the run history. Implement
  `StepRefChecker` to let later steps refer to its output. Outbound HTTP goes
  through the outbound guard, email through the mailer, secrets through the
  secrets store.
- Failure alerts can read finished runs from `deskdb.automation_runs`
  (`status = 'failed'`) or hook into `Service.finish`.
