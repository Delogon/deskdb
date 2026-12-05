-- Off-site backup targets (M5-S07).
--
-- The primary target (a directory, or one S3 bucket) stays in the backup
-- settings, so an installation's existing target keeps working unchanged.
-- This table is the list of further targets: every run also writes its
-- archive to each enabled one, so that "this server's disk plus one off-site
-- copy" needs no extra tooling.

CREATE TABLE deskdb.backup_targets (
    id         uuid PRIMARY KEY DEFAULT uuidv7(),
    name       text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    kind       text NOT NULL CHECK (kind IN ('local', 's3', 'sftp', 'webdav')),
    enabled    boolean NOT NULL DEFAULT true,
    -- The values of the kind's fields that are not secret, as text.
    config     jsonb NOT NULL DEFAULT '{}',
    -- The secret fields (passwords, keys) as a JSON object, sealed with the
    -- instance's secret key (internal/secrets); null when there are none.
    secrets    bytea,
    created_at timestamptz NOT NULL DEFAULT now(),
    created_by uuid REFERENCES deskdb.users (id) ON DELETE SET NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX backup_targets_name_idx ON deskdb.backup_targets (lower(name));

-- What happened to a run's copy on each further target. One row per target
-- the run tried. A failed copy does not fail the run (the primary copy is
-- what counts), but it is recorded here and raises an alert.
CREATE TABLE deskdb.backup_run_targets (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    run_id      uuid NOT NULL REFERENCES deskdb.backup_runs (id) ON DELETE CASCADE,
    -- Set to null when the target is deleted; the row stays as history.
    target_id   uuid REFERENCES deskdb.backup_targets (id) ON DELETE SET NULL,
    -- The target's name and kind when the run happened.
    label       text NOT NULL,
    kind        text NOT NULL,
    status      text NOT NULL CHECK (status IN ('succeeded', 'failed')),
    name        text NOT NULL DEFAULT '',
    location    text NOT NULL DEFAULT '',
    size_bytes  bigint,
    sha256      text NOT NULL DEFAULT '',
    error       text NOT NULL DEFAULT '',
    warning     text NOT NULL DEFAULT '',
    -- S3 only: whether the bucket kept old versions or had Object Lock on
    -- when the copy was made. Empty when the target cannot tell.
    protection  text NOT NULL DEFAULT '' CHECK (protection IN ('', 'unknown', 'none', 'versioning', 'object_lock', 'versioning_object_lock')),
    finished_at timestamptz NOT NULL DEFAULT now(),
    -- Retention removed the archive, or it was found missing.
    pruned_at   timestamptz,
    missing_at  timestamptz
);

CREATE INDEX backup_run_targets_run_idx ON deskdb.backup_run_targets (run_id);
CREATE INDEX backup_run_targets_target_idx ON deskdb.backup_run_targets (target_id, finished_at DESC);

-- S3 only, for the primary copy: whether the bucket kept old versions or had
-- Object Lock on when the archive was written (see backup_run_targets.protection).
ALTER TABLE deskdb.backup_runs ADD COLUMN protection text NOT NULL DEFAULT ''
    CHECK (protection IN ('', 'unknown', 'none', 'versioning', 'object_lock', 'versioning_object_lock'));
