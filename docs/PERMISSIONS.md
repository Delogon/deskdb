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
| `workspace.read`   | See the workspace, its members, bases, tables, fields, shared views, records, attachments, search, overview and trash | ✓ | ✓ | ✓ | ✓ | ✓ |
| `workspace.update` | Rename the workspace                                                                 | ✓ | ✓ |   |   |   |
| `members.manage`   | Change a member's role, remove a member                                              | ✓ | ✓ |   |   |   |
| `schema.edit`      | Create, rename, reorder, duplicate and trash bases, tables and fields; convert fields; manage select options; import a base template | ✓ | ✓ | ✓ |   |   |
| `views.edit`       | Create, change, lock, reorder, duplicate and remove views shared with the workspace, including a form's questions | ✓ | ✓ | ✓ |   |   |
| `views.personal`   | The same for one's own personal views                                                | ✓ | ✓ | ✓ | ✓ | ✓ |
| `records.write`    | Create, change and delete records; upload and remove attachments; submit a form from inside the app | ✓ | ✓ | ✓ |   |   |
| `comments.write`   | Comment on records (arrives with record comments)                                    | ✓ | ✓ | ✓ | ✓ |   |
| `share.manage`     | Publish and revoke read-only view links and public forms                             | ✓ | ✓ |   |   |   |
| `data.import`      | Preview and run an import into a table                                               | ✓ | ✓ | ✓ |   |   |
| `data.export`      | Export a table or view, export a base template                                       | ✓ | ✓ | ✓ | ✓ | ✓ |
| `trash.restore`    | Restore from the trash                                                               | ✓ | ✓ | ✓ |   |   |
| `trash.purge`      | Delete from the trash for good                                                       | ✓ | ✓ |   |   |   |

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
| Forms       | edit, publish, revoke, submit  | edit, submit                   | —                    | —                    |
| Imports     | yes                            | yes                            | —                    | —                    |
| Exports     | yes                            | yes                            | yes                  | yes                  |
| Trash       | list, restore, purge           | list, restore                  | list                 | list                 |

Restoring or purging one's own personal view from the trash counts as
`views.personal`, so every role may do it.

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

## How refusals look

- Not a member of the workspace, or the object does not exist: **404**, in
  the same words for both, so nobody learns what exists elsewhere.
- A member whose role does not allow the action: **403** "Your role in this
  workspace does not allow this." The member can already see the object.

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
  stranger. `TestEveryEndpointIsInTheRoleMatrix` fails until it does.
- Upgrading from M2 makes every existing member an owner, which is what they
  could do before.
