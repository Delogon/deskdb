# Claude Code

Checked 2026-12-06 against [Claude Code: MCP](https://code.claude.com/docs/en/mcp).

## Prerequisites

The endpoint is on and you have a token. See the [overview](README.md).

## Configure

Put the token in an environment variable, then add the server:

```sh
export DESKDB_TOKEN="dsk_..."
claude mcp add --transport http deskdb https://db.example.org/mcp \
  --header "Authorization: Bearer $DESKDB_TOKEN"
```

This stores the server for you in this project. Add `--scope user` to have it in every project. To share it with a team through the file `.mcp.json`, write the token as a variable so that it is not committed:

```json
{
  "mcpServers": {
    "deskdb": {
      "type": "http",
      "url": "https://db.example.org/mcp",
      "headers": { "Authorization": "Bearer ${DESKDB_TOKEN}" }
    }
  }
}
```

Each person sets `DESKDB_TOKEN` to a token of their own.

## Check

```sh
claude mcp list
```

`deskdb` should say Connected. Inside a session, `/mcp` shows the same and the tools. Then ask "List my DeskDB bases".

## Common errors

- Failed to connect with 401: the token is wrong. `claude mcp add` saves it without testing it.
- A literal `${DESKDB_TOKEN}` arrives at the server: the variable was not set in the shell that started `claude`. Claude Code warns about it.
- Do not use `ANTHROPIC_API_KEY` or similar names for the variable; Claude Code reads those as empty for remote servers.
- A project server in `.mcp.json` waits for your approval: start `claude` interactively once.

The [skill for DeskDB](../../skills/deskdb/SKILL.md) can be copied to `.claude/skills/deskdb` so that Claude Code knows how to use the tools well.
