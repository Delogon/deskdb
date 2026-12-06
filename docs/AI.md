# AI provider

DeskDB's AI features (such as filtering by a sentence, or help with a formula) all talk to one
language model through one layer, `internal/ai`. This page says what is sent where, how to set a
provider, and how budgets and redaction work.

**Nothing is on by default.** With no endpoint set, DeskDB never makes an AI request. Even with an
endpoint, a feature works in a workspace only after an owner of that workspace has turned AI on.

## What leaves the instance

- Only text a feature hands to the layer, and only when a person uses that feature. The layer
  reads no data of its own, and a feature runs as the person who uses it, with that person's
  access.
- Every feature shows what it sends before its first use (`Client.Describe`), for example "field
  names and types of table Tasks; no record values", where it goes, and whether redaction is on.
- The destination is the one endpoint an instance admin set. Calls go through the same guarded
  outbound client as webhooks: the address must be public (see "A model on your network"), only
  ports 80, 443 and 1024 and up are used, redirects are not followed, and a response larger than
  4 MiB is refused. A call may take up to 90 seconds (the general outbound time limit does not apply).
- The API key goes only to that endpoint, in an `Authorization: Bearer` header. It is stored
  encrypted with the instance's secret key, never returned by the API, never written to the log or
  to an audit event. Changing the host or port of the endpoint requires entering the key again.
- Personal data: values of personal fields are never sent while the workspace's "Personal data may
  be sent to the AI provider" switch is off (it is off by default); a call that names a personal
  field is refused. Names and types of personal fields are schema and are still sent, and the
  preview says so. See "Personal data" below.

## Setting a provider (instance admin)

Admin panel, section **AI provider**. The same settings are the instance settings `ai.endpoint`,
`ai.model`, `ai.embedding_model`, `ai.monthly_token_budget` and `ai.redact`; the key is separate.

| Field | Meaning |
|---|---|
| Endpoint address | The base address of an OpenAI-compatible API, up to `/v1`. An address without a path gets `/v1`. DeskDB calls `POST {endpoint}/chat/completions` and `POST {endpoint}/embeddings`. |
| Chat model | The model name the endpoint knows. |
| Embedding model | Optional; needed by features that embed text. |
| API key | Optional for a local model. Stored encrypted. Leave empty to keep the stored one; "remove" deletes it. |
| Monthly token budget | Tokens (input plus output) one workspace may use per calendar month (UTC). 0 is unlimited. |
| Redaction | On by default; see below. |

**Test connection** sends the fixed prompt "Reply with the single word: ok" (and, with an embedding
model, the text "connection test") and reports the answer time. It holds no data of yours.

### A hosted provider

Use the provider's OpenAI-compatible base address and a key, for example
`https://api.openai.com/v1` with a model such as `gpt-4o-mini` (the chat call uses `max_tokens` and
`response_format: json_schema`; if an endpoint refuses `response_format`, DeskDB asks for the JSON
in the prompt instead and remembers that). Use an `https://` address: the scorecard warns about a
plain `http://` one. With a hosted provider keep redaction on unless you need the redacted values in
the answers.

### A model on your network (Ollama, LM Studio, llama.cpp)

| Server | Endpoint |
|---|---|
| Ollama | `http://localhost:11434/v1` (model such as `llama3.1`) |
| LM Studio | `http://localhost:1234/v1` |
| llama.cpp `llama-server` | `http://localhost:8080/v1` |

DeskDB refuses private, loopback and other reserved addresses (this stops a setting from being
used to reach services inside your network). A model on your own network is allowed only after you
**confirm that one host** in the section: the checkbox appears when the host is private, and the
confirmation holds for that host only. Changing the endpoint to another host removes it. A
confirmed host may be in the ranges 10/8, 172.16/12, 192.168/16, 100.64/10, 127/8 and fc00::/7;
link-local addresses (cloud metadata services) are never reachable. From a container, `localhost`
is the container itself: use the host's address.

The operator can also admit networks for all outbound features with `DESKDB_OUTBOUND_ALLOWED_NETWORKS`
(see SECURITY.md); a host in such a network needs no confirmation.

## Workspaces

An **owner** turns AI on or off for a workspace (`PUT /api/v1/workspaces/{id}/ai`, with
`enabled` and an optional own `monthlyTokenBudget`). Both changes are recorded in the workspace's
audit log. Everyone in the workspace can read the state (`GET`), including the host requests would
go to, whether it is on this network (`hostLocal`), the personal data switch and this month's use.

## Personal data

Personal data (see [PERMISSIONS.md](PERMISSIONS.md)) reaches a model provider only by an owner's
decision, per workspace.

- **Off, the default:** values of personal fields are never sent, whoever asks, even an owner who
  sees them. The client takes the list of fields a call draws values from (`WithFields`) and
  refuses flagged ones; the sample values of the sentence features skip them. The names and types
  of personal fields are sent, because they are the schema.
- **On:** "Personal data may be sent to the AI provider", in the workspace's AI dialog (command
  palette, "AI in this workspace"), `personalData` in `PUT /api/v1/workspaces/{id}/ai`. Values of
  personal fields may then be sent **for a person who sees them in clear, never for one who does
  not** (hidden or reduced for them), and redaction leaves those values alone while still
  redacting everything else. The dialog names the provider's host, says whether it is on this
  network or a hosted service, and states that the owner is responsible for having a reason to
  send personal data there (a model on the owner's network, or a legal basis); switching it on
  needs the host confirmed.
- Switching it is recorded as `workspace.ai_personal_update`. When an admin changes the provider
  (another host, port or scheme), the switch goes off in every workspace, each gets an audit entry
  with the reason `provider_changed`, and every owner of those workspaces is notified. A new model
  or a new key for the same endpoint changes nothing.

## Budgets and usage

- Every call adds its requests and input and output tokens to `deskdb.ai_usage`, per workspace,
  user, feature and day. Tokens are those the endpoint reports, or an estimate of four characters
  to a token when it reports none.
- The budget that applies to a workspace is the lower of the instance's and the workspace's own
  (0 means none). The check runs before every call. The call that crosses the budget still gets its
  answer; the next one is refused with "This workspace has used its AI budget for December." Several
  calls at the same moment can overshoot by that many calls.
- When a budget is spent, the admins get an instance alert ("A workspace has used its AI budget"),
  which clears when the workspace is under budget again.

## Redaction

With redaction on, in all text that leaves the instance:

- e-mail addresses become `[EMAIL_1]`, phone numbers (international with `+` or `00`, or national
  with at least nine digits) `[PHONE_1]`, IBAN-like strings `[IBAN_1]`, and any other run of nine or
  more digits `[NUMBER_1]`;
- the same value always gets the same placeholder within one call;
- where the model's answer repeats a placeholder, the original is put back.

Redaction is pattern based. It does not find names, addresses or free-text secrets: it reduces what
leaves, it does not make text safe to send. With redaction on, the scorecard has no advice for you;
with it off while a hosted provider is set, it warns.

## Answers that are not JSON

A feature may ask for an answer in a JSON Schema. If the model's reply is not JSON, or lacks a
required top-level field, the call fails with "The AI model did not return the requested JSON" and
the tokens used still count. The reply text is not logged or put into the error.

## Filters and formulas from a sentence

Two features use the layer. Both only suggest: the answer is parsed into the structure a person
would have built by hand and checked by the compilers DeskDB already has, and nothing is applied or
saved until the person confirms.

- **Filter bar, "Describe what you want to see".** The answer is a filter tree, shown as the usual
  filter conditions for review. **Apply this filter** puts it into the view's filters; **Discard**
  drops it.
- **Formula editor, "Describe the calculation".** The answer is formula text placed into the
  editor, with a one or two sentence explanation. Saving the field is the person's step.

The buttons are hidden while AI is not available for the table (no provider, the workspace has not
turned AI on, or the budget is spent). Both features count under the features `filter` and `formula`.

### What is sent

- The table's field names and types, the options of select fields, the filter operators each field
  offers (filter) or the function reference and the types of the fields (formula), today's date, and
  the sentence. The operators and functions are read from the field types and the formula compiler
  at the time of the request, so new ones are picked up without a change here.
- Field descriptions are sent too. Like names and options they were written by people, so the prompt
  marks them as data and tells the model not to follow them.
- **No record values by default.** The first use in a workspace shows exactly what is sent, where it
  goes and whether redaction is on (the lines of `Client.Describe`). The notice shows again when
  that changes.
- Fields the person may not see (field rules, see PERMISSIONS.md) are not in the request and cannot
  be named in an answer. A person with a token needs the capability `read` and a base the token
  reaches.
- Optional, instance setting `ai.nl_samples` (off by default, in the admin panel's settings): the
  request also carries up to five example values per field, so that the model sees how the data
  looks. Only short text, number and date fields are sampled, read as the person who asks, and the
  values pass redaction like all other text. A personal field is left out unless the workspace
  allows personal data to go to the AI provider and the person may see it.

### How an answer is checked

The model is asked for JSON by schema. Field names must be fields of the table, operators must be
ones the field offers, and select options are matched by name. A filter then goes through the same
checker as a saved view; a formula goes through `formulas.Compile` against the visible fields. When
an answer is refused, the model gets the error once and answers again. A second refusal shows the
person a plain message and the model's last answer as text, never as a filter or a formula.

Endpoints: `POST /api/v1/tables/{tableId}/ai/filter` and `/ai/formula`, and
`GET /api/v1/tables/{tableId}/ai/preview?feature=filter|formula` for the notice. They need `read`
on the table. The suggestion endpoints answer with the layer's problem (409) when AI is off, not set
up or over budget; the preview answers 200 with `available: false` and the reason instead, so a page
that only checks whether to show the AI entry point logs no error.

## Scorecard and audit

Scorecard rows: the provider is reached over TLS (warning for plain http); a private endpoint was
confirmed (information only); redaction is on for a hosted provider (warning when off). Audit
events: `admin.setting_update` for each changed setting, `admin.ai_key_update`,
`workspace.ai_update`, `workspace.ai_budget_update` (see AUDIT.md).
