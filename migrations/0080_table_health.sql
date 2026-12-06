-- Table health (M7-D01): one sample per user table and day, and the findings a
-- person dismissed.
--
-- A sample holds catalogue statistics only (counts and sizes): never a cell
-- value. The counters inserts, updates and deletes are PostgreSQL's running
-- totals for the table (pg_stat_user_tables, summed over partitions), so that
-- growth and the share of updates over inserts follow from two samples. A row
-- is written per table and day by the daily job and kept for 400 days.
-- findings lists what the sources found at the time ([{kind, severity}], no
-- evidence), so that the scorecard can count tables that need attention
-- without running the sources.
CREATE TABLE deskdb.table_stats (
    table_id    uuid        NOT NULL REFERENCES deskdb.tables (id) ON DELETE CASCADE,
    day         date        NOT NULL,
    sampled_at  timestamptz NOT NULL DEFAULT now(),
    rows        bigint      NOT NULL DEFAULT 0 CHECK (rows >= 0),
    dead_rows   bigint      NOT NULL DEFAULT 0 CHECK (dead_rows >= 0),
    bytes       bigint      NOT NULL DEFAULT 0 CHECK (bytes >= 0),
    index_bytes bigint      NOT NULL DEFAULT 0 CHECK (index_bytes >= 0),
    toast_bytes bigint      NOT NULL DEFAULT 0 CHECK (toast_bytes >= 0),
    inserts     bigint      NOT NULL DEFAULT 0 CHECK (inserts >= 0),
    updates     bigint      NOT NULL DEFAULT 0 CHECK (updates >= 0),
    deletes     bigint      NOT NULL DEFAULT 0 CHECK (deletes >= 0),
    findings    jsonb       NOT NULL DEFAULT '[]'::jsonb,
    PRIMARY KEY (table_id, day)
);

CREATE INDEX table_stats_day_idx ON deskdb.table_stats (day);

-- A finding kind a person dismissed for a table. The finding comes back when
-- its severity is higher than severity (0 info, 1 advice, 2 attention).
CREATE TABLE deskdb.health_dismissals (
    table_id     uuid        NOT NULL REFERENCES deskdb.tables (id) ON DELETE CASCADE,
    kind         text        NOT NULL CHECK (kind <> '' AND length(kind) <= 100),
    severity     smallint    NOT NULL CHECK (severity BETWEEN 0 AND 2),
    dismissed_by uuid        REFERENCES deskdb.users (id) ON DELETE SET NULL,
    dismissed_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (table_id, kind)
);
