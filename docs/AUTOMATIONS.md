# Automations

Status: milestone M3. Issue #50 built the engine, triggers, conditions and
record actions; #54 added the visual builder, the outbound actions (e-mail,
URL call, in-app notification), the webhook trigger, test runs and failure
alerts. Automations are not limited in the open edition.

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
| `GET /automations/{id}/runs?limit=&cursor=` | Its runs, newest first, test runs included (`"test": true`) |
| `POST /automations/{id}/test` | Test-run it now, as the caller, with a sample record (`{"recordId": …}`) or a sample webhook body (`{"body": …}`) |
| `POST /automations/{id}/webhook/rotate` | Give a webhook trigger a new URL and signing secret |
| `POST /hooks/{token}` | Public: the URL of a webhook trigger (`202`) |

Every endpoint except `/hooks/{token}` and the two of the
[button trigger](#the-button-trigger) checks `automations.manage`, which
editors, admins and owners have (docs/PERMISSIONS.md). A new automation is
off unless `enabled` is true.

## The builder

The **More** menu of the base overview has an **Automations** item for members with
`automations.manage`. Its dialog lists the base's automations and opens one to
build: choose the trigger and its table, form or schedule; add conditions
with the same filter editor the grid uses; add steps, move them up and down
and remove them; and fill each value as text with references inserted from a
list ("Trigger: record ID", "Step 1: record → Title", …), as one reference, or
as a fixed value. **Run test** runs the saved automation once with a sample
record, and **Run history** shows its runs and each step's input, output and
error. Everything works with the keyboard, in English and German. The link
`/bases/{baseId}?automation={id}`, which failure alerts use, opens the
dialog on that automation.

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
| `schedule` | `schedule: {cron, timeZone}` or `schedule: {intervalMinutes}`, optional `tableId` with `dueFieldId` | A five-field cron expression comes due, read as wall-clock time in the IANA time zone (default UTC), or every 5 minutes to 30 days. With `dueFieldId`, once for each [due record](#due-records). |
| `webhook.received` | optional `requireSignature` | A request is posted to the automation's secret URL. |
| `button.pressed` | optional `tableId`, optional `pageId` with `blockId` | Somebody presses a button on a [page](PAGES.md#buttons) that names the automation. |

Record and form triggers are told about every write inside the transaction
that makes it (the records module's write hook, `records.Service.SetWriteHook`),
and queue their runs in that transaction: a run exists exactly when the change
that fired it commits, and one run is queued for each record a write touched,
at most 10,000 per write; when a write would fire more, one failed run in the
history says how many were not started, and the owner is told. The scheduler looks for due schedules every minute;
runs missed while the server was down are made up once. The next time is
shown as `nextRunAt`.

### Due records

A schedule with a `tableId` and a `dueFieldId` (a date or date-and-time field)
runs once for each record whose date has passed (before today in the
schedule's time zone, or before now) and that meets the conditions, so
conditions such as "Status is not Done" make it a daily reminder. The records
are read as the owner. One firing runs for at most 500 records, the latest
dates first; no record due means no run. The run's trigger has the record, as
a record trigger does, and `trigger.creator.id`, who created it.

A record trigger's data also has `trigger.actor.id`, who made the write (absent
for an anonymous form submission). Every trigger has `trigger.firedAt`, the
time it fired (UTC), for date-and-time fields, and `trigger.firedOn`, the date
it fired in the workspace's time zone, for date fields. A schedule with a time
zone of its own also gives the workspace's date.

### The button trigger

A `button` block of a page whose action is `run_automation` names the
automation. Whoever may see the page and change records of the button's table
can press it; without a table, whoever may change records in the base. The run
acts as the automation's **owner**, so a press can do what the presser cannot.
Choose this trigger only for steps that any such person may start.

- `tableId` is the table of the record the button passes. The button must act
  on the same table and have a record selected. The run reads that record as
  the owner, and conditions apply to it. Without `tableId` the run gets no
  record.
- `pageId` and `blockId` limit the automation to one button. Without them,
  any button of the base that names it can run it. Whoever may change pages
  can add such a button.
- The run's data has `trigger.pressedBy` (the user id of the presser),
  `trigger.page`, `trigger.blockId`, and with a table `trigger.tableId` and
  `trigger.record`. The run history shows who pressed.

| Request | |
|---|---|
| `POST /pages/{pageId}/blocks/{blockId}/press` | Press the button, with `{"recordId": …}` when it acts on a record. `202` with `runId` and `status`. |
| `GET /pages/{pageId}/blocks/{blockId}/press/{runId}` | The `status` of a run you started, with a general `message` when it failed or did nothing. |

The request names nothing but the record: the table and the automation come
from the stored page. Both endpoints need a signed-in session, so API tokens
and agents cannot press. A page or button you cannot see is `404`, as a missing
one is. `409` means that the automation is off, gone, or does not fit the
button. One person can press one button 10 times a minute (`429`). A press
starts a new chain of runs, so the [loop limits](#loops) apply. Each press is
audited as `page.button_press`.

In the app, the button follows its run and shows queued, running, done or
failed. It is disabled when the automation is off or not set up for it. People
who may edit the page also see the automation's name and owner under it.

### The webhook trigger

An automation with a `webhook.received` trigger gets a unique URL,
`/api/v1/hooks/<token>`, shown with its signing secret (`whsec_…`) in the
automation's `webhook` field. The token is stored only as a hash and the
secret sealed in the secrets store; rotating gives both new values and the old
URL stops working. The endpoint needs no session and no CSRF token:

- The body may be up to 1 MiB (`413` beyond). JSON becomes data the steps can
  refer to (`trigger.body.<key>…`); any other body is one text
  (`trigger.body`). The query's first values are `trigger.query.<name>`, and
  the content type is `trigger.contentType`.
- With `requireSignature`, the request must carry `Deskdb-Timestamp` (Unix
  seconds, within 5 minutes) and `Deskdb-Signature: v1=<hex HMAC-SHA256 of
  "<timestamp>.<body>">` with the signing secret, the scheme outgoing
  webhooks use (docs/WEBHOOKS.md). Otherwise the answer is `401`.
- Each URL takes at most 120 requests a minute (`429` with `Retry-After`).
- `202` means a run was queued; `404` that no automation has this URL; `409`
  that the automation is turned off.

## Conditions

Conditions are a filter in the format saved views use (`docs/API.md`,
"Filters and sorts"), on the trigger's table. They are checked when the run
starts, against the record as it is then, read as the owner. A run whose
record does not match ends `skipped`. Conditions need a trigger whose record
still exists when the run starts: `record.created`, `record.updated`,
`form.submitted` and `button.pressed` with a table. An empty group (`{"operator": "and", "args": []}`) removes
the conditions.

## Actions

| Type | Settings | Does |
|---|---|---|
| `record.create` | `tableId`, `values` | Creates a record in a table of the same base. |
| `record.update` | `tableId`, `recordId`, `values` | Changes the given values of one record. |
| `record.delete` | `tableId`, `recordId` | Moves one record to the trash. |
| `email.send` | `to`, `subject`, `body` | Sends a text e-mail through the mailer, in the server's e-mail layout. |
| `user.notify` | `to`, `subject` (title), `body` (message) | Notifies members in the app (kind `automationNotify`, docs/NOTIFICATIONS.md). The notification opens the trigger's record, or else the automation. |
| `url.call` | `method`, `url`, optional `headers`, `body` | Calls a URL through the outbound guard. |

`to` lists up to 50 recipients. Each is a member (`{"value": "<user id>"}`),
for `email.send` also an address (`{"value": "a@example.org"}`), or a
reference to a field that holds users, e-mail addresses or text
(`{"ref": "trigger.record.values.<fieldId>"}`). A user id that is not a
member of the workspace, or whose account is disabled, fails the step.

What a step sends is written with what its author's role sees, except for
`user.notify`, which is written for each member with what that member may see:
fields that their table and field rules hide are left out of their message.
`email.send` to an address outside the workspace sends exactly what the
author's step says, by the author's explicit choice; so does a member's
e-mail address. Only use an e-mail step for text you want those addresses to
read. A workspace's automations may send at most 200 e-mails an hour to
addresses outside it (`DESKDB_AUTOMATION_EMAIL_HOURLY`, counted in the
database, so it holds across processes); a step over the limit fails and says
so. Anyone with `automations.manage` can configure `url.call`; it is not
limited to admins as webhooks are, but it goes through the same outbound
guard.

`url.call` takes `GET`, `POST`, `PUT`, `PATCH` or `DELETE`. References may
appear in the URL's path and query, after a fixed scheme, host and `/`, so a
run cannot choose the host. The host must pass the outbound guard
(docs/WEBHOOKS.md): private and loopback addresses are refused, when the
automation is saved and again for every call. Only ports 80, 443 and 1024 to
65535 can be called, and the server's own host (the host of
`DESKDB_PUBLIC_ORIGIN` and `DESKDB_EXTRA_ORIGINS`), so a call cannot reach this
server's webhook triggers or API. A call carries the header
`Deskdb-Automation-Chain`, sealed with the server's secret key; a webhook
trigger that receives it continues the chain of runs (see Loops). A string body is sent as is
(as JSON when it is valid JSON); anything else is sent as JSON. Headers are
`{"name", "value"}`; one marked `"secret": true` is sealed in the secrets
store, read back only as its `secretId`, and shown masked in the run history.
To keep a secret header when saving, send it with its `secretId` and no value.
A kept secret stays with the URL and the header name it was saved for: when
either changes, the value must be entered again, so whoever edits a step
cannot send another member's secret somewhere else.
Headers the server sets (`Host`, `Content-Length`, …) cannot be given. Any
answer other than 2xx fails the step; its status and the first 64 KiB of the
body are kept as the step's output, and later steps can refer to
`steps.<n>.status` and `steps.<n>.body…`.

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
| `trigger.pressedBy`, `trigger.page`, `trigger.blockId` | `button.pressed`; with a table also `trigger.tableId` and `trigger.record…` |
| `trigger.scheduledAt` | `schedule` |
| `trigger.body…`, `trigger.query.<name>`, `trigger.contentType` | `webhook.received` |
| `steps.<n>.record.id`, `steps.<n>.record.values.<fieldId>` | The record an earlier `record.create` or `record.update` step wrote (steps count from 0) |
| `steps.<n>.recordId` | The record an earlier `record.delete` step deleted |
| `steps.<n>.status`, `steps.<n>.body…` | The answer to an earlier `url.call` step |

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
Before running, the owner must still be a member whose role in the base allows
`automations.manage`; otherwise the run fails and says so. Writes appear in the
record history with the source `automation` and the owner as the actor, and in
the audit log as the owner's.

## Loops

A run's writes can fire automations again, its own included. Each run knows
the chain of runs that led to it. An automation's own writes may fire it again
at most `loopLimit` times in one chain (0 to 5, default 0: never), and a chain
ends after 8 runs whatever automations it passes through. Writes beyond that
start no run. A run's `depth` is the number of runs before it in its chain.

Besides its length, a chain has a budget: all the runs that one change nobody's
automation made leads to, fan-out included, may add up to
`DESKDB_AUTOMATION_CHAIN_BUDGET` runs (default 1000). Runs over the budget are
not started; the history shows one failed run, "Stopped by fan-out
protection", and the owner is told at once (once until a run succeeds again).
A call that leaves through `url.call` and returns through an automation's
webhook trigger keeps its chain (the `Deskdb-Automation-Chain` header), so
the same limits hold there.

## Who sees automations and runs

Managing automations takes the role in the base, which replaces the workspace
role there (docs/PERMISSIONS.md). A member whom table or field rules narrow in
the base does not see an automation that names a table or field hidden from
them anywhere (trigger, conditions or steps): it is missing from the list and
answers 404. They see the other automations, and the history of their runs
without record values of hidden fields and without step input and output,
which may hold anything the owner could read. Owners and admins, and members
no rule applies to, see everything.

## Runs

A run is `queued`, `running`, `succeeded`, `failed` or `skipped`. It keeps the
trigger data, each step's type, input (after references were resolved),
output, error and duration, and its own duration. A run is limited to 60
seconds; a run still going then is stopped and fails. Runs execute on the job
queue (kind `automations.run`, docs/JOBS.md). A failed action is not retried;
a worker that dies mid-run leaves the run `failed` as interrupted on the next
attempt, so actions never run twice. Runs are kept for 30 days.

### Test runs

A test run (`POST /automations/{id}/test`) runs the saved automation once,
right away and whether it is on or not, acting as the member who started it
instead of the owner. For a record trigger it uses the given record, else the
first record that meets the conditions, else the first record of the table; a
table without records cannot be tested. A webhook trigger takes the sample
`body`. A test run really carries out its steps: it creates records, sends
e-mail and calls URLs. It is kept in the history with `"test": true` and does
not count towards failure alerts.

### Failure alerts

When an automation's runs fail 3 times in a row, its owner gets one in-app
notification (kind `automationFailed`, with e-mail as the owner's
notification settings say) naming the last error and linking to the
automation. It is not sent again until a run succeeds.

Creating, changing, turning on, turning off and deleting an automation write
the audit events `automation.create`, `automation.update`,
`automation.enable`, `automation.disable` and `automation.delete`; a test run
writes `automation.test` and rotating a webhook URL
`automation.webhook_rotate`.

## Suggested automations

People repeat small steps by hand. Once a day DeskDB reads the record history
of each base, counts, and suggests an automation or a default value. No model
is involved. It reads the last 90 days, at most 200,000 history entries per
base (50,000 on the `pi` profile), newest first, and only what people did in
the app, on a page or through a form: writes by automations, imports, API
tokens and agents are not habits. Personal data fields and tables are never
looked at. Today and the end of a day are those of the workspace's time zone.
The job begins with the bases it has not looked at for the longest time, so
that a run stopped by its limit of 30 minutes goes on with the others the next
day.

| Pattern | When | Suggests |
|---|---|---|
| Follow-up edit | A single select or checkbox A becomes v, and the same person sets B (to today, now, a fixed option, checkbox or member, or themselves) within 10 minutes, at least 10 times and in at least 80 % of the changes. | When A becomes v, set B. |
| Default on create | A field of at least 80 % of at least 20 new records gets the creator, today, now or a fixed option, checkbox or member within 10 minutes. | The field's default value for a fixed value; else an automation on record created. |
| Overdue reminder | A table has a due date and a single select with a final option (such as Done or Erledigt), and at least 10 records, 30 % of those whose date passed, were not finished by that day. | A daily [due records](#due-records) schedule, at 8:00 in the workspace's time zone, that notifies the collaborator field, or the creator. |
| Form follow-up | A table with one shared form: at least 70 % of at least 10 submissions were edited within an hour by the same one to three people. | A notification to them on submission. |

A suggestion shows on the [Suggestions](guide/suggestions.md) tab of the base,
to people who may manage automations there (an API token that may read sees it
too), and never to someone who cannot see a field it is about. A suggested
default value also needs the right to change the schema. It
gives its numbers and a preview: how often the automation would have run in
the last 30 days, with up to five of those records the person may read.

- **Create automation** makes it turned off, owned by the person who accepted,
  and opens it in the builder. Turning it on is a separate step.
- **Set default value** changes the field (it needs the right to change the
  schema) and can be undone.
- **Not now** hides the suggestion for 30 days, **Never for this field** hides
  that one pattern for good.

A suggestion that an automation of the table already covers is left out.
Accepting is for people: there is no MCP tool for it, and a request through
`/mcp` is refused.

The endpoints are `GET
/bases/{baseId}/tables/{tableId}/automation-suggestions/{key}` (the preview),
`POST …/{key}/accept` and `POST …/{key}/undo`; the key is the part of the
finding's kind after `automation.candidate.`.

## Extending: new triggers and actions

Triggers and actions are registries on `automations.Service`
(`RegisterTrigger`, `RegisterAction`), filled while the app is built. #54
added its types this way (`Service.Connect`, internal/automations/outside.go),
with their settings in `api.AutomationTrigger` / `api.AutomationAction` and
the `type` enums there.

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
- Failure alerts are counted in `Service.finish` (`consecutive_failures`,
  `failure_alerted` on the automation).

