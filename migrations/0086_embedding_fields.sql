-- Embedding fields (M7-D12): a text or long-text field whose values are also
-- kept as vectors, for search by meaning. The vectors live in one side table
-- per field in the base schema, named <table>__emb_<generation>; this table
-- says which side table belongs to which field, with which model, and how far
-- the backfill is. Part of a base's backup (the side tables are in the base
-- schema and recomputing them costs money).
--
-- At most one row per field is in the states backfilling, ready, paused or
-- failed; a second row in state replacing exists only while the field is
-- embedded again with another model.
CREATE TABLE deskdb.embedding_fields (
    id                 uuid PRIMARY KEY,
    field_id           uuid NOT NULL REFERENCES deskdb.fields (id) ON DELETE CASCADE,
    -- Read by the table health counter of the extensions page (M7-D06).
    table_id           uuid NOT NULL,
    base_id            uuid NOT NULL,
    workspace_id       uuid NOT NULL,
    -- The <n> of the side table's name.
    generation         integer NOT NULL CHECK (generation > 0),
    -- Physical name of the side table, in the base schema.
    side_table         text NOT NULL CHECK (side_table ~ '__emb_[0-9]+$' AND length(side_table) <= 63),
    model              text NOT NULL,
    -- The length of the vectors, from the provider's first answer.
    dims               integer CHECK (dims > 0),
    state              text NOT NULL
                       CHECK (state IN ('backfilling', 'ready', 'paused', 'failed', 'replacing')),
    -- budget, provider, extension, model or person.
    paused_reason      text,
    paused_at          timestamptz,
    enabled_by         uuid,
    enabled_at         timestamptz NOT NULL DEFAULT now(),
    personal_confirmed boolean NOT NULL DEFAULT false,
    records_done       bigint NOT NULL DEFAULT 0,
    records_total      bigint NOT NULL DEFAULT 0,
    chars_sent         bigint NOT NULL DEFAULT 0,
    -- The backfill's position: it goes on after this record id. Null: from the start.
    cursor_id          uuid,
    -- Records changed while the field was paused: the next pass looks at every record.
    stale              boolean NOT NULL DEFAULT false,
    last_error         text,
    -- The managed index (M7-D02) of the side table, when there is one.
    index_id           uuid,
    heavy_job_id       uuid,
    UNIQUE (field_id, generation)
);

CREATE INDEX embedding_fields_table_idx ON deskdb.embedding_fields (table_id);
CREATE UNIQUE INDEX embedding_fields_current_idx ON deskdb.embedding_fields (field_id) WHERE state <> 'replacing';
CREATE UNIQUE INDEX embedding_fields_replacing_idx ON deskdb.embedding_fields (field_id) WHERE state = 'replacing';
