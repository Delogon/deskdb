-- Notifications (M3, #51). Comments, invitations and automations tell people
-- about things through internal/notifications, which keeps an inbox per user,
-- e-mails a digest and remembers what each user wants to receive.

-- One entry in a user's inbox. What it is about is named by id; the title and
-- excerpt are what the sender chose to show. Whether the recipient may still
-- see it is checked every time the inbox is read, so an entry about something
-- the recipient lost access to shows no content.
CREATE TABLE deskdb.notifications (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id       uuid NOT NULL REFERENCES deskdb.users (id) ON DELETE CASCADE,
    kind          text NOT NULL,
    workspace_id  uuid NOT NULL REFERENCES deskdb.workspaces (id) ON DELETE CASCADE,
    -- Who caused it; NULL for an automation or a deleted account.
    actor_id      uuid REFERENCES deskdb.users (id) ON DELETE SET NULL,
    -- What it is about. No foreign keys: a purged table or a deleted comment
    -- leaves an entry that is shown as no longer available.
    base_id       uuid,
    table_id      uuid,
    record_id     uuid,
    comment_id    uuid,
    automation_id uuid,
    title         text NOT NULL,
    excerpt       text NOT NULL DEFAULT '',
    -- none: not to be e-mailed; pending: waiting for the next digest; sent:
    -- in a digest; dropped: not e-mailed after all (read first, preference
    -- changed, access lost).
    email_state   text NOT NULL DEFAULT 'none'
        CHECK (email_state IN ('none', 'pending', 'sent', 'dropped')),
    read_at       timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now()
);

-- The inbox, newest first.
CREATE INDEX notifications_inbox_idx ON deskdb.notifications (user_id, id DESC);
-- The unread count.
CREATE INDEX notifications_unread_idx ON deskdb.notifications (user_id) WHERE read_at IS NULL;
-- What the next digest sends.
CREATE INDEX notifications_email_idx ON deskdb.notifications (user_id) WHERE email_state = 'pending';
-- Retention removes the oldest entries.
CREATE INDEX notifications_created_idx ON deskdb.notifications USING brin (created_at);

-- A user's choice per kind. A kind without a row uses the default in code.
CREATE TABLE deskdb.notification_preferences (
    user_id    uuid NOT NULL REFERENCES deskdb.users (id) ON DELETE CASCADE,
    kind       text NOT NULL,
    channel    text NOT NULL CHECK (channel IN ('inApp', 'email', 'off')),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, kind)
);

-- A digest that is waiting to be sent. Its row exists from the first pending
-- notification until the digest job takes it, so the notifications that
-- arrive in between join the same e-mail.
CREATE TABLE deskdb.notification_digests (
    user_id uuid PRIMARY KEY REFERENCES deskdb.users (id) ON DELETE CASCADE,
    due_at  timestamptz NOT NULL
);

-- The unsubscribe link of one digest. Only a hash of its token is kept.
CREATE TABLE deskdb.notification_unsubscribes (
    token_hash bytea PRIMARY KEY,
    user_id    uuid NOT NULL REFERENCES deskdb.users (id) ON DELETE CASCADE,
    kinds      text[] NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);

CREATE INDEX notification_unsubscribes_expires_idx ON deskdb.notification_unsubscribes (expires_at);
