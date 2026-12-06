-- The heavy lane (M7): index builds, backfills, summaries, conversions and
-- partition work on user tables run one at a time per instance. A row per
-- heavy job holds its progress, so that every process (serve and maintain)
-- can show it, and a cancel request, which the running job reads. Rows are
-- instance state: they are not part of a base backup.
CREATE TABLE deskdb.heavy_jobs (
    id               uuid PRIMARY KEY DEFAULT uuidv7(),
    kind             text NOT NULL CHECK (kind <> '' AND length(kind) <= 60),
    base_id          uuid REFERENCES deskdb.bases (id) ON DELETE CASCADE,
    table_id         uuid,
    -- queued: waiting for the lane. running: holds the lane.
    -- done, failed and cancelled are final.
    state            text NOT NULL DEFAULT 'queued'
                     CHECK (state IN ('queued', 'running', 'done', 'failed', 'cancelled')),
    need_bytes       bigint NOT NULL DEFAULT 0 CHECK (need_bytes >= 0),
    done             bigint NOT NULL DEFAULT 0,
    total            bigint NOT NULL DEFAULT 0,
    phase            text NOT NULL DEFAULT '',
    -- The backend that waits for or holds the lane; a row whose backend is
    -- gone was left by a crash and is marked failed.
    backend_pid      integer,
    cancel_requested boolean NOT NULL DEFAULT false,
    error            text,
    created_at       timestamptz NOT NULL DEFAULT now(),
    started_at       timestamptz,
    updated_at       timestamptz NOT NULL DEFAULT now(),
    finished_at      timestamptz
);

CREATE INDEX heavy_jobs_open_idx ON deskdb.heavy_jobs (id) WHERE state IN ('queued', 'running');
CREATE INDEX heavy_jobs_table_idx ON deskdb.heavy_jobs (table_id, id);
