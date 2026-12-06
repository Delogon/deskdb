# Open WebUI

Checked 2026-12-06 against the [Open WebUI MCP documentation](https://docs.openwebui.com/features/extensibility/mcp.md).

## Prerequisites

The endpoint is on and you have a token ([overview](README.md)). Open WebUI 0.6.31 or newer, an admin account, and a model that can call tools. Open WebUI's backend must reach your DeskDB address: from a container, `localhost` is the container itself.

## Configure

1. Open **Settings > Integrations** as an admin.
2. Under **External Tool Servers** choose **Add Connection**.
3. Set **Type** to **MCP (Streamable HTTP)**, not OpenAPI.
4. **Server URL**: `https://db.example.org/mcp`.
5. **Auth**: **Bearer**, and paste the token in **Key**.
6. Save.

Only admins add servers; then you can allow chosen users or groups to use it. Set `WEBUI_SECRET_KEY` in your Open WebUI deployment, or stored connections stop working after a restart.

## Check

Start a chat, switch the DeskDB tools on, and ask "List my DeskDB bases".

## Common errors

- Connection errors with an empty function name filter: enter a single comma in the filter.
- An empty `Authorization` header: Bearer was chosen without a key.
- Open WebUI shows no tool calls: the model does not support tools, or tool calling is not set to native for it.
