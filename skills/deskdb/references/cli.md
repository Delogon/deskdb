# The deskdb command line

Use it from a shell when the work is bulk or belongs in version control. It talks to the same server with the same token, so it has the same rights.

## Setup

`DESKDB_URL` and `DESKDB_TOKEN` (or `DESKDB_TOKEN_FILE`, a path to a file holding the token) in the environment, or the profile saved by `deskdb login`. The token is never a command-line flag. Never print it or write it to a file in a repository.

## Commands

- `deskdb bases --json`: workspaces, bases and tables the token reaches.
- `deskdb schema pull <base> [-o file]` and `deskdb schema diff <base> <file>`: the structure of a base as one JSON file, and what differs from it now. There is no push.
- `deskdb query <base> <table> [--filter json] [--sort fields] [--fields names] [--limit n | --all] [--json | --csv]`. JSON output is one `{"id","values"}` object per line.
- `deskdb export <base> <table> -o <file> [--format csv|xlsx|json]`.
- `deskdb import <base> <table> <file> [--dry-run] [--mode append|upsert|replace] [--match field] [--create-fields] [--skip-invalid]`.

Run `deskdb help <command>` for the exact text.

## Rules

- Always run `deskdb import` with `--dry-run` first and show the person the column mapping and row count. `--mode replace` replaces all records: do not use it without an explicit request.
- Exit codes: 0 success, 1 the server refused or was unreachable (the reason is on standard error), 2 a wrong command line.
- A name that fits more than one base or table is an error that lists the candidates with their ids; use `workspace/base` or an id.
- Attachments are not part of export and import.

The full reference is `docs/CLI.md` in the DeskDB repository.
