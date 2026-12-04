-- Record history (M3). One row per write to one record: who made it, when,
-- through what, and the before and after values of the fields it changed.
-- A row is written in the transaction of the change itself.
--
-- changes is a JSON list of {"f": field id, "t": field type at the time,
-- "o": old value, "n": new value, "opts": select options it named}, values in
-- the canonical JSON the API uses. Fields are named by id, so a rename is
-- followed, and the type is kept, so a later type change does not change how
-- an old value reads.
CREATE TABLE deskdb.record_history (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    workspace_id uuid NOT NULL,
    -- No foreign keys: checking two of them for each row tripled the cost of
    -- writing the history of a large import. A trigger below drops the
    -- history of a purged table, and a deleted user leaves entries that name
    -- nobody, as in the audit log.
    table_id     uuid NOT NULL,
    record_id    uuid NOT NULL,
    action       text NOT NULL
        CHECK (action IN ('create', 'update', 'delete', 'restore', 'link', 'unlink')),
    source       text NOT NULL
        CHECK (source IN ('web', 'api', 'import', 'automation', 'form')),
    actor_id     uuid,
    changes      jsonb NOT NULL DEFAULT '[]'::jsonb,
    created_at   timestamptz NOT NULL DEFAULT now()
);

-- One record's history, newest first: what the record drawer pages through.
CREATE INDEX record_history_record_idx ON deskdb.record_history (table_id, record_id, id DESC);

-- Retention removes the oldest rows first.
-- Rows arrive in time order, so a small BRIN index serves that and costs an
-- import almost nothing to keep up.
CREATE INDEX record_history_created_idx ON deskdb.record_history USING brin (created_at);

-- A purged table, and every table of a purged base or a deleted workspace,
-- takes its history with it.
CREATE FUNCTION deskdb.drop_record_history() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM deskdb.record_history WHERE table_id = OLD.id;
    RETURN OLD;
END;
$$;

CREATE TRIGGER tables_drop_record_history
    AFTER DELETE ON deskdb.tables
    FOR EACH ROW EXECUTE FUNCTION deskdb.drop_record_history();
