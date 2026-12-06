# ChatGPT

Checked 2026-12-06 against OpenAI's [Add custom MCP server](https://developers.openai.com/api/docs/guides/custom-mcp-server.md) and [Developer mode](https://developers.openai.com/api/docs/guides/developer-mode.md) pages (stored copies dated 2026-12-06). Those pages do not state which ChatGPT plans can add a custom server and do not name the redirect address or the `iss` parameter; those two facts come from DeskDB's own OAuth work and were not confirmed on an OpenAI page: ChatGPT's client description is at `https://chatgpt.com/oauth/client.json` and it returns to `https://chatgpt.com/connector_platform_oauth_redirect`. DeskDB sends `iss` on every redirect. The address `chatgpt.com/oauth/client.json` could not be fetched from the machine that wrote this page, so treat the redirect address as unverified until you see it on the consent screen.

ChatGPT calls your server from OpenAI's cloud. It cannot reach `localhost` or an address inside your network, and it does not take a pasted token. It signs in through DeskDB's OAuth server: you approve what it may do on a page of your own DeskDB.

## What you need

1. **A public HTTPS address** for your instance that OpenAI's servers can reach. See [Public address for your instance](../admin/public-address.md). Without one, use a local client instead ([Open WebUI](open-webui.md), [LM Studio](lm-studio.md), [Claude Code](claude-code.md) and others).
2. **`DESKDB_PUBLIC_ORIGIN` is that `https://` address.**
3. **MCP is on and so is OAuth** (**Admin > AI and agents**, **Hosted AI apps (OAuth)**). See [OAUTH.md](../OAUTH.md#turn-it-on).
4. **ChatGPT on the web, with a plan and workspace settings that allow custom MCP servers.** In a ChatGPT Business, Enterprise or Edu workspace an admin may have to allow it first; workspace permissions and restrictions such as Lockdown apply.

## Steps in ChatGPT

1. In ChatGPT on the web, open **Plugins** (`chatgpt.com/plugins`), choose the plus button and **Add custom MCP server**.
2. Enter a name (for example "DeskDB") and, if you like, a description.
3. Under **Connection**, enter the **Server URL**: `https://db.example.org/mcp`.
4. For authentication choose **OAuth**. If ChatGPT offers a choice of how it identifies itself, choose its client metadata document (CIMD); registering dynamically (DCR) works with DeskDB as well. Enter no client secret.
5. Read the risk warning, choose **I understand and want to continue**, then **Create as a plugin**.
6. Install the plugin. ChatGPT sends you to your DeskDB to sign in and approve. Read the consent screen (below), choose **Approve**, and you are sent back.
7. In a conversation, turn the plugin on and ask "List my DeskDB bases".

Menu names change often; the OpenAI pages above are the authority for them.

## What the consent screen shows

The same screen as for every app: who asks (name, the host of its description, the address the browser returns to), which bases (none ticked unless you have only one), what it may do (**Read** always, **Add and change records** off until ticked, more behind **More**) and how long (30 days by default). Check that the return address is on `chatgpt.com`. If it is not, press **Deny**. See [AI agents](../guide/agents.md#connected-apps).

Start with one base and **Read**. [What is protected](../admin/protection.md#5-ai-agents-and-ai-features) says what an agent can reach and what it cannot.

## Disconnect

- In DeskDB: **Account > Connected apps > Disconnect**. Access ends at once. An administrator can **Remove and block** the app under **Admin > AI and agents**.
- In ChatGPT: remove the plugin. Do the DeskDB step too if you want the access gone on your side.

## Errors

| You see | Usually |
|---|---|
| ChatGPT cannot create the plugin or reach the server | The address is not reachable from the internet, or its certificate is not valid. |
| The sign-in step fails at once | OAuth is off, or `DESKDB_PUBLIC_ORIGIN` is not `https`. |
| 403 on `/mcp` | A proxy does not pass the original `Host` header ([MCP.md](../MCP.md#the-limits)). |
| Few tools | The grant you approved allows only those. |
