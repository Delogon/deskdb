# Permissions

Every member of a workspace has one of five roles. The role decides what the
member may do with everything in the workspace. This page is the reference;
`internal/authz` holds the same matrix in code, and
`TestTheRoleMatrix` pins it.

## Roles

| Role      | In short                                                        |
| --------- | --------------------------------------------------------------- |
| Owner     | Everything, including making, changing and removing owners.     |
| Admin     | Everything except touching owners.                              |
| Editor    | Changes records and the structure: bases, tables, fields, views.|
| Commenter | Reads everything and comments on records.                       |
| Viewer    | Reads everything.                                               |

Every role may also keep personal views, export what it can read, and leave
the workspace.

## The matrix

Each endpoint checks exactly one action before it reads or changes anything.
A role allows an action or it does not; nothing else is consulted.

| Action             | What it covers                                                                       | Owner | Admin | Editor | Commenter | Viewer |
| ------------------ | ------------------------------------------------------------------------------------ | :---: | :---: | :----: | :-------: | :----: |
| `workspace.read`   | See the workspace, its members, bases, tables, fields, shared views, records and their history, attachments, search, overview and trash | ✓ | ✓ | ✓ | ✓ | ✓ |
| `workspace.update` | Rename the workspace                                                                 | ✓ | ✓ |   |   |   |
| `members.manage`   | Change a member's role, remove a member                                              | ✓ | ✓ |   |   |   |
| `schema.edit`      | Create, rename, reorder, duplicate and trash bases, tables and fields; convert fields; manage select options; import a base template | ✓ | ✓ | ✓ |   |   |
| `views.edit`       | Create, change, lock, reorder, duplicate and remove views shared with the workspace, including a form's questions | ✓ | ✓ | ✓ |   |   |
| `views.personal`   | The same for one's own personal views                                                | ✓ | ✓ | ✓ | ✓ | ✓ |
| `records.write`    | Create, change and delete records; upload and remove attachments; submit a form from inside the app | ✓ | ✓ | ✓ |   |   |
| `comments.write`   | Comment on records (arrives with record comments)                                    | ✓ | ✓ | ✓ | ✓ |   |
| `share.manage`     | Publish and revoke read-only view links and public forms                             | ✓ | ✓ |   |   |   |
| `webhooks.manage`  | Create, change, rotate and delete a base's webhooks; read their delivery log; redeliver ([WEBHOOKS.md](WEBHOOKS.md)) | ✓ | ✓ |   |   |   |
| `data.import`      | Preview and run an import into a table                                               | ✓ | ✓ | ✓ |   |   |
| `data.export`      | Export a table or view, export a base template                                       | ✓ | ✓ | ✓ | ✓ | ✓ |
| `trash.restore`    | Restore from the trash                                                               | ✓ | ✓ | ✓ |   |   |
| `trash.purge`      | Delete from the trash for good                                                       | ✓ | ✓ |   |   |   |
| `security.manage`  | Require two-factor authentication of the workspace's members                         | ✓ |   |   |   |   |
| `automations.manage` | Create, change, turn on or off and delete a base's automations, and read their run history (docs/AUTOMATIONS.md) | ✓ | ✓ | ✓ |   |   |
| `audit.read`       | Read and export the workspace audit log ([`AUDIT.md`](AUDIT.md))                      | ✓ | ✓ |   |   |   |

An import that creates new fields also needs `schema.edit`, which every role
with `data.import` has.

## By object

| Object      | Owner, Admin                   | Editor                         | Commenter            | Viewer               |
| ----------- | ------------------------------ | ------------------------------ | -------------------- | -------------------- |
| Workspace   | read, rename, manage members   | read                           | read                 | read                 |
| Bases       | create, change, trash, template| create, change, trash, template| read, export template| read, export template|
| Tables      | create, change, trash          | create, change, trash          | read                 | read                 |
| Fields      | create, change, convert, trash | create, change, convert, trash | read                 | read                 |
| Views       | shared and personal            | shared and personal            | personal only        | personal only        |
| Records     | read, write                    | read, write                    | read                 | read                 |
| Comments    | write                          | write                          | write                | read                 |
| Share links | publish, revoke                | —                              | —                    | —                    |
| Webhooks    | create, change, delete, log    | —                              | —                    | —                    |
| Forms       | edit, publish, revoke, submit  | edit, submit                   | —                    | —                    |
| Imports     | yes                            | yes                            | —                    | —                    |
| Exports     | yes                            | yes                            | yes                  | yes                  |
| Trash       | list, restore, purge           | list, restore                  | list                 | list                 |
| Automations | manage, read runs              | manage, read runs              | —                    | —                    |
| Audit log   | read, export                   | —                              | —                    | —                    |

Restoring or purging one's own personal view from the trash counts as
`views.personal`, so every role may do it.

An automation runs as its owner, the last member who set it up or turned it
on, with the owner's role at the time of the run. If that role no longer
allows `automations.manage`, the run fails; each action is also held to the
owner's role, so a run may write records only where the owner may.

## Members

- Owners and admins change roles and remove members (`members.manage`).
- Only an owner may make someone an owner, or change or remove an owner.
- A workspace always keeps an owner: the last owner can be neither demoted
  nor removed, and cannot leave. Concurrent requests are serialised, so two
  owners leaving at once leave one behind.
- Anyone may leave (`POST /workspaces/{id}/leave`, or removing oneself).

A change takes effect on the member's next request: every request reads the
role afresh. Realtime connections of a removed member close within the
30-second recheck. Open web app sessions learn of the change from the
workspace's realtime event and show the new controls.

## API tokens

A personal access token acts for its owner, limited by its scopes. Each scope
names one workspace and gives `read` or `write` access:

- `read` allows only `workspace.read`, `data.export` and `audit.read`, the
  actions that change nothing.
- `write` allows every action.

Either way the owner's role is checked as well, on every request: a token
does what **both** its scope and the owner's current role allow. Lowering a
role or removing a member takes effect on the member's tokens with the next
request, and a workspace outside the token's scopes is answered as if it did
not exist. `GET /workspaces` and `GET /workspaces/{id}` show a token only the
workspaces in its scopes, with the capabilities of the scope.

Managing tokens, signing out, realtime tickets and creating workspaces take a
session; a token gets 403. Creating a token also needs a sign-in within the
last 15 minutes, and a token counts as two-factor only when the session that
created it did. See [`API.md`](API.md) and [`TWO_FACTOR.md`](TWO_FACTOR.md).

## Two-factor requirement

An owner may require two-factor authentication in a workspace
(`security.manage`). A member whose session, or API token, was not made with
two factors is then refused every action in the workspace with 403 and
problem type `urn:deskdb:problem:two-factor-required`, until they set up a
factor and sign in again. The workspace stays in their list, marked
`requireTwoFactor`, and the web app guides them to set one up. A non-member
still gets 404. See [`TWO_FACTOR.md`](TWO_FACTOR.md).

## Notifications

The inbox belongs to its user and spans workspaces, so its endpoints check no
action. Each entry is checked instead, every time the inbox is read: an entry
about something the user can no longer read (they left the workspace, or the
table is in the trash) is shown without any of its content, and an e-mail
digest leaves it out. `notifications.Visibility` is the one place this is
decided; see [`NOTIFICATIONS.md`](NOTIFICATIONS.md).

## How refusals look

- Not a member of the workspace, or the object does not exist: **404**, in
  the same words for both, so nobody learns what exists elsewhere. The same
  for a workspace outside an API token's scopes.
- A member whose role does not allow the action: **403** "Your role in this
  workspace does not allow this." The member can already see the object.
- A token whose scope does not allow an action the role would: **403** "This
  API token's scope does not allow this."
- A workspace that requires two factors, and a session or token without
  them: **403** with problem type `urn:deskdb:problem:two-factor-required`.

## For developers

- Call `authz.Service.Check(ctx, userID, workspaceID, action)` (or `Require`
  for the membership) before touching data, or pass the action to the
  table loaders (`tables.Get`, `GetWithSchemaLock`, `GetForMetadataUpdate`).
  There is no check without an action, and an action missing from the matrix
  is refused to everyone.
- `GET /auth/session` and `GET /workspaces` list each workspace's `role` and
  `capabilities`; the web app shows only the controls they allow.
- A new endpoint adds a case to `roleCases` in
  `internal/integration/roles_test.go`: it is tried as every role and as a
  stranger, and again with a read and a write token of every role
  (`TestTokenScopesIntersectTheRoleMatrix`). `TestEveryEndpointIsInTheRoleMatrix`
  fails until it does.
- `Require` applies a token's scopes itself. Code that reads a role some other
  way, as the member endpoints do under their lock, calls `authz.CheckScope`
  too. An action that changes something must not be listed in
  `authz.ReadOnly`.
- Upgrading from M2 makes every existing member an owner, which is what they
  could do before.
