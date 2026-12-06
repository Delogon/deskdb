# LM Studio

Checked 2026-12-06 against the [LM Studio MCP documentation](https://lmstudio.ai/docs/app/mcp).

## Prerequisites

The endpoint is on and you have a token ([overview](README.md)). LM Studio 0.3.17 or newer, and a model that supports tool use. Local models differ a lot in how well they use tools; start with a recent model that is built for it.

## Configure

In the right-hand sidebar open the **Program** tab, choose **Install > Edit mcp.json**, and add:

```json
{
  "mcpServers": {
    "deskdb": {
      "url": "https://db.example.org/mcp",
      "headers": { "Authorization": "Bearer dsk_..." }
    }
  }
}
```

If the file already has servers, paste only the `"deskdb": { ... }` entry between the braces of `mcpServers`. The file holds your token: keep it private.

## Check

Save the file. `deskdb` appears in the Program tab with its tools. In a chat with a tool-capable model, ask "List my DeskDB bases" and confirm the tool call.

## Common errors

- The entry does not load: invalid JSON, or the address is plain `http://` on a network that does not allow it.
- Context overflow or slow answers: a small local model gets a lot of tool text. Use `deskdb_describe_base` with a table list and small `limit` values, or give the token a single base.
