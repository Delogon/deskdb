-- M5-S12: point-in-time recovery (docs/PITR.md).
--
-- The catalogue of what the WAL shipper and the weekly base backup stored. The
-- admin panel, the metrics, the scorecard and retention read it. A restore
-- does not need it: after a disk loss it is gone too, so `deskdb restore --to`
-- builds its plan from a target's listing alone (the object names carry the
-- system identifier, the WAL file name and the times). Chains are not stored:
-- the same function builds them from the base backups, the shipped segments
-- and the gaps, for the panel and for the restore.

-- A physical base backup (pg_basebackup), verified with pg_verifybackup.
CREATE TABLE deskdb.pitr_base_backups (
    id                uuid PRIMARY KEY DEFAULT uuidv7(),
    system_identifier text NOT NULL DEFAULT '',
    label             text NOT NULL,
    -- weekly, first, after_gap, after_restore, local_cap, manual
    reason_started    text NOT NULL,
    timeline          integer,
    start_lsn         pg_lsn,
    stop_lsn          pg_lsn,
    -- The WAL file the backup starts in (24 hex characters): a chain needs
    -- every segment from here on.
    start_segment     text,
    started_at        timestamptz NOT NULL DEFAULT now(),
    -- The end of the backup: the earliest moment a restore from it reaches.
    finished_at       timestamptz,
    -- Compressed, before encryption: the sum of its files.
    size_bytes        bigint,
    verify            text NOT NULL DEFAULT 'pending' CHECK (verify IN ('pending', 'ok', 'failed')),
    verify_error      text NOT NULL DEFAULT '',
    recovery_key_id   text NOT NULL DEFAULT '',
    -- The object names on the targets share this prefix.
    object_prefix     text NOT NULL DEFAULT '',
    status            text NOT NULL CHECK (status IN ('running', 'done', 'failed', 'skipped', 'pruned')),
    -- Why it failed or was skipped, for people.
    reason            text NOT NULL DEFAULT ''
);

CREATE INDEX pitr_base_backups_finished_idx ON deskdb.pitr_base_backups (system_identifier, finished_at DESC);

-- A WAL file PostgreSQL archived: a segment, a timeline history file or a
-- backup history file (.backup).
CREATE TABLE deskdb.pitr_segments (
    system_identifier text NOT NULL,
    name              text NOT NULL,
    timeline          integer NOT NULL,
    -- The segment number (16 MiB segments); null for history files.
    segno             bigint,
    -- When the archive command copied it into the spool: the latest moment
    -- a restore that ends with this file reaches.
    archived_at       timestamptz NOT NULL,
    plain_size        bigint NOT NULL,
    plain_sha256      text NOT NULL,
    -- Every target had a verified copy; the spool copy was then deleted.
    shipped_at        timestamptz,
    PRIMARY KEY (system_identifier, name)
);

CREATE INDEX pitr_segments_segno_idx ON deskdb.pitr_segments (system_identifier, timeline, segno);

-- One stored object on one target, for segments and base backup files alike.
CREATE TABLE deskdb.pitr_objects (
    id                uuid PRIMARY KEY DEFAULT uuidv7(),
    -- 'primary' (the backup settings' own target, or the local-only
    -- directory) or the id of a further target as text. Not a foreign key:
    -- the row must outlive a target that is removed, so that the panel can
    -- say what is gone.
    target_key        text NOT NULL,
    target_label      text NOT NULL DEFAULT '',
    object_name       text NOT NULL,
    system_identifier text NOT NULL,
    segment_name      text,
    base_backup_id    uuid REFERENCES deskdb.pitr_base_backups (id) ON DELETE CASCADE,
    size_bytes        bigint NOT NULL,
    -- Of the stored (encrypted) bytes, as the target verified them.
    sha256            text NOT NULL,
    verified_at       timestamptz NOT NULL DEFAULT now(),
    -- Retention deleted it.
    deleted_at        timestamptz
);

CREATE UNIQUE INDEX pitr_objects_name_idx ON deskdb.pitr_objects (target_key, object_name);
CREATE INDEX pitr_objects_segment_idx ON deskdb.pitr_objects (system_identifier, segment_name);
CREATE INDEX pitr_objects_base_idx ON deskdb.pitr_objects (base_backup_id);

-- A break in the chain: segments the archive command dropped on purpose
-- (backpressure) or because the spool was full.
CREATE TABLE deskdb.pitr_gaps (
    id                  uuid PRIMARY KEY DEFAULT uuidv7(),
    system_identifier   text NOT NULL,
    timeline            integer NOT NULL,
    first_dropped       text NOT NULL,
    last_dropped        text NOT NULL,
    dropped_count       integer NOT NULL DEFAULT 1,
    reason              text NOT NULL,
    -- The archive time of the last segment shipped before the gap: the last
    -- moment the older chain reaches.
    unrecoverable_from  timestamptz NOT NULL,
    -- The end of the next verified base backup; null while the gap is open.
    unrecoverable_until timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX pitr_gaps_open_idx ON deskdb.pitr_gaps (created_at DESC);

-- What the shipper remembers between starts.
CREATE TABLE deskdb.pitr_state (
    singleton        boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    -- The "point-in-time recovery is on" notice was sent.
    announced_at     timestamptz,
    -- PAUSED was written by the app, and why.
    paused_at        timestamptz,
    pause_reason     text NOT NULL DEFAULT '',
    -- The last time a base backup was asked for outside the schedule, so that
    -- a failing one is not asked for again at every pass.
    requested_at     timestamptz,
    requested_reason text NOT NULL DEFAULT ''
);
