-- Links between records of two tables.
--
-- A link owns no column: the record's own row stays exactly what it was, so a
-- base keeps being readable with any PostgreSQL tool. One row here is one
-- edge from a record to the record it links to. field_id names the link field,
-- whose options say which table the linked records come from, how many may be
-- linked and what a delete does to the reference.
-- A link field owns no column, so its physical_name is empty. Two link fields
-- in one table would clash on the unique name of their (absent) column, so the
-- rule becomes "every column name that exists is unique".
DROP INDEX deskdb.fields_physical_key;
CREATE UNIQUE INDEX fields_physical_key ON deskdb.fields (table_id, physical_name)
    WHERE physical_name <> '';

CREATE TABLE deskdb.links (
    field_id         uuid NOT NULL REFERENCES deskdb.fields (id) ON DELETE CASCADE,
    source_record_id uuid NOT NULL,
    target_record_id uuid NOT NULL,
    -- ordinal keeps the order the client wrote the linked records in.
    ordinal          integer NOT NULL DEFAULT 0,
    created_at       timestamptz NOT NULL DEFAULT now(),
    -- One record cannot link to the same record twice through one field.
    PRIMARY KEY (field_id, source_record_id, target_record_id)
);

-- Reading one record's linked records, in the order they were written.
CREATE INDEX links_source_idx ON deskdb.links (field_id, source_record_id, ordinal);

-- Finding the records that link to a record: what a one-to-many claim, a
-- blocking delete policy and a derived (lookup or rollup) field read.
CREATE INDEX links_target_idx ON deskdb.links (field_id, target_record_id);

COMMENT ON TABLE deskdb.links IS
    'Edges of link fields: one row per link from a record to a linked record.';

-- A one-to-many link keeps each linked record in one list only. That is a rule
-- of the field, which lives in its options, so it cannot be a plain unique
-- index over the edges: a trigger reads the field's relation and refuses a
-- second claim. The advisory lock serialises the writers of one field, so the
-- check cannot pass twice at the same time; concurrent writes are refused
-- rather than both stored.
CREATE FUNCTION deskdb.link_one_to_many() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    relation text;
BEGIN
    SELECT f.options ->> 'relation' INTO relation
    FROM deskdb.fields f
    WHERE f.id = NEW.field_id;

    IF relation IS DISTINCT FROM 'oneToMany' THEN
        RETURN NEW;
    END IF;

    -- One lock per field: writers of the same link take them in the same
    -- order, so they cannot deadlock.
    PERFORM pg_advisory_xact_lock(hashtextextended('link:' || NEW.field_id::text, 0));

    IF EXISTS (
        SELECT 1 FROM deskdb.links l
        WHERE l.field_id = NEW.field_id
          AND l.target_record_id = NEW.target_record_id
          AND l.source_record_id <> NEW.source_record_id
    ) THEN
        RAISE EXCEPTION 'the linked record already belongs to another record'
            USING ERRCODE = 'unique_violation',
                  CONSTRAINT = 'links_one_to_many_claim',
                  SCHEMA = 'deskdb',
                  TABLE = 'links';
    END IF;

    RETURN NEW;
END;
$$;

CREATE TRIGGER links_one_to_many
    BEFORE INSERT OR UPDATE ON deskdb.links
    FOR EACH ROW EXECUTE FUNCTION deskdb.link_one_to_many();
