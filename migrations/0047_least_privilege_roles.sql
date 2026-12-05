-- M5-S09: least-privilege database roles.
--
-- Three roles (docs/INSTALL.md, "Database roles"): deskdb_owner owns the
-- database and this schema and runs migrations, backups and restores;
-- deskdb_bases is a group role that owns every base schema (b_*); deskdb_app is
-- what `deskdb serve` connects as. The app role can read and write the data
-- here but cannot change the structure, and it creates base schemas and
-- tables as deskdb_bases (it is a member).
--
-- The roles themselves are created outside the migrations, because creating a
-- role needs more than the owner has: `deskdb migrate` does it when it finds a
-- superuser connection, the all-in-one image and the compose init script do it
-- on first start, and docs/INSTALL.md gives the statements for a managed
-- PostgreSQL. This migration only installs deskdb.sync_roles(), which sets
-- the grants, and runs it. Without the roles it does nothing, so a single-role
-- setup keeps working (the setup scorecard reports it). A migration run and a
-- restore run sync_roles() again, because a restore replaces this schema and
-- with it its default privileges.

CREATE OR REPLACE FUNCTION deskdb.sync_roles() RETURNS void
LANGUAGE plpgsql
AS $fn$
DECLARE
    db text := current_database();
    r  record;
BEGIN
    IF to_regrole('deskdb_owner') IS NULL OR to_regrole('deskdb_bases') IS NULL OR to_regrole('deskdb_app') IS NULL THEN
        RETURN;
    END IF;
    -- Only the owner (or a superuser) maintains the grants.
    IF NOT pg_has_role(current_user, 'deskdb_owner', 'MEMBER')
       AND NOT (SELECT rolsuper FROM pg_roles WHERE rolname = current_user) THEN
        RETURN;
    END IF;

    -- The deskdb schema: the app reads and writes rows, nothing else.
    REVOKE ALL ON SCHEMA deskdb FROM PUBLIC;
    GRANT USAGE ON SCHEMA deskdb TO deskdb_app, deskdb_bases;
    GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA deskdb TO deskdb_app;
    REVOKE TRUNCATE, REFERENCES, TRIGGER ON ALL TABLES IN SCHEMA deskdb FROM deskdb_app, deskdb_bases;
    -- The log of applied migrations is the owner's.
    REVOKE INSERT, UPDATE, DELETE ON deskdb.schema_migrations FROM deskdb_app;
    GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA deskdb TO deskdb_app;
    GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA deskdb TO deskdb_app, deskdb_bases;
    REVOKE EXECUTE ON FUNCTION deskdb.sync_roles() FROM PUBLIC, deskdb_app, deskdb_bases;
    -- What later migrations create gets the same grants.
    ALTER DEFAULT PRIVILEGES FOR ROLE deskdb_owner IN SCHEMA deskdb
        GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO deskdb_app;
    ALTER DEFAULT PRIVILEGES FOR ROLE deskdb_owner IN SCHEMA deskdb
        GRANT USAGE, SELECT ON SEQUENCES TO deskdb_app;
    ALTER DEFAULT PRIVILEGES FOR ROLE deskdb_owner IN SCHEMA deskdb
        GRANT EXECUTE ON FUNCTIONS TO deskdb_app, deskdb_bases;

    -- Base schemas belong to deskdb_bases, whoever brought them in (a restore
    -- runs as the owner). Tables, views, standalone sequences, functions and
    -- types are moved; indexes, toast tables and the sequences of identity
    -- columns follow their table.
    FOR r IN SELECT n.nspname FROM pg_namespace n
             WHERE n.nspname LIKE 'b\_%' AND n.nspowner <> 'deskdb_bases'::regrole LOOP
        EXECUTE format('ALTER SCHEMA %I OWNER TO deskdb_bases', r.nspname);
    END LOOP;
    FOR r IN SELECT c.oid::regclass::text AS name FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
             WHERE n.nspname LIKE 'b\_%' AND c.relkind IN ('r', 'p', 'v', 'm', 'f') AND c.relowner <> 'deskdb_bases'::regrole LOOP
        EXECUTE format('ALTER TABLE %s OWNER TO deskdb_bases', r.name);
    END LOOP;
    FOR r IN SELECT c.oid::regclass::text AS name FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
             WHERE n.nspname LIKE 'b\_%' AND c.relkind = 'S' AND c.relowner <> 'deskdb_bases'::regrole
               AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid
                               AND d.deptype IN ('a', 'i')) LOOP
        EXECUTE format('ALTER SEQUENCE %s OWNER TO deskdb_bases', r.name);
    END LOOP;
    FOR r IN SELECT p.oid::regprocedure::text AS name FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
             WHERE n.nspname LIKE 'b\_%' AND p.prokind IN ('f', 'p') AND p.proowner <> 'deskdb_bases'::regrole LOOP
        EXECUTE format('ALTER ROUTINE %s OWNER TO deskdb_bases', r.name);
    END LOOP;
    FOR r IN SELECT t.oid::regtype::text AS name FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
             WHERE n.nspname LIKE 'b\_%' AND t.typtype IN ('e', 'd', 'r', 'm') AND t.typowner <> 'deskdb_bases'::regrole LOOP
        EXECUTE format('ALTER TYPE %s OWNER TO deskdb_bases', r.name);
    END LOOP;

    -- The database: only the database owner and a superuser may change these.
    IF NOT (SELECT pg_has_role(current_user, d.datdba, 'USAGE') OR r2.rolsuper
            FROM pg_database d, pg_roles r2 WHERE d.datname = db AND r2.rolname = current_user) THEN
        RETURN;
    END IF;
    -- Nobody creates schemas or objects in the database or in public unless
    -- the design says so; deskdb_bases creates base schemas.
    EXECUTE format('REVOKE CREATE ON DATABASE %I FROM PUBLIC', db);
    EXECUTE format('GRANT CONNECT, TEMPORARY ON DATABASE %I TO deskdb_owner, deskdb_bases, deskdb_app', db);
    EXECUTE format('GRANT CREATE ON DATABASE %I TO deskdb_owner, deskdb_bases', db);
    REVOKE ALL ON SCHEMA public FROM PUBLIC;
    -- Other clients are covered too: no statement, lock wait or idle
    -- transaction lasts forever. The server and long jobs set their own limits
    -- per session where they need more (migrations, backups).
    EXECUTE format('ALTER DATABASE %I SET statement_timeout = ''10min''', db);
    EXECUTE format('ALTER DATABASE %I SET lock_timeout = ''1min''', db);
    EXECUTE format('ALTER DATABASE %I SET idle_in_transaction_session_timeout = ''5min''', db);
END
$fn$;

SELECT deskdb.sync_roles();
