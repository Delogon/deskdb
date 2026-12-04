-- Safe schema changes (#79): a type conversion of a large table runs as
-- expand, backfill and contract. This table is its state; docs/TABLES.md
-- section 6 describes the flow.

CREATE TABLE deskdb.field_conversions (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    field_id      uuid NOT NULL REFERENCES deskdb.fields (id) ON DELETE CASCADE,
    table_id      uuid NOT NULL REFERENCES deskdb.tables (id) ON DELETE CASCADE,
    workspace_id  uuid NOT NULL,
    -- running: expanded and backfilling; done: swapped; cancelled: dropped on
    -- request; failed: rolled back, with the reason in error.
    state         text NOT NULL DEFAULT 'running'
                  CHECK (state IN ('running', 'done', 'cancelled', 'failed')),
    -- The step inside running: backfill (walking the ids), sync (draining the
    -- writes that arrived meanwhile) or swap.
    phase         text NOT NULL DEFAULT 'backfill'
                  CHECK (phase IN ('backfill', 'sync', 'swap')),
    target_type   text NOT NULL,
    target_options jsonb NOT NULL DEFAULT '{}'::jsonb,
    target_default jsonb,
    -- The column the new values go to until the swap, and the trigger that
    -- notes writes to the old column.
    new_column    text NOT NULL,
    rows_total    bigint,
    rows_done     bigint NOT NULL DEFAULT 0,
    cursor        uuid,
    error         text,
    job_id        uuid,
    started_by    uuid,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    finished_at   timestamptz
);

-- One conversion at a time per field.
CREATE UNIQUE INDEX field_conversions_active_key ON deskdb.field_conversions (field_id) WHERE state = 'running';
CREATE INDEX field_conversions_table_idx ON deskdb.field_conversions (table_id, created_at DESC);

-- Records written while a conversion backfills. A trigger on the base table
-- adds the id; the job re-converts those rows and removes the entries. It is
-- an append-only log without a unique key on purpose: a writer's insert must
-- never wait on the job's delete, or the two could wait on each other's row
-- locks. The job de-duplicates the ids it takes.
CREATE TABLE deskdb.field_conversion_dirty (
    seq           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    conversion_id uuid NOT NULL REFERENCES deskdb.field_conversions (id) ON DELETE CASCADE,
    record_id     uuid NOT NULL
);
CREATE INDEX field_conversion_dirty_idx ON deskdb.field_conversion_dirty (conversion_id, seq);

CREATE FUNCTION deskdb.conversion_note_write() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    INSERT INTO deskdb.field_conversion_dirty (conversion_id, record_id)
    VALUES (TG_ARGV[0]::uuid, NEW.id);
    RETURN NEW;
END;
$$;

-- The backfill rewrites a column of every row. That is not a change to the
-- record, so it must not move "last modified". A backfill sets
-- deskdb.skip_touch for its transaction.
CREATE OR REPLACE FUNCTION deskdb.touch_updated() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF current_setting('deskdb.skip_touch', true) IS DISTINCT FROM 'on' THEN
        NEW.updated_at := now();
    END IF;
    RETURN NEW;
END;
$$;
