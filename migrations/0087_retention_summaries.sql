-- Summary tables (M7-D14): a table of kind 'summary' holds one record per
-- time bucket and series of a time-series table, maintained by DeskDB.
--
-- deskdb.summaries is the definition of one summary table (its id is the
-- summary table's own id): the source table, the bucket, and which columns of
-- the summary stand for which field and aggregate of the source
-- (definition, JSON written by the application). frozen_before is the moment
-- before which raw records were dropped by retention: buckets before it are
-- never computed again, the summary keeps what it had. current_up_to is the
-- moment the summary last was complete up to (shown as "current up to").
--
-- deskdb.summary_dirty lists time ranges [from_ts, to_ts) of the source whose
-- buckets have to be computed again: ingest events, edits and deletes add
-- them, the summary.refresh job removes them once their buckets are computed.
-- Both belong to a base's backup (internal/backup/scope.go).
CREATE TABLE deskdb.summaries (
    table_id       uuid PRIMARY KEY REFERENCES deskdb.tables (id) ON DELETE CASCADE,
    source_id      uuid NOT NULL REFERENCES deskdb.tables (id) ON DELETE CASCADE,
    bucket         text NOT NULL CHECK (bucket IN ('minute', 'hour', 'day', 'week', 'month')),
    definition     jsonb NOT NULL,
    current_up_to  timestamptz,
    refreshed_at   timestamptz,
    frozen_before  timestamptz,
    state          text NOT NULL DEFAULT 'filling' CHECK (state IN ('filling', 'current', 'failed')),
    error          text,
    created_by     uuid,
    created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX summaries_source_idx ON deskdb.summaries (source_id);

CREATE TABLE deskdb.summary_dirty (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    summary_id  uuid NOT NULL REFERENCES deskdb.summaries (table_id) ON DELETE CASCADE,
    from_ts     timestamptz NOT NULL,
    to_ts       timestamptz NOT NULL CHECK (to_ts > from_ts),
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX summary_dirty_summary_idx ON deskdb.summary_dirty (summary_id, from_ts);
