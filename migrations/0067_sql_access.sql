-- Read-only SQL for agents (M6-A15, docs/SQL.md). A base can be opened to
-- SQL: its tables then appear as views in a schema sql_<suffix of the base
-- schema>, which the login role deskdb_sql may read while the server holds a
-- lease for the base on that role's connection. Off for every base after the
-- upgrade, so an upgraded install behaves exactly as before.
--
-- The views are built from Go (internal/sqlaccess), not here: the field
-- metadata, the personal data rule and the link knowledge live there.

-- The per-base setting. personal_data is the option of M6-A21 (personal
-- fields in the views); it stays off until that item adds its rule and
-- switch. fingerprint is a hash of the tables and fields as the views were
-- last built: the views are rebuilt when it no longer matches.
CREATE TABLE deskdb.sql_bases (
    base_id       uuid PRIMARY KEY REFERENCES deskdb.bases (id) ON DELETE CASCADE,
    enabled       boolean NOT NULL DEFAULT false,
    personal_data boolean NOT NULL DEFAULT false,
    fingerprint   text NOT NULL DEFAULT '',
    updated_by    uuid REFERENCES deskdb.users (id) ON DELETE SET NULL,
    updated_at    timestamptz NOT NULL DEFAULT now()
);

-- Who may read a base's views right now: the backend of the server's
-- deskdb_sql connection (pid), for one base, until expires_at. The server
-- writes a row before a statement and deletes it afterwards, and empties
-- the table when it starts.
CREATE TABLE deskdb.sql_leases (
    pid        integer PRIMARY KEY,
    base_id    uuid NOT NULL,
    expires_at timestamptz NOT NULL
);

-- The grants of the SQL design, kept by every migration run and restore
-- (db.SyncRoles calls this after deskdb.sync_roles):
--   - the views' owner (deskdb_bases) reads the lease table and the links;
--   - deskdb_sql may connect, and nothing else: no TEMPORARY or CREATE on the
--     database, nothing on the deskdb schema;
--   - PUBLIC loses TEMPORARY on the database (deskdb_owner, deskdb_bases and
--     deskdb_app keep it through the explicit grant of migration 0047).
CREATE FUNCTION deskdb.sync_sql_grants() RETURNS void
LANGUAGE plpgsql
AS $fn$
DECLARE
    db text := current_database();
BEGIN
    IF to_regrole('deskdb_owner') IS NULL OR to_regrole('deskdb_bases') IS NULL OR to_regrole('deskdb_app') IS NULL THEN
        RETURN;
    END IF;
    IF NOT pg_has_role(current_user, 'deskdb_owner', 'MEMBER')
       AND NOT (SELECT rolsuper FROM pg_roles WHERE rolname = current_user) THEN
        RETURN;
    END IF;
    GRANT SELECT ON deskdb.sql_leases, deskdb.links TO deskdb_bases;
    REVOKE INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER ON deskdb.sql_leases, deskdb.links FROM deskdb_bases;
    REVOKE EXECUTE ON FUNCTION deskdb.sync_sql_grants() FROM PUBLIC, deskdb_app, deskdb_bases;
    IF to_regrole('deskdb_sql') IS NOT NULL THEN
        REVOKE ALL ON SCHEMA deskdb FROM deskdb_sql;
        REVOKE ALL ON ALL TABLES IN SCHEMA deskdb FROM deskdb_sql;
        REVOKE ALL ON ALL FUNCTIONS IN SCHEMA deskdb FROM deskdb_sql;
    END IF;

    -- The database: only its owner and a superuser may change these.
    IF NOT (SELECT pg_has_role(current_user, d.datdba, 'USAGE') OR r2.rolsuper
            FROM pg_database d, pg_roles r2 WHERE d.datname = db AND r2.rolname = current_user) THEN
        RETURN;
    END IF;
    EXECUTE format('REVOKE TEMPORARY ON DATABASE %I FROM PUBLIC', db);
    IF to_regrole('deskdb_sql') IS NOT NULL THEN
        EXECUTE format('REVOKE ALL ON DATABASE %I FROM deskdb_sql', db);
        EXECUTE format('GRANT CONNECT ON DATABASE %I TO deskdb_sql', db);
    END IF;
END
$fn$;

SELECT deskdb.sync_sql_grants();
