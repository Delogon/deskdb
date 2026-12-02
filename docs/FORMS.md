# Forms: configuration and validation contract

Status: implemented for the signed-in form editor. Companion to
[`ARCHITECTURE.md`](./ARCHITECTURE.md) and `BACKLOG.md`.

A form is a view of a table (`kind = "form"`). It stores no data of its own:
its saved configuration says which input fields it shows, in which order, and
what a submission may store. This page is the contract shared by

| Part | Where |
|---|---|
| saved configuration and save-time normalisation | `internal/views/form.go` |
| the normalised contract and its rules | `internal/views/formcontract.go` |
| record creation (the only write path) | `internal/records/write.go` |
| the React editor and preview | `web/src/components/FormView.tsx` |
| the client half of the contract | `web/src/lib/formConditions.ts` |

Any other consumer of a form — a published form, an embed, a print view —
must render and validate through `Service.BuildFormContract` and
`FormContract.AcceptValues`, never by reading the saved configuration
directly. That way a preview and the server cannot disagree.

## 1. The saved configuration

The form lives under the `form` key of the view's `config`:

```json
{
  "form": {
    "cover": { "imageUrl": "https://example.org/banner.jpg", "height": "large" },
    "theme": "dark",
    "accent": "#aabbcc",
    "fields": [
      { "fieldId": "…", "label": "Summary", "help": "One line", "required": true },
      { "fieldId": "…", "hidden": true },
      {
        "fieldId": "…",
        "required": true,
        "conditions": [{ "fieldId": "…", "operator": "is", "value": "true" }]
      }
    ]
  }
}
```

Every key is optional and every absent key means "follow the table" or "no
setting". A configuration saved by the first form editor — a bare `fields`
list of `fieldId`, `label`, `help` and `required` — decodes unchanged and keeps
working.

| Key | Type | Meaning |
|---|---|---|
| `fields` | array, display order | The form's fields, in the order it shows them. |
| `fields[].fieldId` | uuid | A field of the table. |
| `fields[].label` | string, ≤ 120 characters | Replaces the field's name. |
| `fields[].help` | string, ≤ 1000 characters | Replaces the field's description. |
| `fields[].required` | bool | A value is mandatory **while the field is shown**. |
| `fields[].hidden` | bool | Keeps the field out of the form without forgetting its settings. |
| `fields[].conditions` | array, ≤ 5 | All must match for the field to be shown. |
| `conditions[].fieldId` | uuid | Another field of the form whose value decides. |
| `conditions[].operator` | enum | `is`, `isNot`, `isEmpty`, `isNotEmpty`. |
| `conditions[].value` | string, ≤ 200 characters | What `is` and `isNot` compare against. Absent for the empty operators. |
| `cover.imageUrl` | string, ≤ 2000 characters | An absolute `http` or `https` address, with no user info. |
| `cover.height` | `small`, `medium`, `large` | Defaults to `medium`. |
| `theme` | `auto`, `light`, `dark` | `auto` follows the app. |
| `accent` | `#rrggbb` | Overrides the accent colour of the form card. |

### What a condition may compare

A field can decide another field's visibility only when its value has a single
comparable text form. The allowed types are `text`, `longText`, `email`, `url`,
`phone`, `number`, `rating`, `checkbox`, `singleSelect` and `collaborator`.

- `number` and `rating` compare numerically, so `5`, `5.0` and `"5"` agree.
- `checkbox` compares `true` or `false`.
- `singleSelect` compares an option id, and the option must exist.
- `collaborator` compares a user id.
- Text compares exactly, after trimming both sides.

Multi-select and attachment fields are refused: a list or a file set has no
single value to compare. Dates are refused as well, because a client may send
them as a date, a local date and time, or an instant.

## 2. Normalisation when a form is saved

`PATCH /api/v1/views/{viewId}` with a `form` configuration is checked before it
is stored. Configuration that could never be submitted is refused with `422`:

- every `fieldId` must be an input field of the table, once each, and a file
  upload can never be `required` (its files arrive after the record exists);
- labels, help text and condition values are trimmed and length-limited;
- a condition must compare another input field that the form lists and shows,
  must not compare itself, must use a known operator, and its value must suit
  the type of the field it compares;
- two fields may not depend on each other's visibility, directly or in a chain;
- a hidden field cannot be `required`;
- a table field that is required and has no default must be listed, shown, and
  free of conditions — otherwise the record could never be created;
- `theme`, `accent` and the cover are validated as above.

Saving `{}` (or nothing) leaves a form unconfigured, which shows every input
field of the table.

## 3. The normalised contract

`Service.BuildFormContract(viewID, name, table, config)` returns the form in
normal form. It is safe to call on every render of a form:

```json
{
  "viewId": "…",
  "name": "Intake",
  "configured": true,
  "cover": { "imageUrl": "https://example.org/banner.jpg", "height": "large" },
  "theme": "dark",
  "accent": "#aabbcc",
  "fields": [
    {
      "fieldId": "…",
      "type": "checkbox",
      "label": "Urgent",
      "help": "",
      "required": false,
      "hidden": false,
      "conditions": [],
      "default": false
    }
  ]
}
```

| Key | Meaning |
|---|---|
| `configured` | `false` for a form view without saved settings: it shows every input field and leaves the table's own rules in charge. |
| `fields` | The fields in display order, hidden ones included, so a client keeps their settings. |
| `label`, `help` | Always resolved: they fall back to the field's name and description. |
| `required` | The form's flag, and `true` for a table field that is required without a default. |
| `default` | The table field's default value, so a form can prefill it. A field with a default is never demanded. |
| `type` | The field type, so a client renders the right input. |

Resolving is tolerant of a table that changed after the form was saved, so a
deleted field never breaks a form:

- a configured field the table no longer has, or may no longer take input for,
  is dropped;
- a table field that is required without a default is appended if a stale
  configuration leaves it out, and is forced to be shown and unconditional;
- a condition whose deciding field is gone, hidden or no longer comparable is
  dropped, as is a comparison the type cannot use;
- conditions that make a field depend on its own visibility are dropped (saving
  refuses them; this only guards a configuration edited by hand).

## 4. Visibility

A field is shown when all of the following hold:

1. it is not `hidden`;
2. every one of its conditions matches the current value of the field it names;
3. the fields that decide are shown themselves.

Rule 3 cascades: a value the respondent cannot see must never reveal another
field. It also means clients must evaluate in dependency order; the server's
evaluator memoises and is cycle-safe.

Values are read as text: `null` and absent are empty, strings are trimmed,
booleans are `true` or `false`, numbers use their decimal form. Anything else
(a list, an object) counts as empty.

## 5. Submission

A form submission is a normal record creation with `formViewId`:

```
POST /api/v1/tables/{tableId}/records
{ "formViewId": "…", "records": [{ "values": { "…": "…" } }] }
```

`FormContract.AcceptValues` decides what the record may store, inside the
record creation transaction and before any row is written:

| Case | Result |
|---|---|
| The form is unconfigured | The values pass through; the table's rules decide. |
| A value for a field the form does not list | `422`, "A submitted field is not shown on this form." |
| A value for a field the form hides, by `hidden` or by a condition | Dropped. The field is shown to other respondents, so a client that rendered an older state must not fail, and data the respondent never saw is never stored. |
| A visible field with `required` and a blank value | `422`, "Enter a value for {label}." |
| A visible field with `required` and a table default | Accepted without a value; the record takes the default. |
| A value for an attachment field | Ignored. Files are uploaded against the record once it exists. |

Values are keyed by field id. An id that is not a uuid is refused the same way
as a field the form does not list. The values `AcceptValues` returns are keyed
by the canonical id, whatever spelling the client used, so the record creation
path and the requirement check read the same key.

Because the record creation path is the only writer, conditional requirements
and hidden values are enforced for every client, not only for the one the
server rendered the form for.

## 6. Notes for the published form worker

Publishing a form — a capability link, optional sign-in, a response cap — is a
separate issue. It should reuse this contract:

- load the view and its table with the code that owns public access, then call
  `views.Service.BuildFormContract(viewID, name, table, view.Config)`;
- send the returned `FormContract` as JSON to the client; it is self-contained
  (labels, types, defaults, conditions, cover, theme, accent);
- on submit, call `contract.AcceptValues(values)` before creating the record,
  and let the record creation path keep its transaction;
- do **not** re-implement conditions: `web/src/lib/formConditions.ts` mirrors
  the Go rules for the preview, and a divergence between the two is a bug.

The client half is exported as `formPlan`, `visibleFormPlan`,
`conditionMatches` and `pruneFormSettings`. `formPlan` resolves the saved
settings the way `BuildFormContract` does — it forces a required field shown
and unconditional, and drops conditions the table can no longer decide — so
the preview and the server agree even after the table changed. It does not
read the contract the server sends; a client that has a `FormContract` should
render that instead and evaluate its `conditions` with `conditionMatches`.
`pruneFormSettings` builds on `formPlan` and keeps a saved configuration from
carrying stale fields and conditions forward into the next save.
