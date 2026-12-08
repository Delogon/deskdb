# Connect an agent to DeskDB

One page per client. Each shows what you need, the configuration, how to check that it works and the usual errors. The person's view (what an agent may do, how to start read-only, undo) is in the [guide for agents](../guide/agents.md).

| Client | Page |
|---|---|
| Claude Code | [claude-code.md](claude-code.md) |
| Claude Desktop | [claude-desktop.md](claude-desktop.md) |
| claude.ai (web, hosted) | [claude-ai.md](claude-ai.md) |
| ChatGPT (web, hosted) | [chatgpt.md](chatgpt.md) |
| VS Code | [vscode.md](vscode.md) |
| Cursor | [cursor.md](cursor.md) |
| Gemini CLI | [gemini-cli.md](gemini-cli.md) |
| Open WebUI | [open-webui.md](open-webui.md) |
| LM Studio | [lm-studio.md](lm-studio.md) |
| n8n | [n8n.md](n8n.md) |

## What every page assumes

- The administrator turned on the endpoint in **Admin > AI and agents**. Its address is `https://<your server>/mcp`, and the examples below write it as `https://db.example.org/mcp`.
- (Not for claude.ai and ChatGPT, which sign in through OAuth and need a [public HTTPS address](../admin/public-address.md).) You made an API token for the agent (**Connect an AI agent** in the base menu, or **API tokens** in the account menu). It looks like `dsk_...`. Give it **Read** only at first.
- DeskDB speaks Streamable HTTP, one POST per call. It does not offer the older SSE transport. A client that only supports SSE needs the local bridge `deskdb mcp` (see [CLI.md](../CLI.md)).
- Keep the token out of files you commit: use an environment variable or the client's secret prompt where the client has one.

## Checking any client by hand

```sh
curl -s https://db.example.org/mcp \
  -H "Authorization: Bearer $DESKDB_TOKEN" \
  -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" \
  -H "MCP-Protocol-Version: 2026-07-28" -H "Mcp-Method: tools/list" \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}'
```

A list of `deskdb_*` tools means the endpoint and the token are fine and the problem is in the client.

## Errors that look alike in every client

| You see | Usually |
|---|---|
| 404 on `/mcp` | The endpoint is off (**Admin > AI and agents**), or the address is wrong. |
| 401 | The token is wrong, expired or revoked, or the `Authorization` header lacks the word `Bearer` and a space. |
| Connected, but no tools or only a few | The token's grant allows only those. A read token shows only the read tools. |
| Certificate or TLS error | The server's address needs a valid HTTPS certificate; see [reverse proxies](../admin/reverse-proxy.md). |
| A tool says "not found" for a base | The token does not reach that base. |

Steps were checked against each client's own documentation on 2026-12-06; client menus change, so the pages name the documentation they follow.
