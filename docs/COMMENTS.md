# Record comments

Status: milestone M3, issue #55. Members discuss a record in its drawer:
rich-text comments with @mentions of other members and attached files.
`internal/comments` owns them; migration `0024_record_comments.sql`.
Companion to [`PERMISSIONS.md`](PERMISSIONS.md) and
[`NOTIFICATIONS.md`](NOTIFICATIONS.md).

## Who may do what

| | Needs |
| --- | --- |
| Read a record's comments and download their files | `workspace.read` on the record's table |
| Write a comment, add files to it, list whom to mention | `comments.write` (commenters and up) |
| Change a comment or its files | `comments.write`, and being its author |
| Delete a comment | `comments.write`, and being its author or an owner or admin of the base |

Comments follow the table they are on: a table hidden from a role by
granular permissions (#47) hides its comments too. Its comments and their
files answer 404, its members cannot be mentioned there, and nobody hears
about them (see Notifications below). As everywhere, a non-member gets 404 and
a member whose role does not allow the action gets 403.

## Text

The web app writes comments with Tiptap. The server keeps the comment as
HTML, sanitised in `internal/comments/html.go`: paragraphs, line breaks,
bold, italic, underline, strike, inline code, code blocks, quotes, lists,
links (`http`, `https` and `mailto` only; they open in a new tab with
`rel="noopener noreferrer nofollow"`) and mentions. Every other element is
unwrapped to its text, scripts, styles, frames, SVG and MathML are dropped
with their content, and no other attribute survives. A comment must say
something (text or a mention) and may be at most 20,000 characters.

The web app sanitises the HTML again with DOMPurify before showing it
(`web/src/lib/commentHtml.ts`), with the same allow-list.

## Mentions

A mention is `<span data-type="mention" data-id="<user id>">@Name</span>`.
The server keeps it only when the user is a member of the workspace who may
see the record's table; it then writes the member's current name. Any other
mention, of a stranger or of a member the table is hidden from, becomes the
plain text it showed and notifies nobody. The composer offers only members
who may be mentioned (`GET …/comments/mentionable?q=`), and at most 50 members
can be mentioned in one comment.

## Notifications

Comments notify through `internal/notifications` (docs/NOTIFICATIONS.md),
inside the transaction of the comment:

- **`mention`**: each member a new comment mentions, and each member an edit
  mentions for the first time.
- **`comment`**: on a new comment, everyone who took part in the record's
  discussion before (earlier authors and the members they mentioned), unless
  this comment mentions them.

The author is never notified, and `Notify` leaves out whoever may not see
the record. The notification's title is the record's primary value and its
excerpt the comment's text; its link
`/bases/{base}/tables/{table}?record={record}&comment={comment}` opens the
record's drawer with the comment highlighted and scrolled into view.

`comments.NotificationVisibility` wraps the permission check of
notifications (installed in `internal/app/app.go`): a notification about a
deleted comment, or about a comment on a record in the trash, is shown as no
longer available and is left out of digests.

## Files

Files of a comment go through the attachment storage and its limits
(`DESKDB_ATTACHMENT_*`: size, allowed and blocked types; thumbnails for
images), at most 10 per comment. The author adds them after writing the
comment; the web app does this right after sending. Downloads use a
short-lived ticket, as files in record fields do. Deleting a comment removes
its files from the storage.

## Live updates, history, trash

- Every change is announced on the record's table as `comments.changed`
  (topic `records`, keyed by the table) with only ids:
  `{"tableId", "recordId", "commentId", "change": "create" | "update" | "delete"}`.
  Clients that follow the table fetch the record's comments again, as the
  member they are.
- A new comment adds a `comment` entry, with no changes, to the record's
  history, so the history shows when someone commented. It runs no write
  hook: automations and webhooks do not hear of comments.
- Comments stay with a record in the trash, hidden (404) until it is
  restored, and come back with it. Purging the record drops its comments;
  purging the table, base or workspace drops them through foreign keys. As
  with the record's own attachment fields, the files of purged comments stay
  in the storage for now.
- Creating, changing and deleting comments, and changing their files, are
  audited (`comment.create`, `comment.update`, `comment.delete`; docs/AUDIT.md),
  never with the text.

## API

| Request | Action | |
| --- | --- | --- |
| `GET /api/v1/tables/{tableId}/records/{recordId}/comments?limit=&cursor=` | `workspace.read` | A page of comments, newest first (`nextCursor` continues). |
| `POST /api/v1/tables/{tableId}/records/{recordId}/comments` `{"body"}` | `comments.write` | Write a comment. |
| `GET /api/v1/tables/{tableId}/records/{recordId}/comments/mentionable?q=` | `comments.write` | Members who may be mentioned. |
| `PATCH /api/v1/comments/{commentId}` `{"body"}` | `comments.write` | Change your comment. |
| `DELETE /api/v1/comments/{commentId}` | `comments.write` | Delete your comment, or any as an admin. |
| `POST /api/v1/comments/{commentId}/attachments` (multipart `file`) | `comments.write` | Add a file to your comment. |
| `DELETE /api/v1/comments/{commentId}/attachments/{attachmentId}` | `comments.write` | Remove a file from your comment. |
| `POST /api/v1/comments/{commentId}/attachments/{attachmentId}/ticket` | `workspace.read` | A short-lived download URL. |
| `GET /api/v1/comments/{commentId}/attachments/{attachmentId}?variant=` | `workspace.read` | `preview` or `thumbnail`; `download` needs the ticket. |

Each comment says whether the caller may edit (`canEdit`) or delete
(`canDelete`) it.
