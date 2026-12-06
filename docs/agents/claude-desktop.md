# Claude Desktop

Checked 2026-12-06 against [Add a connector that isn't in the directory](https://claude.com/docs/connectors/custom/add-unlisted) and the [mcp-remote](https://unpkg.com/mcp-remote@0.16.6/README.md) readme.

Claude Desktop has two ways to reach DeskDB. Pick the first that fits.

## Way 1: the local bridge (works for every server)

`deskdb mcp` is a small program that Claude Desktop starts. It passes each message to your server with your token. It is part of the `deskdb` binary and of `deskdb-cli`; install either on the computer that runs Claude Desktop ([CLI.md](../CLI.md)).

Open **Settings > Developer > Edit Config** and add to `claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "deskdb": {
      "command": "deskdb",
      "args": ["mcp"],
      "env": {
        "DESKDB_URL": "https://db.example.org",
        "DESKDB_TOKEN": "dsk_..."
      }
    }
  }
}
```

Restart Claude Desktop. If you used `deskdb login`, the saved profile is used and the `env` block can go. Use the full path of `deskdb` as `command` if Claude Desktop cannot find it.

## Way 2: no DeskDB program on the computer (`mcp-remote`)

This needs Node.js 18 or newer.

```json
{
  "mcpServers": {
    "deskdb": {
      "command": "npx",
      "args": ["-y", "mcp-remote", "https://db.example.org/mcp", "--transport", "http-only",
               "--header", "Authorization:${DESKDB_AUTH}"],
      "env": { "DESKDB_AUTH": "Bearer dsk_..." }
    }
  }
}
```

The value with the space is in `env` on purpose: spaces in `args` can get mangled on Windows.

## A custom connector from Claude's cloud

A custom connector added under **Customize > Connectors** is called from Anthropic's servers, so it needs a public HTTPS address. Sending a fixed `Authorization` header there is a beta feature that not every account has. For claude.ai and the cloud path see the guide for web chats.

## Check

After the restart, open a new chat. The tools menu lists `deskdb`. Ask "List my DeskDB bases".

## Common errors

- No `deskdb` entry: the JSON is invalid (a trailing comma) or the file was saved in another place. Use **Edit Config** to open the right file.
- "spawn deskdb ENOENT": Claude Desktop does not find the program. Give the full path.
- The bridge reports a 401 or "MCP switched off" as an error in the server log: see the [overview](README.md#errors-that-look-alike-in-every-client).
