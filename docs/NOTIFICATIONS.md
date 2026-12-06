# Notifications

Status: milestone M3, issue #51. Companion to [`JOBS.md`](JOBS.md) and
[`PERMISSIONS.md`](PERMISSIONS.md). This is the handoff for every module that
tells a user about something: comment mentions and replies (#55), automation
failure alerts (#54), the automation action "notify a user" (#50) and
invitations.

`internal/notifications` keeps one inbox per user, pushes changes to the
user's open tabs, e-mails digests through the job queue and remembers what
each user wants to receive. Migration `0020_notifications.sql`.

## Sending a notification (Go)

Call `Notify` inside the transaction of the change the notification is about,
so it exists exactly when the change commits:

```go
id, err := app.Notifications.Notify(ctx, tx, notifications.Notification{
    Recipient: mentionedUserID,
    Kind:      notifications.KindMention,
    Actor:     actor.UserID, // uuid.Nil for an automation
    Target: notifications.Target{
        WorkspaceID: workspaceID, // required
        TableID:     tableID,     // the base is filled in from the table
        RecordID:    recordID,
        CommentID:   commentID,
    },
    Title:   recordPrimaryValue, // required; what it is about, cut to 200 characters
    Excerpt: commentText,        // optional; cut to 500 characters
})
```

The module receives the service when the app is built (`app.Notifications`,
built after `app.Mail` in `internal/app/app.go`).

- `id` is `uuid.Nil`, with no error, when nothing was sent on purpose: the
  recipient is the actor, has turned the kind off, or cannot see the target.
  Callers need not check any of that first.
- An error means a mistake by the caller (unknown kind, no recipient, title or
  workspace; a table that is not in the workspace) or a database failure. It
  should roll back the caller's transaction like any other.
- Pass the recipient's view of the title. Do not put anything in `Title` or
  `Excerpt` that the recipient could not read in the app.

### Kinds

| Kind | Sent by | Default | Target |
| --- | --- | --- | --- |
| `mention` | comments (#55): someone @mentioned the user | e-mail | table, record, comment |
| `comment` | comments (#55): a comment on a record the user follows | in app | table, record, comment |
| `invitation` | members: someone added the user to a workspace | e-mail | workspace |
| `automationFailed` | automations (#54): an automation the user owns failed | e-mail | base, automation |
| `automationNotify` | automations (#50): the "notify a user" action | e-mail | whatever the automation is about |
| `aiPersonalOff` | AI (M6-A21): the instance's provider changed, so "Personal data may be sent to the AI provider" went off in a workspace the user owns | e-mail | workspace |

A new kind is added to `Kinds` and `kindDefaults` in
`internal/notifications/notifications.go`, to the `enum` tags in
`internal/api/notifications.go`, to the `headline` of the
`internal/mail/templates/notifications.*` templates and to
`notificationHeadline` and `kindLabel` in
`web/src/components/NotificationsPanel.tsx`.

### Links

The inbox and the e-mail link to the same path (`linkTo`):

| Target | Path |
| --- | --- |
| table + record (+ comment) | `/bases/{base}/tables/{table}?record={record}` (`&comment={comment}`) |
| table | `/bases/{base}/tables/{table}` |
| base + automation | `/bases/{base}?automation={automation}` |
| base | `/bases/{base}` |
| workspace only | `/?workspace={workspace}` |

The web app opens the record's drawer from `record` and highlights the comment
named by `comment` (docs/COMMENTS.md), and the automation from `automation`
(#54); a feature can change `linkTo` to choose another address.

## Who sees what

`Visibility` in `internal/notifications/visibility.go` is the one place where
notification content meets permissions. It is asked

1. by `Notify`, which creates nothing when the recipient cannot see the target;
2. by the inbox, on every read: an entry the user can no longer see is listed
   with `available: false` and without its title, excerpt, actor, workspace,
   target or link, so it reveals nothing but its kind and time;
3. by the digest, just before sending: such entries are left out.

The default allows a target when the user's role in its workspace allows
`workspace.read` and its base and table are neither in the trash nor gone.
Leaving or being removed from the workspace therefore hides everything at
once; deleting the workspace deletes the entries.

**Granular permissions (#47)** narrow it: `permissions.NotificationVisibility`
wraps the default (`notifications.WorkspaceVisibility()`) and is installed
with `Service.SetVisibility` in `internal/app/app.go`. An entry about a table
hidden from the user's role in the base, or about a record in it, is
unavailable (docs/PERMISSIONS.md). **Comments (#55)** wrap that in turn
(`comments.NotificationVisibility`): an entry about a deleted comment, or a
comment on a record in the trash, is unavailable. **Automations (#50)**
can do the same to check that the automation still exists.

**Texts that quote fields** are judged when they are read as well. A
notification keeps the fields its title and excerpt quote (`title_fields`,
`excerpt_fields`): the record's primary field for a comment or mention titled
with the record's label, and every field whose value an automation's
"notify a user" text could read when its subject or message uses a
reference. Each time the inbox or the digest shows the entry, it asks
`notifications.FieldVisibility` whether the reader may still see those fields
in clear; when not (a field hidden by a rule, personal data they may not see,
given to them only masked or as a pseudonym, or gone), the title is the
table's name and the excerpt is left out. A permission taken away or a field
marked as personal data later therefore also reaches entries made before.

### Two-factor workspaces

For a workspace that requires two-factor authentication, a session or token
that was not signed in with it sees the inbox entries of that workspace as
unavailable: kind, time and read state only, as for a lost permission. The
page's `twoFactorHidden` counts them so the app can show a hint to set up a
factor. Work the server does on its own (`Notify`, the digest) carries no
credential mark and is not held to this: e-mail digests are sent out of band
and still contain the entries the recipient may read.

## Inbox and realtime

The inbox is the signed-in user's own and spans workspaces, so its endpoints
check no workspace action (they are listed in `notInTheMatrix` in
`internal/integration/roles_test.go`) and need a session; an API token gets
403, because its scopes cover only some workspaces.

| Request | |
| --- | --- |
| `GET /api/v1/notifications?limit=&cursor=&unread=` | A page of the inbox, newest first, with the unread count. |
| `GET /api/v1/notifications/unread-count` | The badge on the bell. |
| `PATCH /api/v1/notifications/{id}` `{"read": true}` | Mark one read or unread. Another user's entry is 404. |
| `POST /api/v1/notifications/read-all` | Mark all read. |
| `GET` / `PUT /api/v1/notifications/preferences` | The channel per kind: `inApp`, `email` or `off`. |
| `POST /api/v1/notifications/unsubscribe` `{"token", "all"}` | The unsubscribe link of a digest; no session needed. |

Every new entry and every change of read state adds an outbox event on topic
`user`, keyed by the user's id. A realtime client follows its own inbox with
`{"type":"subscribe","resource":"user","id":"<own user id>"}` and then hears
`notifications.changed`, with no content; it fetches the inbox again. Any
other user id is answered as not found.

The web app shows a bell with the unread count in the header. The panel groups
entries about the same object, opens the record, comment or automation they
link to and marks them read, and has the settings per kind behind it.

## E-mail

A kind whose channel is `email` also goes into the user's next **digest**:

- The first such notification creates a row in `deskdb.notification_digests`
  and a `notifications.digest` job due two minutes later. Notifications that
  arrive before it runs join it, so a burst becomes one e-mail.
- The job takes everything pending for the user and sends what is still
  unread, still wanted by e-mail and still visible, in one message (template
  `notifications`, at most 20 entries listed, the rest counted). The rest is
  marked `dropped`. Mail goes through `internal/mail`, so without SMTP it is
  recorded as skipped like any other mail.
- The job and the mail it enqueues commit together, so a retry never sends
  twice.
- Every digest carries an **unsubscribe link** (`/unsubscribe/{token}`). Only
  the token's hash is stored, and it works for a year. The page changes
  nothing until a button is pressed (mail scanners follow links): one turns
  e-mail off for the kinds in that digest, the other for every kind. The
  kinds stay in the inbox (`inApp`). A link to the preferences opens them in
  the app (`/?notifications=preferences`).

Not done yet: a `List-Unsubscribe` header for one-click unsubscribing from the
mail client (RFC 8058), and per-user language for the e-mail (users have no
language setting yet, so it is English).

## Retention

A daily job (`notifications.cleanup`, schedule `notifications-retention`)
removes entries older than 180 days and expired unsubscribe links.
