-- Conversions of a table between standard and time series (M7-D15). One row
-- per conversion holds what the job needs to go on after a crash: its phase,
-- the new physical table, the last record copied, the counts. The heavy lane's
-- own rows (deskdb.heavy_jobs) end with each attempt, so they cannot hold it.
-- Instance state: a backup does not carry it, and a restore clears the write
-- block of a table whose conversion is not here (or has ended).
CREATE TABLE deskdb.table_conversions (
    id               uuid PRIMARY KEY DEFAULT uuidv7(),
    table_id         uuid NOT NULL REFERENCES deskdb.tables (id) ON DELETE CASCADE,
    base_id          uuid NOT NULL,
    workspace_id     uuid NOT NULL,
    -- to_time_series or to_standard.
    direction        text NOT NULL CHECK (direction IN ('to_time_series', 'to_standard')),
    -- queued: waiting for the lane. snapshot, block, copy, verify: before the
    -- swap, cancelling leaves the table as it was. swapped: the new table is
    -- the table; only the old one is left to drop. done, cancelled and failed
    -- are final.
    phase            text NOT NULL DEFAULT 'queued'
                     CHECK (phase IN ('queued', 'snapshot', 'block', 'copy', 'verify', 'swapped',
                                      'done', 'cancelled', 'failed')),
    old_physical     text NOT NULL,
    new_physical     text NOT NULL,
    time_field_id    uuid,
    series_field_ids uuid[] NOT NULL DEFAULT '{}',
    partition_width  text,
    history_per_record boolean NOT NULL DEFAULT false,
    -- The copy goes on after this old record id. Null: from the start.
    last_id          uuid,
    copied           bigint NOT NULL DEFAULT 0,
    total            bigint NOT NULL DEFAULT 0,
    cancel_requested boolean NOT NULL DEFAULT false,
    started_by       uuid,
    error            text,
    -- What the swap reported: views that use something the new kind cannot
    -- do, and the managed indexes asked for again.
    result           jsonb NOT NULL DEFAULT '{}',
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    finished_at      timestamptz
);

-- One live conversion per table.
CREATE UNIQUE INDEX table_conversions_live_idx ON deskdb.table_conversions (table_id)
    WHERE phase NOT IN ('done', 'cancelled', 'failed');
CREATE INDEX table_conversions_table_idx ON deskdb.table_conversions (table_id, created_at DESC);

-- The id of a record of a time series made from a standard record: the
-- millisecond of its time, then the last ten bytes of the old id with the
-- version and variant bits of a UUIDv7 (timeseries.ConvertedID is the same
-- function in Go). Deterministic, so a resumed copy makes the same ids.
CREATE FUNCTION deskdb.convert_ts_id(t timestamptz, old uuid) RETURNS uuid
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
    SELECT encode(
        set_byte(set_byte(
            substring(int8send(floor(extract(epoch FROM t) * 1000)::bigint) FROM 3 FOR 6)
                || substring(uuid_send(old) FROM 7 FOR 10),
            6, (get_byte(uuid_send(old), 6) & 15) | 112),
            8, (get_byte(uuid_send(old), 8) & 63) | 128),
        'hex')::uuid
$$;
