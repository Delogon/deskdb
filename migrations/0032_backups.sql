-- Scheduled backups (M4, #83, docs/BACKUP.md): the history of backup runs,
-- the sealed credentials of the backup target and the schedule's position.
-- The other backup settings are plain instance settings
-- (deskdb.instance_settings).

-- One row per run, manual or scheduled. A run is created when it is asked for
-- and updated by the job that performs it.
CREATE TABLE deskdb.backup_runs (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    trigger     text NOT NULL CHECK (trigger IN ('scheduled', 'manual')),
    status      text NOT NULL DEFAULT 'queued'
        CHECK (status IN ('queued', 'running', 'retrying', 'succeeded', 'failed')),
    -- Where the archive went: local or s3, its name and the path or key.
    target      text NOT NULL DEFAULT '' CHECK (target IN ('', 'local', 's3')),
    name        text NOT NULL DEFAULT '',
    location    text NOT NULL DEFAULT '',
    -- none, passphrase or instance_key.
    encryption  text NOT NULL DEFAULT 'none',
    size_bytes  bigint,
    -- SHA-256 of the stored bytes, in hex.
    sha256      text NOT NULL DEFAULT '',
    attempts    integer NOT NULL DEFAULT 0,
    error       text NOT NULL DEFAULT '',
    -- Something that went wrong after the archive was safe, such as pruning.
    warning     text NOT NULL DEFAULT '',
    created_by  uuid REFERENCES deskdb.users (id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    started_at  timestamptz,
    finished_at timestamptz,
    -- Retention removed the archive, or it was found missing.
    pruned_at   timestamptz,
    missing_at  timestamptz
);

CREATE INDEX backup_runs_created_idx ON deskdb.backup_runs (created_at DESC);

-- The credentials of the backup target and the archive passphrase, each
-- sealed with the instance's secret key (internal/secrets).
CREATE TABLE deskdb.backup_secrets (
    name       text PRIMARY KEY CHECK (name IN ('s3_access_key_id', 's3_secret_access_key', 'passphrase')),
    value      bytea NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    updated_by uuid REFERENCES deskdb.users (id) ON DELETE SET NULL
);

-- Where the schedule stands: the next run is the first matching time after
-- scheduled_from. At most one row.
CREATE TABLE deskdb.backup_state (
    singleton      boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    scheduled_from timestamptz NOT NULL
);
