# VS Code

Checked 2026-12-06 against the [VS Code MCP configuration reference](https://code.visualstudio.com/docs/agents/reference/mcp-configuration).

## Prerequisites

The endpoint is on and you have a token ([overview](README.md)). VS Code with GitHub Copilot chat in agent mode.

## Configure

Run **MCP: Open Workspace Folder MCP Configuration** (file `.vscode/mcp.json`) or **MCP: Open User Configuration** for all workspaces, and write:

```json
{
  "inputs": [
    {
      "type": "promptString",
      "id": "deskdb-token",
      "description": "DeskDB API token",
      "password": true
    }
  ],
  "servers": {
    "deskdb": {
      "type": "http",
      "url": "https://db.example.org/mcp",
      "headers": { "Authorization": "Bearer ${input:deskdb-token}" }
    }
  }
}
```

VS Code asks for the token the first time the server starts and stores it securely, so the file can be committed.

## Check

Run **MCP: List Servers** and start `deskdb`. Its tools appear in the chat's tools picker. Ask "List my DeskDB bases" in agent mode and confirm the tool call.

## Common errors

- The server stays stopped: start it from **MCP: List Servers**, which also shows its log.
- 401: **MCP: List Servers** lets you reset stored inputs; enter the token again, without the word `Bearer`.
- Tools missing in a Copilot session that is not the editor's own chat: servers that use `${input:...}` are not forwarded to every kind of session; use the editor chat.
