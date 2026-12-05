-- Restore verification and scrubbing (M5-S06).
--
-- After every backup the archive is read back from each target that got a
-- copy: every entry is checked against the trailer, an encrypted archive is
-- decrypted chunk by chunk (each chunk is authenticated), and `pg_restore
-- --list` reads the dump. The outcome is recorded on the run (the primary
-- copy) and in backup_copy_verifications (each further copy).

ALTER TABLE deskdb.backup_runs
    ADD COLUMN verify_status text NOT NULL DEFAULT '' CHECK (verify_status IN ('', 'ok', 'failed')),
    ADD COLUMN verified_at   timestamptz,
    ADD COLUMN verify_error  text NOT NULL DEFAULT '',
    -- The number of entries of the dump's table of contents (pg_restore --list).
    ADD COLUMN verify_entries integer;

-- The same for a further target (M5-S07's backup_targets). No foreign keys:
-- the table of further targets is created by a later migration number, and a
-- verification is history that outlives a deleted target.
CREATE TABLE deskdb.backup_copy_verifications (
    run_id        uuid NOT NULL REFERENCES deskdb.backup_runs (id) ON DELETE CASCADE,
    target_id     uuid NOT NULL,
    label         text NOT NULL,
    status        text NOT NULL CHECK (status IN ('ok', 'failed')),
    verified_at   timestamptz NOT NULL DEFAULT now(),
    error         text NOT NULL DEFAULT '',
    entries       integer,
    PRIMARY KEY (run_id, target_id)
);

-- Weekly restore drills: the newest archive is restored into a scratch
-- database, its row counts are compared with the archive's trailer and
-- pg_amcheck runs on the copy. A drill that could not run says why.
CREATE TABLE deskdb.restore_drills (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    started_at    timestamptz NOT NULL DEFAULT now(),
    finished_at   timestamptz,
    -- succeeded: restored and every count matched (amcheck may have been
    -- skipped, see amcheck_status); failed: something did not hold; skipped:
    -- the drill could not run, see reason.
    status        text NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'succeeded', 'failed', 'skipped')),
    reason        text NOT NULL DEFAULT '',
    run_id        uuid REFERENCES deskdb.backup_runs (id) ON DELETE SET NULL,
    archive       text NOT NULL DEFAULT '',
    scratch_db    text NOT NULL DEFAULT '',
    tables_checked integer,
    rows_checked  bigint,
    amcheck_status text NOT NULL DEFAULT '' CHECK (amcheck_status IN ('', 'ok', 'failed', 'skipped')),
    amcheck_detail text NOT NULL DEFAULT '',
    error         text NOT NULL DEFAULT ''
);

CREATE INDEX restore_drills_finished_idx ON deskdb.restore_drills (finished_at DESC);

-- The attachment scrub: one row. The cursor is the storage key after which
-- the next nightly sample starts; it wraps at the end.
CREATE TABLE deskdb.attachment_scrub_state (
    singleton       boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    cursor          text NOT NULL DEFAULT '',
    last_run_at     timestamptz,
    last_run_mode   text NOT NULL DEFAULT '' CHECK (last_run_mode IN ('', 'sample', 'full')),
    last_run_checked integer NOT NULL DEFAULT 0,
    last_run_failed integer NOT NULL DEFAULT 0,
    -- A full pass: from the start to the end of the storage keys, in one run
    -- ('full') or by the rolling sample coming around ('cycle').
    last_full_at    timestamptz,
    -- The files known to be missing or changed: [{"key", "problem", "detail", "since"}].
    failing         jsonb NOT NULL DEFAULT '[]',
    updated_at      timestamptz NOT NULL DEFAULT now()
);
