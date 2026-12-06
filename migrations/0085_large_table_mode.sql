-- Large-table mode (M7-D08).

-- How long a standard table keeps its change history, in days. No row: the
-- instance's retention (DESKDB_HISTORY_RETENTION) decides. The history
-- retention job removes what is older. Undo and the record history end where
-- the history ends.
CREATE TABLE deskdb.table_history_keep (
    table_id   uuid PRIMARY KEY REFERENCES deskdb.tables (id) ON DELETE CASCADE,
    keep_days  integer NOT NULL CHECK (keep_days BETWEEN 1 AND 36500),
    updated_at timestamptz NOT NULL DEFAULT now(),
    -- Null when the person's account is gone.
    updated_by uuid REFERENCES deskdb.users (id) ON DELETE SET NULL
);

-- A change over a filter (edit or delete of every matching record) that runs
-- as a job, in batches, under one change set. The change row itself
-- (deskdb.changes, same id) carries the number of records changed so far.
CREATE TABLE deskdb.bulk_jobs (
    -- The id of the change set the job writes under.
    id          uuid PRIMARY KEY,
    base_id     uuid NOT NULL REFERENCES deskdb.bases (id) ON DELETE CASCADE,
    table_id    uuid NOT NULL REFERENCES deskdb.tables (id) ON DELETE CASCADE,
    actor_id    uuid,
    token_id    uuid,
    kind        text NOT NULL CHECK (kind IN ('update', 'delete')),
    state       text NOT NULL DEFAULT 'running' CHECK (state IN ('running', 'done', 'failed', 'cancelled')),
    -- The number of records that matched when the job started (exact up to
    -- the cap, an estimate beyond), and how many it has changed.
    total       bigint NOT NULL DEFAULT 0 CHECK (total >= 0),
    done        bigint NOT NULL DEFAULT 0 CHECK (done >= 0),
    cancel      boolean NOT NULL DEFAULT false,
    error       text,
    created_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);

CREATE INDEX bulk_jobs_table_idx ON deskdb.bulk_jobs (table_id, created_at DESC);
