# claude.ai (Claude on the web)

Checked 2026-12-06. The steps follow [Add a connector that isn't in the directory](https://claude.com/docs/connectors/custom/add-unlisted) (the copy read was stored on 2026-10-23, so menu names may have moved since). The address `https://claude.ai/oauth/mcp-oauth-client-metadata` was fetched on 2026-12-06 and names `https://claude.ai/api/mcp/auth_callback` as its only redirect address.

claude.ai calls your server from Anthropic's cloud. It cannot use a token you paste into a local file, and it cannot reach `localhost` or an address inside your network. It signs in through DeskDB's OAuth server instead: you approve what it may do on a page of your own DeskDB, and no token is copied by hand.

## What you need

1. **A public HTTPS address** for your instance, one that Anthropic's servers can reach from the internet. Most home and office installs do not have one. [Public address for your instance](../admin/public-address.md) lists the ways to get one and what each exposes. If you cannot or do not want to expose your server, use a local client instead ([Claude Code](claude-code.md) or [Claude Desktop](claude-desktop.md) with the local bridge).
2. **`DESKDB_PUBLIC_ORIGIN` is that `https://` address.** OAuth turns on only with an `https` origin.
3. **MCP is on** (**Admin > AI and agents**) and so is **Hosted AI apps (OAuth)** on the same page. See [OAUTH.md](../OAUTH.md#turn-it-on).
4. **A claude.ai plan that allows custom connectors.** Free accounts can add one. On Team and Enterprise plans an Owner of the organization adds the connector, and each member then signs in with their own DeskDB account.

## Steps in claude.ai

1. Open **Customize > Connectors** and choose **Add custom connector**. (Team and Enterprise Owners: **Organization settings > Connectors**, **Add**, **Custom**.)
2. Enter a name and the **MCP server URL**: `https://db.example.org/mcp`, your public address and `/mcp`.
3. Under **Authentication** choose **Sign in now**. For **OAuth client** choose **Use Claude's published identity** (recommended): DeskDB reads Claude's client description from the address above. **Register automatically** works too. Leave the client ID and secret empty; DeskDB has no client secrets.
4. Choose **Add**, then **Connect**. Your browser opens your DeskDB. Sign in if you are not signed in.
5. Read the consent screen (below) and choose **Approve**. You are sent back to claude.ai.
6. In a chat, open the **+** menu, choose **Connectors** and turn the connector on. Ask "List my DeskDB bases".

## What the consent screen shows

- **Who asks:** the name the app calls itself, the address of its description and the address the browser returns to. For claude.ai that address is `claude.ai`. If the host looks wrong, press **Deny**.
- **Which bases:** none is ticked unless you have only one. The app sees nothing in the bases you leave out.
- **What it may do:** **Read** is always on. **Add and change records** is off until you tick it. Changing tables, deleting and **See personal data** sit behind **More** and appear only when the app asked for them.
- **How long:** 30 days by default, up to a year.

Start with one base and **Read**. [AI agents](../guide/agents.md#connected-apps) explains the page for people, and [What is protected](../admin/protection.md#5-ai-agents-and-ai-features) says what an agent can still reach and what it cannot.

## Disconnect

- In DeskDB: **Account > Connected apps > Disconnect**. Access ends at once. An administrator can also **Remove and block** the app under **Admin > AI and agents**.
- In claude.ai: **Customize > Connectors**, choose the connector, **Remove**. This stops claude.ai from using the connection; end it in DeskDB as well if you want the access gone on your side.

## Errors

| You see | Usually |
|---|---|
| claude.ai cannot add or reach the server | The address is not reachable from the internet, or the certificate is not valid for it. Open `https://db.example.org/mcp` from a phone on mobile data: a 401 answer means it is reachable. |
| The sign-in step fails at once | OAuth is off (**Admin > AI and agents**), or `DESKDB_PUBLIC_ORIGIN` is not `https`. |
| 403 on `/mcp` | A proxy does not pass the original `Host` header ([MCP.md](../MCP.md#the-limits)). |
| Connected, but few tools | The grant you approved allows only those. Read shows the read tools. |
| The connector asks to sign in again | The connection ended: its end date passed, you or an admin disconnected it, or a refresh token was used twice. |
