-- Record comments (M3, #55). Members discuss a record in its drawer: rich
-- text with @mentions of other members, and files from the attachment
-- storage. internal/comments owns the table; docs/COMMENTS.md describes it.

CREATE TABLE deskdb.record_comments (
    id           uuid PRIMARY KEY DEFAULT uuidv7(),
    workspace_id uuid NOT NULL REFERENCES deskdb.workspaces (id) ON DELETE CASCADE,
    -- A purged table takes its comments with it. The record lives in a table
    -- of its own, so it has no foreign key: a record in the trash keeps its
    -- comments, hidden until it is restored, and a purged record drops them
    -- (records.Service.OnPurge).
    table_id     uuid NOT NULL REFERENCES deskdb.tables (id) ON DELETE CASCADE,
    record_id    uuid NOT NULL,
    -- NULL once the author's account is deleted.
    author_id    uuid REFERENCES deskdb.users (id) ON DELETE SET NULL,
    -- The comment as sanitised HTML (internal/comments/html.go), and its
    -- text for notifications.
    body         text NOT NULL,
    plain_text   text NOT NULL DEFAULT '',
    -- The members the body mentions, as stored after the server checked that
    -- they may see the record.
    mentions     uuid[] NOT NULL DEFAULT '{}',
    -- Files in the attachment storage, as a JSON list of api.Attachment.
    attachments  jsonb NOT NULL DEFAULT '[]'::jsonb,
    created_at   timestamptz NOT NULL DEFAULT now(),
    edited_at    timestamptz
);

-- One record's discussion, newest first.
CREATE INDEX record_comments_record_idx ON deskdb.record_comments (table_id, record_id, id DESC);

-- Record history shows when someone commented (action 'comment', with no
-- changes).
ALTER TABLE deskdb.record_history DROP CONSTRAINT record_history_action_check;
ALTER TABLE deskdb.record_history ADD CONSTRAINT record_history_action_check
    CHECK (action IN ('create', 'update', 'delete', 'restore', 'link', 'unlink', 'comment'));
