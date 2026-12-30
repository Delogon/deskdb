-- PC05: backups of app databases (internal/pgconn/appdb_copy.go,
-- internal/backup/appdb.go, docs/BACKUP.md "App databases").

ALTER TABLE deskdb.app_databases
    -- When maintain made the database, or put a restored copy in its place. A
    -- database that was made and is not on the server is missing, as after a
    -- restore of DeskDB on another server, and is never made again empty by
    -- itself.
    ADD COLUMN provisioned_at   timestamptz,
    -- Before a drop: when the last backup was stored, or that the admin does
    -- not want one.
    ADD COLUMN final_backup_at  timestamptz,
    ADD COLUMN no_final_backup  boolean NOT NULL DEFAULT false,
    -- The restore from an archive that was asked for last.
    ADD COLUMN restore_state    text NOT NULL DEFAULT '' CHECK (restore_state IN ('', 'queued', 'running', 'done', 'failed')),
    ADD COLUMN restore_error    text NOT NULL DEFAULT '',
    ADD COLUMN restore_at       timestamptz;

UPDATE deskdb.app_databases SET provisioned_at = COALESCE(measured_at, created_at)
WHERE measured_at IS NOT NULL OR login_id IN (SELECT id FROM deskdb.pg_logins WHERE state = 'active');

-- The app databases whose dump is in the archive of a run.
ALTER TABLE deskdb.backup_runs ADD COLUMN app_databases text[] NOT NULL DEFAULT '{}';

-- The archives of a single app database, written before it is dropped: one row
-- for each target that was tried. They are apart from backup_runs, because
-- they are no backups of the instance: no schedule, drill or retention rule
-- may count them as one.
CREATE TABLE deskdb.app_database_archives (
    id              uuid PRIMARY KEY DEFAULT uuidv7(),
    database_name   text NOT NULL CHECK (database_name ~ '^app_[a-z][a-z0-9_]{0,40}$'),
    -- NULL is the primary target of the backup settings. No foreign key: the
    -- archive stays where it is when the target leaves the list.
    target_id       uuid,
    label           text NOT NULL DEFAULT '',
    kind            text NOT NULL,
    status          text NOT NULL CHECK (status IN ('succeeded', 'failed')),
    name            text NOT NULL,
    location        text NOT NULL DEFAULT '',
    encryption      text NOT NULL DEFAULT 'none',
    recovery_key_id text NOT NULL DEFAULT '',
    size_bytes      bigint,
    sha256          text NOT NULL DEFAULT '',
    error           text NOT NULL DEFAULT '',
    finished_at     timestamptz NOT NULL DEFAULT now(),
    pruned_at       timestamptz,
    missing_at      timestamptz
);
CREATE INDEX app_database_archives_database ON deskdb.app_database_archives (database_name, finished_at DESC);
