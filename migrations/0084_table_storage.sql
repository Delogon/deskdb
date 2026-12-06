-- How a table keeps its records (M7-D07): its storage kind and the settings
-- that go with it. Every existing table is a standard one. The kind is fixed
-- at creation; only a conversion job changes it.
--
-- time_field_id and series_field_ids name fields of the table itself; a
-- time series's time field never changes. partition_width is the width of new
-- partitions ('day', 'week', 'month' or 'year'), NULL on a standard table.
-- history_per_record is false by default on a new time series (the
-- application decides; the column default keeps standard tables as they are).
-- retention_days and summary_of belong to summaries and retention (M7-D14).
ALTER TABLE deskdb.tables
    ADD COLUMN storage_kind       text    NOT NULL DEFAULT 'standard'
                                  CHECK (storage_kind IN ('standard', 'time_series', 'summary')),
    ADD COLUMN time_field_id      uuid,
    ADD COLUMN series_field_ids   uuid[]  NOT NULL DEFAULT '{}',
    ADD COLUMN partition_width    text    CHECK (partition_width IN ('day', 'week', 'month', 'year')),
    ADD COLUMN history_per_record boolean NOT NULL DEFAULT true,
    ADD COLUMN dedupe             boolean NOT NULL DEFAULT false,
    ADD COLUMN retention_days     integer CHECK (retention_days > 0),
    ADD COLUMN summary_of         uuid;

-- The daily premake lists the live time series.
CREATE INDEX tables_time_series_idx ON deskdb.tables (id) WHERE storage_kind = 'time_series';
