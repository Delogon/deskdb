# n8n

Checked 2026-12-06 against the [n8n MCP Client documentation](https://docs.n8n.io/integrations/builtin/core-nodes/n8n-nodes-langchain.mcpclient/) and the [MCP Client Tool node](https://docs.n8n.io/integrations/builtin/cluster-nodes/sub-nodes/n8n-nodes-langchain.toolmcp/). The node's documentation did not list its transport options on that day, so check the transport setting in your n8n version.

## Prerequisites

The endpoint is on and you have a token ([overview](README.md)). DeskDB must be reachable from n8n. DeskDB offers Streamable HTTP only: in n8n choose the **HTTP Streamable** transport, not SSE.

## Configure

Use the **MCP Client Tool** node on an AI Agent (the agent chooses tools), or the **MCP Client** node in a plain workflow (you choose the tool).

1. Add the node. **Endpoint** (or **MCP Endpoint URL**): `https://db.example.org/mcp`.
2. **Server Transport**: **HTTP Streamable**.
3. **Authentication**: **Bearer**. Create a credential and paste the token.
4. **Tools to Include**: **Selected**, and pick only the tools the workflow needs, for example `deskdb_query_records`. For an unattended workflow, a read token and read tools only is the safe form.

## Check

Open the node and run it, or run the agent with "List my DeskDB bases". The node lists the tools of the token.

## Common errors

- Connection error with SSE selected: change the transport; DeskDB has no SSE endpoint.
- 401: the credential holds the token with a prefix or spaces. Paste the token alone.
- A workflow that writes records runs without a person watching. Give it a token for one base, ask for `dry_run` in a first run, and look at the change in the record history afterwards.
