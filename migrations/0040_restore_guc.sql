-- M4 review D4: a restore or fork of one base must not switch off the
-- triggers of instance-wide tables. ALTER TABLE ... DISABLE TRIGGER takes a
-- SHARE ROW EXCLUSIVE lock until the restore commits, which blocks every
-- link edit and table change in every workspace for as long as the restore
-- runs. Instead the restore sets deskdb.restoring for its own transaction
-- (set_config(..., true)) and the two trigger functions step aside, the same
-- way deskdb.skip_touch works (0031). Whole-instance restores, where nothing
-- else runs, still disable the triggers.

CREATE OR REPLACE FUNCTION deskdb.link_one_to_many() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    relation text;
BEGIN
    -- The archive's links were valid when they were written.
    IF current_setting('deskdb.restoring', true) = 'on' THEN
        RETURN NEW;
    END IF;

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

-- A Replace deletes the base's tables to load them again; their record
-- history stays.
CREATE OR REPLACE FUNCTION deskdb.drop_record_history() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF current_setting('deskdb.restoring', true) = 'on' THEN
        RETURN OLD;
    END IF;
    DELETE FROM deskdb.record_history WHERE table_id = OLD.id;
    RETURN OLD;
END;
$$;
