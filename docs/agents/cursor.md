# Cursor

Checked 2026-12-06. Cursor's own documentation page could not be read that day (it redirected elsewhere), so these steps follow its file format as described by [Zuplo's Cursor guide](https://zuplo.com/docs/mcp-gateway/connect-clients/cursor.md) and the format LM Studio documents as Cursor's. Check **Settings > MCP** against what you see.

## Prerequisites

The endpoint is on and you have a token ([overview](README.md)).

## Configure

Edit `~/.cursor/mcp.json` (all projects) or `.cursor/mcp.json` in a project:

```json
{
  "mcpServers": {
    "deskdb": {
      "url": "https://db.example.org/mcp",
      "headers": { "Authorization": "Bearer ${env:DESKDB_TOKEN}" }
    }
  }
}
```

`${env:NAME}` reads an environment variable, so the token stays out of the file. Start Cursor from a shell where `DESKDB_TOKEN` is set, or write the token into the file in `~/.cursor/mcp.json` only, never into a project file you commit.

## Check

Restart Cursor, open **Settings > MCP**. `deskdb` should be on, with its tools listed. In chat, ask "List my DeskDB bases".

## Common errors

- Failed to connect: the URL is wrong or needs HTTPS; toggle the server off and on, or restart Cursor.
- 401: the variable was not set in the environment Cursor started in (a launcher icon does not see your shell variables).
- Tool list looks stale after a token with more rights: restart Cursor, it caches the list.
