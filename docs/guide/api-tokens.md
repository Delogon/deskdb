# API tokens

An API token lets a script or another program use DeskDB for you, without your password. Use one for a nightly sync, a report, or an integration. If you are not a developer, you can skip this page. Give it to the person who builds the integration.

## Create a token

1. Open the menu behind your initials in the header and choose **API tokens**.
2. Enter a **Token name** that says what it is for, such as "Nightly sync".
3. Choose **Expires after**: 7, 30 or 90 days, or 1 year.
4. Under **Workspaces and bases**, choose for each workspace: **No access**, **All bases** or **Chosen bases**. With **Chosen bases**, tick the bases the token may reach. It sees nothing of the others. Give access to at least one workspace.
5. For each workspace, tick what the token may do. **Read** is always on. Everything else starts off:
   - **Add and change records**
   - **Change tables and fields**
   - **Delete and restore**
   - Under **More**: **See personal data**. Only owners and admins can give this.
   - Under **Advanced**: **Everything else your role allows** (members, sharing, webhooks, automations and more). Read the warning first. It is not available for chosen bases.
6. Choose **Create token**. DeskDB may ask you to confirm your password first.
7. **Copy your new token now.** It looks like `dsk_…` and is shown only once. Use **Copy token**, store it in a password manager or the secret store of the program, then choose **Done**.

If you lose the token, you cannot see it again. Revoke it and create a new one.

## What a token can do

A token can do what **all** of these allow: your current role, the things you ticked, and the bases you chose. A token with only **Read** can read and export, nothing else. Add **Add and change records** and it can create and change records, but not delete them. Deleting and changing tables and fields are separate boxes. If your role is lowered, or you leave the workspace, your tokens lose that power at once.

Setting retention on a time series table and converting a table need the **Change tables and fields**, **Delete and restore** and **Advanced** boxes together (the last one is the capability called manage), as well as a role that may delete for good.

Something in a base you did not choose answers "not found", as if it did not exist. That holds for the API, search, exports and live updates. Some things always need you in the app: managing tokens, your account, notifications and creating workspaces.

The list shows each token's kind, what it may do in words (for example "Home: Read + Records · CRM, Inventory"), when it was last used and how: through the API, an AI agent (MCP) or the command line.

## Connect an agent

To connect an AI assistant such as Claude Code, Cursor or VS Code, you do not need to make a token by hand. Open **Connect an AI agent**: from **API tokens**, from the robot icon on a base in the workspace overview, or from the command palette. The dialog asks four things and starts with the safe answer to each:

1. Which client you use.
2. Which bases the agent may reach. The base you came from is chosen; you can choose more, or all.
3. What it may do. **Read only** is the default; **Read and change records** is one click away. Changing tables and fields, deleting and, for owners and admins, seeing personal data are under **More**. Managing members, sharing and the like is never offered.
4. How long the token lasts: 30 days by default.

DeskDB then creates the token and shows the text to paste into the client: a command to run, a block for the client's configuration file, or the values to enter in its settings. The token is shown only once, so copy it now. You can revoke it afterwards under **API tokens**, like any other.

If AI agent access is off for the instance, the dialog says so. An instance admin can turn it on from the dialog; everyone else needs to ask their administrator. claude.ai and ChatGPT connect from the vendor's cloud, need a public HTTPS address and sign in through the browser, so they do not use a token.

## Keep it safe

- Treat a token like a password. Anyone who has it can act as you, within what it may do.
- Give each program its own token with the least it needs: few bases, only the boxes it uses, and a short life. Tidying one base does not need the other bases, and almost nothing needs **Advanced**.
- Never put a token in a web page, a public repository or a chat.
- The list shows when each token was last used. Choose **Revoke** next to a token that you do not need or that leaked. Expired and revoked tokens stay in the list for a while, marked **Expired** or **Revoked**.

## Use it

The program sends the token in a header: `Authorization: Bearer <token>`. For a first call, paging, filters, errors and rate limits, see the [API getting started](../api/getting-started.md). Your server also has an interactive reference at `/reference`.
