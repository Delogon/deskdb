-- Change sets, dry run and undo (M6-A02).
--
-- Every request that writes records gets one change id. The history rows it
-- writes carry that id and the id of the API token that made the request, and
-- deskdb.changes holds one summary row per change, which is what the list of
-- changes, the change view and undo read. Rows written before this migration
-- have no change id; they cannot be undone as a set.

ALTER TABLE deskdb.record_history
    ADD COLUMN change_id uuid,
    ADD COLUMN token_id  uuid;

-- A write made by an AI agent through /mcp names that as its source.
ALTER TABLE deskdb.record_history DROP CONSTRAINT record_history_source_check;
ALTER TABLE deskdb.record_history ADD CONSTRAINT record_history_source_check
    CHECK (source IN ('web', 'api', 'import', 'automation', 'form', 'mcp'));

-- The entries of one change, in the order they were written. Old rows have no
-- change and stay out of the index.
CREATE INDEX record_history_change_idx ON deskdb.record_history (change_id, id)
    WHERE change_id IS NOT NULL;

-- One summary row per change. A request that writes in several transactions
-- (an import in batches) adds to the same row; the row is written in the
-- transaction of the first history entry, so a rolled-back write leaves
-- nothing. No foreign key to the person or the token: a deleted user or a
-- revoked token leaves a change that names nobody, as the history does.
CREATE TABLE deskdb.changes (
    id           uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    base_id      uuid NOT NULL REFERENCES deskdb.bases (id) ON DELETE CASCADE,
    -- The table the request named. A link write touches others too, which
    -- the history rows of the change show.
    table_id     uuid NOT NULL,
    -- Empty for an automation or a public form.
    actor_id     uuid,
    token_id     uuid,
    source       text NOT NULL
        CHECK (source IN ('web', 'api', 'import', 'automation', 'form', 'mcp')),
    kind         text NOT NULL
        CHECK (kind IN ('create', 'update', 'delete', 'restore', 'import', 'undo')),
    record_count integer NOT NULL DEFAULT 0 CHECK (record_count >= 0),
    created_at   timestamptz NOT NULL DEFAULT now(),
    -- The change this one undoes, and the change that undid this one.
    undo_of      uuid,
    undone_by    uuid,
    -- done, or running and failed for an undo that runs as a job.
    state        text NOT NULL DEFAULT 'done' CHECK (state IN ('done', 'running', 'failed')),
    error        text
);

CREATE INDEX changes_base_idx  ON deskdb.changes (base_id, created_at DESC, id DESC);
CREATE INDEX changes_token_idx ON deskdb.changes (token_id, created_at DESC) WHERE token_id IS NOT NULL;
CREATE INDEX changes_table_idx ON deskdb.changes (table_id);

-- Safety snapshots (kind 'safety') are taken before an agent's large write.
-- read_point_at is when the archive's read point was fixed: from then on the
-- archive cannot contain the write that waited for it.
ALTER TABLE deskdb.base_snapshots DROP CONSTRAINT base_snapshots_kind_check;
ALTER TABLE deskdb.base_snapshots ADD CONSTRAINT base_snapshots_kind_check
    CHECK (kind IN ('manual', 'pre_restore', 'daily', 'safety'));
ALTER TABLE deskdb.base_snapshots ADD COLUMN read_point_at timestamptz;
