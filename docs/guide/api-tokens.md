# API tokens

An API token lets a script or another program use DeskDB for you, without your password. Use one for a nightly sync, a report, or an integration. If you are not a developer, you can skip this page. Give it to the person who builds the integration.

## Create a token

1. Open **API tokens** from the header (the key icon).
2. Enter a **Token name** that says what it is for, such as "Nightly sync".
3. Choose **Expires after**: 7, 30 or 90 days, or 1 year.
4. Under **Access**, choose for each workspace: **No access**, **Read** or **Read and write**. Give access to at least one workspace.
5. Choose **Create token**. DeskDB may ask you to confirm your password first.
6. **Copy your new token now.** It looks like `dsk_…` and is shown only once. Use **Copy token**, store it in a password manager or the secret store of the program, then choose **Done**.

If you lose the token, you cannot see it again. Revoke it and create a new one.

## What a token can do

A token can do what **both** its access and your current role allow. A **Read** token can read and export, nothing else. A **Read and write** token can do everything your role can, except a few things that need you in the app: managing tokens, your account, notifications and creating workspaces. If your role is lowered, or you leave the workspace, your tokens lose that power at once.

## Keep it safe

- Treat a token like a password. Anyone who has it can act as you, within its access.
- Give each program its own token with the least access it needs and a short life.
- Never put a token in a web page, a public repository or a chat.
- The list shows when each token was last used. Choose **Revoke** next to a token that you do not need or that leaked. Expired and revoked tokens stay in the list for a while, marked **Expired** or **Revoked**.

## Use it

The program sends the token in a header: `Authorization: Bearer <token>`. For a first call, paging, filters, errors and rate limits, see the [API getting started](../api/getting-started.md). Your server also has an interactive reference at `/reference`.
