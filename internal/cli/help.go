package cli

import (
	"fmt"
	"sort"
	"strings"
)

// The help texts are the texts of docs/CLI.md: a test checks that the page
// contains each of them word for word. Edit both together.
var helpTexts = map[string]string{
	"login": `deskdb login [--url ADDRESS] [--json]

Saves the address of a DeskDB server and an API token as the profile of this
user, then checks both and lists the bases the token reaches. Create the
token in the web app (API tokens in the account menu of the header).

The address comes from --url, DESKDB_URL, or a prompt. The token comes from
DESKDB_TOKEN, from the file named by DESKDB_TOKEN_FILE, or from a prompt that
does not echo it (a line on standard input when there is no terminal). It is
never a command-line flag, so it does not show in the process list.

The profile is a file with mode 0600 in your configuration directory
(~/.config/deskdb/cli.json on Linux).
`,
	"logout": `deskdb logout

Removes the saved profile. The token itself stays valid until it expires or
you revoke it in the web app.
`,
	"whoami": `deskdb whoami [--json]

Shows which server the client talks to and which bases the token reaches.
`,
	"bases": `deskdb bases [--json]

Lists the workspaces, bases and tables the token reaches, one table per line.
A base or table may be named by its name or its id in every other command;
"workspace/base" tells apart two bases of the same name.
`,
	"schema": `deskdb schema pull <base> [-o file]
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
`,
	"health": `deskdb health <base> [--all] [--json]

Prints the table health of a base: for each table its size class, an estimate
of its records, the disk it uses, its growth per day and the number of open
findings, then one line per finding with what it is about and what its action
is. Applying or dismissing a finding is done in the app. --all also lists
dismissed findings.
`,
	"query": `deskdb query <base> <table> [--filter json] [--sort fields] [--fields names]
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
`,
	"export": `deskdb export <base> <table> -o <file> [--format csv|xlsx|json] [--json]

Writes a table to a file with the server's export. The format follows the
file extension (.xlsx, .json, else CSV) unless --format says otherwise.
-o - writes CSV or JSON to standard output.
`,
	"import": `deskdb import <base> <table> <file> [--dry-run] [--mode append|upsert|replace]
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
`,
}

// commandOrder is the order of the overview.
var commandOrder = []string{"login", "logout", "whoami", "bases", "schema", "query", "export", "import", "health", "ingest"}

var summaries = map[string]string{
	"login":  "Save the server address and token as a profile and check them",
	"logout": "Remove the saved profile",
	"whoami": "Show the server and the bases the token reaches",
	"bases":  "List workspaces, bases and tables",
	"schema": "Pull a base's structure to a file, diff it against a file, or apply what is additive",
	"query":  "Print records as a table, JSON lines or CSV",
	"export": "Write a table to a CSV, XLSX or JSON file",
	"import": "Import a CSV or XLSX file into a table (--dry-run to preview)",
	"health": "Print the table health of a base",
}

// UsageLines are the lines of the command overview, one per command, for the
// usage text of the deskdb binary.
func UsageLines() string {
	var sb strings.Builder
	for _, c := range commandOrder {
		fmt.Fprintf(&sb, "  deskdb %-12s %s\n", c, summaries[c])
	}
	return sb.String()
}

// TopLevelHelp is the overview of all commands.
func TopLevelHelp() string {
	return `deskdb-cli: command-line client for a DeskDB server.

Usage: deskdb <command> [arguments]

` + UsageLines() + `
Every command takes --json for machine output. Exit code 0 means success,
1 a refused request (the server's reason goes to standard error), 2 a wrong
command line. "deskdb help <command>" explains one command; the same texts are
in docs/CLI.md.

Configuration: DESKDB_URL and DESKDB_TOKEN (or DESKDB_TOKEN_FILE), or the
profile that "deskdb login" saves.
`
}

func helpText(cmd string) string {
	if t, ok := helpTexts[cmd]; ok {
		return t
	}
	return TopLevelHelp()
}

// HelpTopics lists the commands that have a help text, sorted.
func HelpTopics() []string {
	out := make([]string, 0, len(helpTexts))
	for k := range helpTexts {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// HelpText returns the help text of one command and whether there is one.
func HelpText(cmd string) (string, bool) {
	t, ok := helpTexts[cmd]
	return t, ok
}

func runHelp(args []string, env Env) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(env.Stdout, TopLevelHelp())
		return ExitOK
	}
	t, ok := helpTexts[args[0]]
	if !ok {
		_, _ = fmt.Fprintf(env.Stderr, "no help for %q\n\n%s", args[0], TopLevelHelp())
		return ExitUsage
	}
	_, _ = fmt.Fprint(env.Stdout, t)
	return ExitOK
}
