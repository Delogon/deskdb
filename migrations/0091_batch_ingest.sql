-- Batch ingest (M7-D13).

-- What a batch of readings keeps beside its change row (deskdb.changes, same
-- id): its time range, and for a small batch the ids of its readings, so that
-- the change view can undo it. note says why a batch cannot be undone:
-- 'too_large' (more than 1,000 readings and no per-record history) or
-- 'overwrote' (it replaced readings that existed, through Dedupe).
CREATE TABLE deskdb.ingest_batches (
    change_id uuid PRIMARY KEY REFERENCES deskdb.changes (id) ON DELETE CASCADE,
    base_id   uuid NOT NULL REFERENCES deskdb.bases (id) ON DELETE CASCADE,
    table_id  uuid NOT NULL,
    records   integer NOT NULL CHECK (records >= 0),
    updated   integer NOT NULL DEFAULT 0 CHECK (updated >= 0),
    time_from timestamptz,
    time_to   timestamptz,
    ids       uuid[],
    note      text NOT NULL DEFAULT '' CHECK (note IN ('', 'too_large', 'overwrote'))
);

CREATE INDEX ingest_batches_base_idx ON deskdb.ingest_batches (base_id);

-- Idempotency keys of ingest requests, remembered for 24 hours: a repeat of a
-- request with the same key answers with the first result. The principal is
-- the API token, or the user for a session.
CREATE TABLE deskdb.ingest_keys (
    table_id     uuid NOT NULL REFERENCES deskdb.tables (id) ON DELETE CASCADE,
    principal    uuid NOT NULL,
    key          text NOT NULL,
    request_hash bytea NOT NULL,
    result       jsonb NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (table_id, principal, key)
);

CREATE INDEX ingest_keys_created_idx ON deskdb.ingest_keys (created_at);
