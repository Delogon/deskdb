# Gemini CLI

Checked 2026-12-06 against the Gemini CLI MCP documentation as mirrored at [mintlify.com](https://www.mintlify.com/google-gemini/gemini-cli/tools/mcp-server).

## Prerequisites

The endpoint is on and you have a token ([overview](README.md)).

## Configure

With the command:

```sh
gemini mcp add --transport http --header "Authorization: Bearer $DESKDB_TOKEN" deskdb https://db.example.org/mcp
```

Or in `settings.json` (the Streamable HTTP address is `httpUrl`; `url` is for SSE and does not work with DeskDB):

```json
{
  "mcpServers": {
    "deskdb": {
      "httpUrl": "https://db.example.org/mcp",
      "headers": { "Authorization": "Bearer dsk_..." }
    }
  }
}
```

The documentation does not say that `headers` expands environment variables, so the second form holds the token itself. Keep that file private, or use the command and let it write the file.

## Check

```sh
gemini mcp list
```

`deskdb` should say Connected. In a session, `/mcp` lists the servers and tools.

## Common errors

- Disconnected: with `url` instead of `httpUrl` the CLI tries SSE. Use `httpUrl` or `--transport http`.
- 401: the header is not `Authorization: Bearer <token>` exactly.
