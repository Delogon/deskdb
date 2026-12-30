# The command-line client

`deskdb` is also a client for a running server. A few hundred tokens of help
text instead of a tool catalogue, and bulk work without a round trip per
record: a coding agent or a script can read the structure of a base, query
records, and import and export tables with one command each. People use it
for imports, exports, and schema and page files in version control.

The commands are part of the `deskdb` binary. For a laptop there is also
`deskdb-cli`, a build that contains only the client (no server, no web app,
about 7 MB). It is in the release archives for Linux (amd64, arm64), macOS
(arm64, amd64) and Windows (amd64); every command below works the same in
it, `deskdb-cli query ...`. The client sends `User-Agent: deskdb-cli/<version>`
on every request, which the server records as the channel `cli`.

## Configuration

The client needs the address of the server and an API token (**API tokens** in the
account menu of the web app's header creates one; see [`API.md`](API.md#authentication)).

- `DESKDB_URL` and `DESKDB_TOKEN`, or `DESKDB_TOKEN_FILE` (the path of a file
  that holds the token), set in the environment; or
- the profile that `deskdb login` saves: a file `cli.json` with mode 0600 in
  the `deskdb` folder of your configuration directory
  (`~/.config/deskdb` on Linux, `~/Library/Application Support/deskdb` on
  macOS, `%AppData%\deskdb` on Windows).

The environment wins over the profile, each value on its own. **The token is
never a command-line flag**: a flag shows in the process list and in shell
history. `deskdb login` asks for it without echoing it. The client never
prints it, also not in an error message. Against a server on `http://` that
is not on this machine the client warns that the token travels unencrypted.

A token reaches what its owner and its scopes allow (see `API.md`); a base it
does not reach is not listed and answers as if it did not exist.

## Names, output and exit codes

A base or table is named by its **name or its id**. `Projects` and
`projects` match the same base when no other base differs only in case;
`Home/Projects` names the base of the workspace `Home`. A name that fits
more than one base or table is an error that lists the candidates with their
ids.

Every command takes `--json` for machines and prints a table for people
(cells are shortened to 60 characters in a table, never in JSON or CSV).

| Exit code | Means |
| --- | --- |
| 0 | Success. |
| 1 | The server refused the request, or could not be reached. Its problem text is on standard error: `the server refused the request (403 Forbidden): ...`. |
| 2 | Wrong command line: an unknown command or flag, a missing argument, a name that fits no base or fits several. |

## Commands

### `deskdb login`

`deskdb help login` prints this text.

```text
deskdb login [--url ADDRESS] [--json]

Saves the address of a DeskDB server and an API token as the profile of this
user, then checks both and lists the bases the token reaches. Create the
token in the web app (API tokens in the account menu of the header).

The address comes from --url, DESKDB_URL, or a prompt. The token comes from
DESKDB_TOKEN, from the file named by DESKDB_TOKEN_FILE, or from a prompt that
does not echo it (a line on standard input when there is no terminal). It is
never a command-line flag, so it does not show in the process list.

The profile is a file with mode 0600 in your configuration directory
(~/.config/deskdb/cli.json on Linux).
```

### `deskdb logout`

`deskdb help logout` prints this text.

```text
deskdb logout

Removes the saved profile. The token itself stays valid until it expires or
you revoke it in the web app.
```

### `deskdb whoami`

`deskdb help whoami` prints this text.

```text
deskdb whoami [--json]

Shows which server the client talks to and which bases the token reaches.
```

### `deskdb bases`

`deskdb help bases` prints this text.

```text
deskdb bases [--json]

Lists the workspaces, bases and tables the token reaches, one table per line.
A base or table may be named by its name or its id in every other command;
"workspace/base" tells apart two bases of the same name.
```

### `deskdb schema pull, schema diff and schema apply`

`deskdb help schema` prints this text.

```text
deskdb schema pull <base> [-o file]
deskdb schema diff <base> <file> [--json]
deskdb schema apply <base> <file> [--dry-run] [--json]

pull writes the structure of a base (tables, fields with types and options,
links, shared views) as one JSON file, to standard output without -o. Records
are not part of it. Commit the file to version control to follow changes.
A time series or summary table has a "storage" key (kind, timeField,
seriesFields, partitionWidth, historyPerRecord, dedupe, retentionDays,
summaryOf); a link field to its own table may carry "hierarchy": true, and a
text field that is searchable by meaning "embedding": true.

diff compares such a file with the base as it is now and prints what differs:
  + exists in the base only        - exists in the file only
  ~ rename / change / reorder
Objects are matched by id, so a renamed field shows as a rename, not as a
removal and an addition. On an unchanged base the output is "No differences."

apply makes the base look like the file where that only adds: tables, fields,
a time series with its time and series fields, a hierarchy mark. Objects are
matched by id, or by name when the file has no ids. It lists, and does not do,
what a person confirms in the app (retention, summary tables, search by
meaning, converting a table) and what differs but is not additive (renames,
type changes, removals). The new fields and hierarchy marks of a table go to
the server in one batch, applied all or nothing: a refused batch lists each
of its steps and leaves that table as it was. --dry-run shows the plan and
changes nothing.
```

### `deskdb pages list, pages pull, pages diff and pages push`

`deskdb help pages` prints this text. The files are described in
[Page files](#page-files).

```text
deskdb pages list <base> [--json]
deskdb pages pull <base> [page...] [-o dir] [--json]
deskdb pages diff <base> <file|dir>... [--json]
deskdb pages push <base> <file|dir>... [--dry-run] [--force] [--json]

list shows the pages of a base that you see. pull writes each of them, or the
ones named by name or id, to a JSON file in the directory dir (default:
pages). A directory given to diff or push stands for its *.page.json files.

diff compares files with the base as it is now, block by block:
  + exists in the base only        - exists in the file only
  ~ differs: from the file -> to the base
Blocks are matched by their id. With a directory it also lists the pages that
have no file. When nothing differs the output is "No differences."

push writes the name, icon and document of each file as a new version of its
page. It first checks every file with a dry run; when one is refused, nothing
is written. A page that changed on the server since the pull is refused
unless --force is given; --force overwrites every such page among the files
named, so name only those you mean. push does not create or delete pages and
does not change who sees them. After a push the file holds the new version.
--dry-run shows what would change and writes nothing, also not the file.
```

### `deskdb health`

`deskdb help health` prints this text.

```text
deskdb health <base> [--all] [--json]

Prints the table health of a base: for each table its size class, an estimate
of its records, the disk it uses, its growth per day and the number of open
findings, then one line per finding with what it is about and what its action
is. Applying or dismissing a finding is done in the app. --all also lists
dismissed findings.
```

### `deskdb query`

`deskdb help query` prints this text.

```text
deskdb query <base> <table> [--filter json] [--sort fields] [--fields names]
                            [--limit n | --all] [--json | --csv] [--ids]

Prints the records of a table: a table for people (cells are shortened), JSON
lines with --json (one {"id","values"} object per line, values keyed by field
name, or by field id with --ids), or CSV with --csv.

  --filter  A filter tree as JSON, as in the API: {"operator":"and","args":[
            {"fieldId":"Status","operator":"eq","value":"Open"}]}. A fieldId may
            be a field's name.
  --sort    Fields to sort by, comma-separated; "-Due" or "Due:desc" sorts down.
  --fields  Fields to print, comma-separated; the default is all of them.
  --limit   How many records to print (default 100).
  --all     Print every record, page by page.
```

### `deskdb export`

`deskdb help export` prints this text.

```text
deskdb export <base> <table> -o <file> [--format csv|xlsx|json] [--json]

Writes a table to a file with the server's export. The format follows the
file extension (.xlsx, .json, else CSV) unless --format says otherwise.
-o - writes CSV or JSON to standard output.
```

### `deskdb import`

`deskdb help import` prints this text.

```text
deskdb import <base> <table> <file> [--dry-run] [--mode append|upsert|replace]
                                    [--match field] [--create-fields] [--skip-invalid] [--json]

Imports a CSV or XLSX file into a table with the server's import. A column
goes to the field of the same name; a column without one is skipped, or
becomes a new field with --create-fields.

  --dry-run  Show how the columns would be mapped and how many rows the file
             has, and change nothing (the server's import preview).
  --mode     append (default) adds records; upsert updates the records whose
             --match field equals the file's value and adds the others;
             replace replaces all records.
  --skip-invalid  Skip rows with invalid values instead of refusing the file.
```

### `deskdb ingest`

`deskdb help ingest` prints this text. The guide is [Adding readings in bulk](guide/ingest.md).

```text
deskdb ingest <base> <table> [file] [--format csv|ndjson] [--map column=field ...]
                              [--time-format iso8601|unix|unix_ms] [--batch n] [--follow]
                              [--retries n] [--no-key] [--json]

Sends the readings of a CSV file (first line names the columns) or of an
NDJSON file (one JSON object a line) to a time series table, in batches, with
the server's batch ingest. Without a file it reads standard input; then
--format is needed. The format of a file follows its extension (.csv, else
NDJSON) unless --format says otherwise.

  --map      Send the column (or key) to another field: --map temp=Temperature.
             Repeat it. Columns not named keep their name.
  --time-format  How the time is written: iso8601 (default), unix (seconds) or
             unix_ms (milliseconds).
  --batch    Readings per request (default 5000, at most the server's limit).
  --follow   Keep reading the file as it grows, like tail -f, until interrupted.
  --retries  How often a failed request is tried again, with growing waits
             (default 6). A rate limit is waited out as the server says.
  --no-key   Send no Idempotency-Key. Each batch is otherwise sent with a key
             made from its content, so a retry or a repeated run cannot add a
             reading twice (a key is remembered for 24 hours).

A table with Dedupe keeps one reading per time and series, so repeats change
nothing. Without Dedupe and with --no-key the command warns: a repeated batch
adds its readings again. A batch with a problem is refused whole with the
lines that are wrong; the command stops there.
```

### `deskdb mcp`

`deskdb help mcp` prints this text. The setup is in
[Use as a local MCP server](#use-as-a-local-mcp-server).

```text
deskdb mcp

Runs as a local MCP server for a client that starts a program and talks to it
over standard input and output (Claude Desktop's local configuration, older
editors). Each line of standard input is one JSON-RPC message; the bridge
posts it to <DESKDB_URL>/mcp with your token and writes the answer as one
line to standard output. Nothing else goes to standard output; diagnostics go
to standard error. It ends when standard input closes.

The address and token come from DESKDB_URL and DESKDB_TOKEN (or
DESKDB_TOKEN_FILE), or from the profile of "deskdb login". A failure (server
not reachable, MCP switched off, token refused, certificate not trusted) is
answered as a JSON-RPC error with a text that says what to check. The MCP
endpoint must be switched on by an admin, and the token's capabilities decide
what the tools may do.
```

## Use as a local MCP server

Some AI clients (Claude Desktop's local configuration, older editors) start a
program and talk to it over standard input and output instead of connecting to
a web address. `deskdb mcp` is that program. It is a small bridge to the MCP
endpoint of your instance (see [`MCP.md`](MCP.md)): it holds no tools of its
own, so the tools, the token's capabilities and the audit log are exactly
those of a direct connection. It is in `deskdb` and in `deskdb-cli`; the
latter is the better choice on a laptop, since it holds no server.

Before you start: an admin has switched MCP on in the instance settings, and
you have an API token for the bases the agent should reach (**API tokens** in
the web app's account menu; give it the capabilities the agent needs, read-only is
the default).

Claude Desktop, `claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "deskdb": {
      "command": "deskdb-cli",
      "args": ["mcp"],
      "env": {
        "DESKDB_URL": "https://db.example.org",
        "DESKDB_TOKEN": "dsk_..."
      }
    }
  }
}
```

Use the full path of the program as `command` when it is not on the `PATH` of
the application. Instead of the two `env` entries you can run `deskdb-cli
login` once; the bridge then reads the saved profile. `DESKDB_TOKEN_FILE`
works as for every command, and keeps the token out of the configuration file.

What the bridge does:

- Each line on standard input is one JSON-RPC message. It is posted to
  `<DESKDB_URL>/mcp` with `Authorization: Bearer <token>`, and the answer is
  written as one line on standard output. Nothing else is ever written there;
  messages about the bridge itself go to standard error.
- The headers the Streamable HTTP binding requires (`MCP-Protocol-Version`,
  `Mcp-Method`, `Mcp-Name`) are set from the message, which stays the source of
  truth. The bridge speaks revision 2026-07-28 of the protocol, as the
  server does; a client that only knows the older `initialize` handshake gets
  the server's error for it.
- Requests are forwarded side by side. `notifications/cancelled` abandons the
  request it names. Answers of any size pass unbroken (up to 64 MiB).
- When standard input closes, the bridge finishes the requests in flight and
  ends.

A failure is answered to the client as a JSON-RPC error with code `-32000`, a
text that says what to check and the kind in `error.data.kind`, and is also
written to standard error:

| Kind | Meaning and what to check |
| --- | --- |
| `unreachable` | The address does not answer or its host is unknown: check `DESKDB_URL`. |
| `tls` | The certificate is not trusted or does not fit the address, or the address says `https` for a server that speaks `http`: check the address. |
| `disabled` | The server has no MCP endpoint (404): an admin switches it on in the instance settings, or the address is not a DeskDB server's. |
| `unauthorized` | The token is wrong, expired or revoked (401): create a new one. |
| `notSignedIn` | No address or token: set the environment, or run `deskdb login`. |
| `forbidden`, `rateLimited`, `tooLarge`, `server` | The server's status and reason, as it gave them. |

## The schema file

`deskdb schema pull` writes one JSON file for a base. It is meant for version
control: keys come in a fixed order and nothing in it changes unless the
structure does. It holds no records and no personal views.

```json
{
  "version": 1,
  "base": { "id": "…", "name": "Projects" },
  "tables": [
    {
      "id": "…", "name": "Tasks",
      "fields": [
        { "id": "…", "name": "Name", "type": "text", "primary": true },
        { "id": "…", "name": "Status", "type": "singleSelect",
          "options": { "options": [ { "id": "…", "name": "To do", "color": "#a3a3a3" } ] } },
        { "id": "…", "name": "Owner", "type": "link", "options": { "…": "…" } }
      ],
      "views": [ { "id": "…", "name": "Grid", "kind": "grid", "config": {} } ]
    }
  ]
}
```

- `version` is the version of this format, 1 today. A client refuses a file
  with a higher version instead of half understanding it. Changes within a
  version only add keys.
- Every object has the `id` the server gave it. `schema diff` matches by id,
  never by name.
- A field has `id`, `name`, `type` (the field type ids of the web app, such
  as `text`, `number`, `singleSelect`, `link`), and, when set, `primary`,
  `required`, `unique`, `description`, `default` and `options`. `options`
  depends on the type: the choices of a select field, the target table and
  field of a link, and so on. Links are fields of type `link`; their
  `options` name the table they point to by id. Fields come in column order.
- A view has `id`, `name`, `kind` (`grid`, `kanban`, `calendar`, `gallery`,
  `form`, `list`), `locked` and `config`. Only shared views are included.
- A table that is not an ordinary one has a `storage` key: `kind`
  (`time_series` or `summary`), `timeField` and `seriesFields` (field names),
  `partitionWidth`, `historyPerRecord`, `dedupe`, `retentionDays` and
  `summaryOf` (the source table of a summary). A link field of a table to
  itself may carry `"hierarchy": true` (the field holds the parent of a
  record), and a text field that is searchable by meaning `"embedding": true`.
  `retentionDays`, `summaryOf` and `embedding` are recorded intent: `schema
  apply` lists them for a person to confirm in the app instead of doing them.
- **Unknown keys are kept** when the client reads a file and writes it again,
  and **ignored** by the diff. A later version can add keys without breaking
  older clients or their diffs.

## Page files

`deskdb pages pull` writes one JSON file per page, so that the pages of a base
can be kept in version control next to its schema file. See
[`PAGES.md`](PAGES.md) for what a document holds.

```json
{
  "version": 1,
  "base": { "id": "…", "name": "Projects" },
  "page": { "id": "…", "name": "My tasks", "icon": "", "version": 3 },
  "document": {
    "version": 1,
    "blocks": [
      { "id": "b1", "type": "heading", "x": 0, "y": 0, "w": 12, "h": 1, "props": { "text": "My tasks" } }
    ]
  },
  "names": { "…": "Tasks.Status" }
}
```

- `version` at the top is the version of this file format, 1 today.
  `page.version` is the version of the page that was pulled. `push` compares it
  with the server's and refuses a page that somebody changed in between.
- `document` is the page's document as the API has it. Edit this, `page.name`
  and `page.icon`.
- `names` says what the ids in the document are called: tables, fields, select
  options, views, pages and automations. These are **comments for people**.
  The ids count. `diff` and `push` print a note when a name no longer fits its
  id, for example after a field was renamed. Changing a name in the file
  changes nothing: to use another field, write its id.
- A file is named after its page, such as `my-tasks.page.json`. Only letters,
  digits and dashes of the page's name are used. A later pull writes the same
  page to the same file, also after a rename, and replaces edits you have not
  pushed. Pulling never deletes a file.
- `"readOnly": true` marks a page pulled by somebody who may not change it.
  Such a file may lack what is hidden from them, so `push` refuses to write it.
- A file belongs to one base and one page. `diff` and `push` refuse a file of
  another base. A file whose page is in the trash or gone is refused by `push`
  and shows as `- page` in `diff`.

A push is a version of the page like a save in the app: it is in the page's
version history and can be restored or undone. Its source there is `api`, as
for every request with a token; the token's last use says `cli`.

## Examples

### 1. An agent reads a table

```sh
export DESKDB_URL=https://db.example.org
export DESKDB_TOKEN_FILE=/run/secrets/deskdb-token

deskdb bases --json
deskdb query Projects Tasks --filter '{"operator":"and","args":[{"fieldId":"Status","operator":"eq","value":"Open"}]}' \
  --sort -Due --fields Name,Due,Owner --limit 20 --json
```

The second command prints one JSON object per line:
`{"id":"…","values":{"Name":"Fix bug","Due":"2026-12-24"}}`. The filter names a
field by its name; ids work as well.

### 2. A schema file in version control

```sh
deskdb schema pull Projects -o deskdb/projects.schema.json
git add deskdb/projects.schema.json && git commit -m "Pin the Projects schema"

# later, in CI or by hand: what changed in the base since?
deskdb schema diff Projects deskdb/projects.schema.json
```

```text
~ rename field Tasks.Points -> Effort
+ field Tasks.Remarks
+ table Sprints
```

`+` is in the base only, `-` in the file only. On an unchanged base the
output is `No differences.`

### 3. Move a table in and out

```sh
deskdb export Projects Tasks -o tasks.csv
deskdb import Projects "Tasks (archive)" tasks.csv --dry-run
deskdb import Projects "Tasks (archive)" tasks.csv --create-fields
```

The dry run prints how each column would be mapped and how many rows the file
has, and changes nothing. The import prints how many records it created and
which columns it left out. If rows are invalid, nothing is imported and each
problem is listed with its row, unless `--skip-invalid` is given.

### 4. Change a page in version control

```sh
deskdb pages pull Projects -o deskdb/pages
git add deskdb/pages && git commit -m "Pin the pages of Projects"

# edit deskdb/pages/my-tasks.page.json, then:
deskdb pages push Projects deskdb/pages --dry-run
deskdb pages push Projects deskdb/pages
deskdb pages diff Projects deskdb/pages     # No differences.
```

```text
deskdb/pages/my-tasks.page.json (My tasks): would push over version 3
  change block b1 (heading): props.text "My tasks" -> "Open tasks"
  add block b4 (metric)
```

Pushing needs a token that may change the structure of the base.

## Limits

- `schema apply` only adds (tables, fields, a time series, a hierarchy mark); it never renames, converts or removes, and leaves retention, summary tables, search by meaning and conversions to a person in the app.
- Attachments are not part of `export` and `import`.
- `pages push` changes existing pages only. Creating, deleting and ordering pages, and who sees a page, are done in the app or with the API.
- The client does not follow table changes (WebSocket); see
  [`API.md`](API.md#realtime) for that.
