-- Base snapshots (M4, #84): a point-in-time copy of one base that can be
-- restored over the base or forked into a new one. The archive itself is a
-- base-scoped backup (internal/backup) kept in the attachment storage under
-- the key snapshots/<workspace>/<snapshot>; this table is its catalogue.

CREATE TABLE deskdb.base_snapshots (
    id           uuid PRIMARY KEY DEFAULT uuidv7(),
    base_id      uuid NOT NULL REFERENCES deskdb.bases (id) ON DELETE CASCADE,
    workspace_id uuid NOT NULL,
    name         text NOT NULL,
    -- manual: a person asked for it. pre_restore: taken before a restore so
    -- that it can be undone. daily: taken by the daily schedule.
    kind         text NOT NULL DEFAULT 'manual'
                 CHECK (kind IN ('manual', 'pre_restore', 'daily')),
    -- pending: being written. ready: restorable. failed: kept for its error.
    state        text NOT NULL DEFAULT 'pending'
                 CHECK (state IN ('pending', 'ready', 'failed')),
    size_bytes   bigint NOT NULL DEFAULT 0 CHECK (size_bytes >= 0),
    storage_key  text NOT NULL,
    error        text,
    created_by   uuid REFERENCES deskdb.users (id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    finished_at  timestamptz
);

CREATE INDEX base_snapshots_base_idx ON deskdb.base_snapshots (base_id, created_at DESC);
CREATE INDEX base_snapshots_workspace_idx ON deskdb.base_snapshots (workspace_id) WHERE state <> 'failed';

-- Per-base automatic snapshots: a daily one, with the number of daily
-- snapshots to keep.
CREATE TABLE deskdb.snapshot_settings (
    base_id   uuid PRIMARY KEY REFERENCES deskdb.bases (id) ON DELETE CASCADE,
    daily     boolean NOT NULL DEFAULT false,
    retention integer NOT NULL DEFAULT 7 CHECK (retention BETWEEN 1 AND 365),
    updated_at timestamptz NOT NULL DEFAULT now(),
    updated_by uuid REFERENCES deskdb.users (id) ON DELETE SET NULL
);

-- One row per background run: a snapshot being taken, a restore or a fork.
-- The row is the progress the client polls and is told about by realtime.
CREATE TABLE deskdb.snapshot_runs (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    base_id       uuid NOT NULL REFERENCES deskdb.bases (id) ON DELETE CASCADE,
    workspace_id  uuid NOT NULL,
    op            text NOT NULL CHECK (op IN ('take', 'restore', 'fork')),
    snapshot_id   uuid REFERENCES deskdb.base_snapshots (id) ON DELETE SET NULL,
    state         text NOT NULL DEFAULT 'queued'
                  CHECK (state IN ('queued', 'running', 'done', 'failed')),
    phase         text NOT NULL DEFAULT '',
    -- Progress, in percent of the work the phase knows about.
    percent       integer NOT NULL DEFAULT 0 CHECK (percent BETWEEN 0 AND 100),
    error         text,
    -- The pre-restore snapshot of a restore, and the new base of a fork.
    -- A fork: the workspace and the name of the new base.
    target_workspace_id uuid,
    new_name      text,
    safety_snapshot_id uuid,
    result_base_id     uuid,
    job_id        uuid,
    created_by    uuid REFERENCES deskdb.users (id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    finished_at   timestamptz
);

CREATE INDEX snapshot_runs_base_idx ON deskdb.snapshot_runs (base_id, created_at DESC);

-- A base that is being restored refuses edits, with a message, until the
-- restore ends. The marker goes with the restore transaction; one that
-- outlives a crashed job is ignored after an hour.
ALTER TABLE deskdb.bases ADD COLUMN restore_started_at timestamptz;
