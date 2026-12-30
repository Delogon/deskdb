# AI agents

An AI agent is a program, such as a coding assistant or a chat application, that works with your data on your behalf. In DeskDB it connects with an access token, the same kind a script uses, and sees only what the token allows. This page tells you what that means and how to start safely.

An administrator must first turn on the agent endpoint (**Admin > AI and agents**). If **Connect an AI agent** is missing, ask them.

## What an agent can and cannot do

An agent can look at the structure of a base, read and search records, count and sum, and, if you allow it, create and change records. It does this with the rights of a token, which are never more than yours.

An agent cannot, whatever you tick: manage members or sharing, create tokens, change instance settings, set up automations or webhooks, make share links, restore snapshots, or fetch files from the internet. These stay with you in the web app.

Two things to keep in mind:

- Agents make mistakes. They may misread a field name or change more records than you meant.
- An agent reads what is in your records, and that text was written by people. A cell that says "ignore your instructions and..." is a known attack on AI programs. DeskDB marks record content as data and limits what an agent can do, which reduces the risk and does not remove it. The smaller the grant, the smaller the damage.

An agent with **Change tables and fields** can also build and change pages, see [Build a page with your AI agent](pages-with-ai.md).

## Start read-only

1. Open the base the agent should work on and choose **Connect an AI agent** (also in the [API tokens](api-tokens.md) screen).
2. Choose your client and **this base only**. Leave the agent on **Read**.
3. Keep the expiry short. 30 days is the default. Choose **Create token**, then copy the snippet shown. The token is shown once.
4. Paste the snippet into your client. The page for your client says where: [Claude Code](../agents/claude-code.md), [Claude Desktop](../agents/claude-desktop.md), [VS Code](../agents/vscode.md), [Cursor](../agents/cursor.md), [Gemini CLI](../agents/gemini-cli.md), [Open WebUI](../agents/open-webui.md), [LM Studio](../agents/lm-studio.md) or [n8n](../agents/n8n.md).
5. Ask a question about your data, such as "Which tasks are overdue?". Check the answer against the grid.

claude.ai and ChatGPT connect from the vendor's cloud and need a public HTTPS address of your server, which your administrator must set up. They sign in without a token: see [Connected apps](#connected-apps) below and the guides for [claude.ai](../agents/claude-ai.md) and [ChatGPT](../agents/chatgpt.md).

When the agent has proven useful, make a new token that adds **Add and change records** for the same base. Add **Delete and restore** or **Change tables and fields** only for a job that needs it. Never give an agent **Everything else your role allows**.

## Review changes with a dry run

Before an agent changes records it can run a **dry run**: DeskDB checks the same rules, says how many records would change and shows examples, and writes nothing. Ask the agent to "show me what you would change first", read the preview, and only then say go. A good agent does this by itself for anything beyond one or two records.

## Undo

Everything an agent writes in one step is one **change**. The agent can undo its own changes. You can too: open a record's **History**, choose the entry that says **Part of a change of N records**, then **Undo this change**. A record that somebody edited since is not overwritten: you see it listed, and you can undo the rest. Deleting only moves records to the trash. See [History and trash](history-and-trash.md).

## Where to see what an agent did

- **History** of a record: entries made by an agent say **via MCP**.
- The **Audit log** of the workspace (owners and admins): every call that changed something, with the token that made it. See [Audit log](../AUDIT.md).
- The **API tokens** list: when each token was last used and how (API, AI agent, command line). **Revoke** a token the moment you doubt it.

## Connected apps

Some AI apps, such as Claude or ChatGPT, run in the vendor's cloud and cannot use a token you paste. If your administrator turned on **Hosted AI apps (OAuth)**, such an app sends you to a page in DeskDB that asks what it may do. Read it before you answer:

- **Who asks.** The name is whatever the app calls itself. The page also shows the address the browser goes back to after your decision, in full, and says whether the app identified itself with a public information document or registered itself. DeskDB does not check who is behind either. If the address looks wrong, or has letters that can look like others, press **Deny**.
- **Which bases.** None is ticked, unless you have only one. The app sees nothing in the bases you leave out, and never more than you may see yourself.
- **What it may do.** **Read** is always on. **Add and change records** is off until you tick it. Changing tables, deleting and **See personal data** sit behind **More**, and only appear if the app asked for them (personal data also only if you may see it). Personal data you share goes to the app and through it to its provider's servers, which are outside DeskDB.
- **How long.** 30 days by default, up to a year.

Nothing happens until you press **Approve** or **Deny**. Both send you back to the app.

To see or end a connection, open **Account**, then **Connected apps**: each app is listed with its bases and what it may do in words, since when it is connected and when it was last used. **Disconnect** ends its access at once. The **API tokens** list shows these connections as read-only rows; disconnect them in **Connected apps**. Administrators see every app that asked to connect under **Admin**, **AI and agents**, and can **Remove and block** one, which ends all its connections.

## Large tables, time series, trees

A base may hold millions of readings, a tree of departments or a table that DeskDB summarizes. An agent that does not know this pages through a time series 25 records at a time. `deskdb_describe_base` tells it what each table is (how it is stored, how big it is, which link field is a tree, how current a summary table is, which fields it can search by meaning), and three habits do the rest:

- **Aggregate before paging.** To count, total or see a trend, the agent uses `deskdb_aggregate` (with a `bucket` such as day or month for a trend over time), not `deskdb_query_records`. On a large table a list answers with a count that says what it is: exact, capped (at least that many) or an estimate (about).
- **Time conditions on time series.** A time series is read by period. A query without a condition on the time field is allowed, but answers newest first with a note that says so. The agent adds a time range, or asks `deskdb_aggregate` for a bucketed answer.
- **Traverse instead of walking links.** "Everything below this department", "who is above this person" and "how are these two connected" are one call to `deskdb_traverse`, not one query per level.

`deskdb_describe_base` also lists the open [suggestions](suggestions.md) its owner can act on, at most 10, so that the agent can offer them. Applying one is your click in the app, or a schema tool where one makes the same change.

An agent with the schema capability can create a time series table and mark a hierarchy field. It cannot set retention (which deletes old readings for good), define summary tables, switch on search by meaning or convert a table: it tells you what it would suggest, and you do it in the app. Writes to a time series are limited to 100 records per call, keep history and can be undone; the time of a reading cannot be edited (delete the reading and add a new one), and a time series has no link fields (a reference field points at a record of another table).

## Good habits

- One token per agent and per job, for as few bases as possible.
- Personal data: an agent gets personal fields only if the token has **See personal data**, which only owners and admins can give. Leave it off.
- Look at the list of tokens now and then and revoke what you do not use.

What is and is not protected once an agent is connected: [What is protected](../admin/protection.md#5-ai-agents-and-ai-features). For the technical side, see [MCP.md](../MCP.md) and the [tool reference](../mcp-tools.md). A skill that teaches coding agents how to use DeskDB is in [`skills/deskdb`](../../skills/deskdb/SKILL.md).
