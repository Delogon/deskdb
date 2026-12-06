-- The index advisor and managed indexes (M7-D02). Both tables are instance
-- state, not part of a base backup: after a restore the advisor proposes
-- again, and an index that the restored schema already holds is adopted when
-- it is asked for.

-- The shapes of the list queries of each table: which fields they sort by and
-- which fields they filter on, how often, how long they took. Never a value:
-- only field ids, directions and operator classes. The application keeps
-- them in memory and adds them here every few minutes; at most 200 per table.
CREATE TABLE deskdb.query_shapes (
    table_id     uuid NOT NULL REFERENCES deskdb.tables (id) ON DELETE CASCADE,
    -- A hash of the canonical shape, so that equal shapes meet.
    shape_key    text NOT NULL CHECK (length(shape_key) <= 64),
    -- [{"field": "<id>", "dir": "asc"|"desc"}, ...] in sort order.
    sorts        jsonb NOT NULL DEFAULT '[]',
    -- [{"field": "<id>", "op": "eq"|"range"|"empty"|"other"}, ...] of the
    -- conditions that must all hold (the top level "and" of the filter).
    filters      jsonb NOT NULL DEFAULT '[]',
    uses         bigint NOT NULL DEFAULT 0 CHECK (uses >= 0),
    total_micros bigint NOT NULL DEFAULT 0 CHECK (total_micros >= 0),
    max_micros   bigint NOT NULL DEFAULT 0 CHECK (max_micros >= 0),
    first_seen   timestamptz NOT NULL DEFAULT now(),
    last_seen    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (table_id, shape_key)
);

-- The indexes DeskDB builds and drops itself. DeskDB only ever drops an index
-- that is listed here. Index names never contain labels.
CREATE TABLE deskdb.managed_indexes (
    id           uuid PRIMARY KEY DEFAULT uuidv7(),
    base_id      uuid NOT NULL REFERENCES deskdb.bases (id) ON DELETE CASCADE,
    table_id     uuid NOT NULL REFERENCES deskdb.tables (id) ON DELETE CASCADE,
    schema_name  text NOT NULL,
    field_ids    uuid[] NOT NULL DEFAULT '{}',
    kind         text NOT NULL CHECK (kind IN ('btree', 'fulltext', 'vector')),
    index_name   text NOT NULL CHECK (index_name <> '' AND length(index_name) <= 63),
    definition   text NOT NULL,
    state        text NOT NULL DEFAULT 'building'
                 CHECK (state IN ('building', 'ready', 'failed', 'dropping')),
    -- Why the index exists: the finding, with the names of the views.
    reason       text NOT NULL DEFAULT '',
    -- Null: DeskDB made it by itself.
    created_by   uuid REFERENCES deskdb.users (id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    ready_at     timestamptz,
    -- The last time a scan of the index was seen, or when it became ready.
    last_used_at timestamptz,
    -- pg_stat_user_indexes.idx_scan at the last look.
    scans        bigint NOT NULL DEFAULT 0,
    bytes        bigint NOT NULL DEFAULT 0 CHECK (bytes >= 0),
    -- The estimated size, before it was built.
    estimated_bytes bigint NOT NULL DEFAULT 0 CHECK (estimated_bytes >= 0),
    error        text,
    UNIQUE (table_id, index_name)
);

CREATE INDEX managed_indexes_base_idx ON deskdb.managed_indexes (base_id);
CREATE INDEX managed_indexes_open_idx ON deskdb.managed_indexes (state) WHERE state IN ('building', 'dropping', 'failed');

-- The switch of automatic indexes for one base. No row: the instance setting
-- storage.auto_index decides.
CREATE TABLE deskdb.advisor_bases (
    base_id    uuid PRIMARY KEY REFERENCES deskdb.bases (id) ON DELETE CASCADE,
    auto_index boolean NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Findings of the advisor that a person dismissed are kept by the health
-- service (D01), not here.
