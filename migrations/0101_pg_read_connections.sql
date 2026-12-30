-- PC03: read connections to a base (internal/pgconn, docs/POSTGRES.md "Read
-- connections"). A member gets a PostgreSQL login (deskdb.pg_logins, kind
-- read) whose schema c_<suffix> holds views of exactly what they may read.
--
-- What the views show is decided in Go (internal/pgconn/read.go), by the
-- maintenance process. That a change of rights reaches them is decided here,
-- by triggers, so that no code path, script or restore can forget it: the
-- transaction that changes something writes a mark for every connection it
-- concerns and queues the job that builds the views again. Marks are rows of
-- their own rather than a column of the connection, so that two changes of a
-- base never wait for each other because of a connection.

CREATE TABLE deskdb.pg_read_connections (
    id               uuid PRIMARY KEY,
    -- The login goes last, when its role is gone; until then a deleted
    -- connection is only a login that is being dropped.
    login_id         uuid NOT NULL UNIQUE REFERENCES deskdb.pg_logins (id) ON DELETE CASCADE,
    base_id          uuid NOT NULL REFERENCES deskdb.bases (id) ON DELETE CASCADE,
    user_id          uuid NOT NULL REFERENCES deskdb.users (id) ON DELETE CASCADE,
    name             text NOT NULL CHECK (name <> '' AND length(name) <= 100),
    -- Personal data the member may see in clear is in the views too.
    include_personal boolean NOT NULL DEFAULT false,
    -- Whether the session that made it, or last set its password, was signed
    -- in with two factors: a workspace may require that.
    two_factor       boolean NOT NULL DEFAULT false,
    expires_at       timestamptz,
    -- Identifies the views as they were last built; empty: never.
    fingerprint      text NOT NULL DEFAULT '',
    built_at         timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX pg_read_connections_base ON deskdb.pg_read_connections (base_id, user_id);
CREATE INDEX pg_read_connections_user ON deskdb.pg_read_connections (user_id);

-- Changes that the views of a connection do not show yet. The build deletes
-- the marks it has seen before it read anything else.
CREATE TABLE deskdb.pg_read_changes (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- No foreign key: a change must not wait for, or fail because of, a
    -- connection that is revoked at the same moment.
    connection_id uuid NOT NULL,
    -- grow: more to see, or other names; the old views may go on until the new
    --   ones are there.
    -- shrink: something may have been taken away. The views refuse every
    --   statement from the commit on, until they are built again.
    -- evict: a change of the tables waits for a session of this connection.
    kind          text NOT NULL CHECK (kind IN ('grow', 'shrink', 'evict')),
    at            timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX pg_read_changes_connection ON deskdb.pg_read_changes (connection_id);

-- pg_read_changed marks the connections of a workspace, a base or a user (the
-- ones given) and queues their build. A transaction that changes many things
-- writes one mark of a kind and one job: both carry the transaction's time.
-- The job is what pgconn.Logins queues (kind, payload, attempts, priority).
CREATE FUNCTION deskdb.pg_read_changed(p_workspace uuid, p_base uuid, p_user uuid, p_kind text) RETURNS void
LANGUAGE plpgsql
AS $fn$
BEGIN
    IF p_workspace IS NULL AND p_base IS NULL AND p_user IS NULL
       OR NOT EXISTS (SELECT 1 FROM deskdb.pg_read_connections) THEN
        RETURN;
    END IF;
    INSERT INTO deskdb.pg_read_changes (connection_id, kind)
    SELECT c.id, p_kind
    FROM deskdb.pg_read_connections c
    WHERE (p_base IS NULL OR c.base_id = p_base)
      AND (p_user IS NULL OR c.user_id = p_user)
      AND (p_workspace IS NULL OR c.base_id IN (SELECT b.id FROM deskdb.bases b WHERE b.workspace_id = p_workspace))
      AND NOT EXISTS (SELECT 1 FROM deskdb.pg_read_changes m
                      WHERE m.connection_id = c.id AND m.kind = p_kind AND m.at = now());
    INSERT INTO deskdb.jobs (kind, payload, max_attempts, priority)
    SELECT 'pgconn.apply', jsonb_build_object('loginId', l.id), 6, 10
    FROM deskdb.pg_read_connections c JOIN deskdb.pg_logins l ON l.id = c.login_id
    WHERE l.state IN ('active', 'pending')
      AND (p_base IS NULL OR c.base_id = p_base)
      AND (p_user IS NULL OR c.user_id = p_user)
      AND (p_workspace IS NULL OR c.base_id IN (SELECT b.id FROM deskdb.bases b WHERE b.workspace_id = p_workspace))
      AND NOT EXISTS (SELECT 1 FROM deskdb.jobs j
                      WHERE j.kind = 'pgconn.apply' AND j.state = 'queued' AND j.created_at = now()
                        AND j.payload ->> 'loginId' = l.id::text);
END
$fn$;

CREATE FUNCTION deskdb.pg_read_on_table() RETURNS trigger
LANGUAGE plpgsql
AS $fn$
BEGIN
    IF TG_OP = 'INSERT' THEN
        PERFORM deskdb.pg_read_changed(NULL, NEW.base_id, NULL, 'grow');
    ELSIF TG_OP = 'DELETE' THEN
        IF OLD.deleted_at IS NULL THEN
            PERFORM deskdb.pg_read_changed(NULL, OLD.base_id, NULL, 'shrink');
        END IF;
    ELSIF (OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL) OR (NEW.personal_data AND NOT OLD.personal_data)
       OR NEW.physical_name <> OLD.physical_name OR NEW.base_id <> OLD.base_id THEN
        PERFORM deskdb.pg_read_changed(NULL, OLD.base_id, NULL, 'shrink');
        IF NEW.base_id <> OLD.base_id THEN
            PERFORM deskdb.pg_read_changed(NULL, NEW.base_id, NULL, 'grow');
        END IF;
    ELSIF (OLD.name, OLD.ordinal, OLD.deleted_at, OLD.personal_data)
          IS DISTINCT FROM (NEW.name, NEW.ordinal, NEW.deleted_at, NEW.personal_data) THEN
        PERFORM deskdb.pg_read_changed(NULL, NEW.base_id, NULL, 'grow');
    END IF;
    RETURN NULL;
END
$fn$;
CREATE TRIGGER pg_read_changed AFTER INSERT OR UPDATE OR DELETE ON deskdb.tables
    FOR EACH ROW EXECUTE FUNCTION deskdb.pg_read_on_table();

-- A link shows what the primary field of its table allows, so a change of a
-- link or of a primary field can take away a column of another table.
CREATE FUNCTION deskdb.pg_read_on_field() RETURNS trigger
LANGUAGE plpgsql
AS $fn$
DECLARE
    base uuid;
    kind text := 'grow';
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF OLD.deleted_at IS NOT NULL THEN
            RETURN NULL;
        END IF;
        kind := 'shrink';
    ELSIF TG_OP = 'UPDATE' THEN
        IF (OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL)
           OR (NEW.personal_data AND NOT OLD.personal_data) OR (OLD.not_personal AND NOT NEW.not_personal)
           OR NEW.type <> OLD.type OR NEW.physical_name <> OLD.physical_name OR NEW.table_id <> OLD.table_id
           OR NEW.is_primary <> OLD.is_primary
           OR (NEW.options IS DISTINCT FROM OLD.options AND (NEW.type = 'link' OR NEW.is_primary)) THEN
            kind := 'shrink';
        ELSIF (OLD.name, OLD.ordinal, OLD.deleted_at, OLD.personal_data, OLD.not_personal, OLD.options)
              IS NOT DISTINCT FROM (NEW.name, NEW.ordinal, NEW.deleted_at, NEW.personal_data, NEW.not_personal, NEW.options) THEN
            RETURN NULL;
        END IF;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM deskdb.pg_read_connections) THEN
        RETURN NULL;
    END IF;
    SELECT t.base_id INTO base FROM deskdb.tables t WHERE t.id = CASE WHEN TG_OP = 'DELETE' THEN OLD.table_id ELSE NEW.table_id END;
    PERFORM deskdb.pg_read_changed(NULL, base, NULL, kind);
    RETURN NULL;
END
$fn$;
CREATE TRIGGER pg_read_changed AFTER INSERT OR UPDATE OR DELETE ON deskdb.fields
    FOR EACH ROW EXECUTE FUNCTION deskdb.pg_read_on_field();

-- Table and field rules: only "hide" concerns a reader.
CREATE FUNCTION deskdb.pg_read_on_rule() RETURNS trigger
LANGUAGE plpgsql
AS $fn$
DECLARE
    base uuid;
    was  boolean := TG_OP <> 'INSERT' AND OLD.access = 'hide';
    is_  boolean := TG_OP <> 'DELETE' AND NEW.access = 'hide';
    tab  uuid;
BEGIN
    IF NOT was AND NOT is_ THEN
        RETURN NULL;
    END IF;
    IF TG_TABLE_NAME = 'table_access' THEN
        tab := CASE WHEN TG_OP = 'DELETE' THEN OLD.table_id ELSE NEW.table_id END;
    ELSE
        SELECT f.table_id INTO tab FROM deskdb.fields f
        WHERE f.id = CASE WHEN TG_OP = 'DELETE' THEN OLD.field_id ELSE NEW.field_id END;
    END IF;
    SELECT t.base_id INTO base FROM deskdb.tables t WHERE t.id = tab;
    PERFORM deskdb.pg_read_changed(NULL, base, NULL, CASE WHEN is_ THEN 'shrink' ELSE 'grow' END);
    RETURN NULL;
END
$fn$;
CREATE TRIGGER pg_read_changed AFTER INSERT OR UPDATE OR DELETE ON deskdb.table_access
    FOR EACH ROW EXECUTE FUNCTION deskdb.pg_read_on_rule();
CREATE TRIGGER pg_read_changed AFTER INSERT OR UPDATE OR DELETE ON deskdb.field_access
    FOR EACH ROW EXECUTE FUNCTION deskdb.pg_read_on_rule();

-- Another role may have other rules, higher or lower, so every change of one
-- counts as something taken away.
CREATE FUNCTION deskdb.pg_read_on_member() RETURNS trigger
LANGUAGE plpgsql
AS $fn$
BEGIN
    IF TG_OP = 'DELETE' THEN
        PERFORM deskdb.pg_read_changed(OLD.workspace_id, NULL, OLD.user_id, 'shrink');
    ELSIF NEW.role <> OLD.role OR NEW.personal_data <> OLD.personal_data THEN
        PERFORM deskdb.pg_read_changed(NEW.workspace_id, NULL, NEW.user_id, 'shrink');
    END IF;
    RETURN NULL;
END
$fn$;
CREATE TRIGGER pg_read_changed AFTER UPDATE OR DELETE ON deskdb.memberships
    FOR EACH ROW EXECUTE FUNCTION deskdb.pg_read_on_member();

CREATE FUNCTION deskdb.pg_read_on_base_role() RETURNS trigger
LANGUAGE plpgsql
AS $fn$
BEGIN
    IF TG_OP <> 'INSERT' THEN
        PERFORM deskdb.pg_read_changed(NULL, OLD.base_id, OLD.user_id, 'shrink');
    END IF;
    IF TG_OP <> 'DELETE' THEN
        PERFORM deskdb.pg_read_changed(NULL, NEW.base_id, NEW.user_id, 'shrink');
    END IF;
    RETURN NULL;
END
$fn$;
CREATE TRIGGER pg_read_changed AFTER INSERT OR UPDATE OR DELETE ON deskdb.base_roles
    FOR EACH ROW EXECUTE FUNCTION deskdb.pg_read_on_base_role();

-- A base in the trash is read by nobody; its connections come back with it.
CREATE FUNCTION deskdb.pg_read_on_base() RETURNS trigger
LANGUAGE plpgsql
AS $fn$
BEGIN
    PERFORM deskdb.pg_read_changed(NULL, NEW.id, NULL, 'shrink');
    RETURN NULL;
END
$fn$;
CREATE TRIGGER pg_read_changed AFTER UPDATE ON deskdb.bases
    FOR EACH ROW WHEN (OLD.deleted_at IS DISTINCT FROM NEW.deleted_at OR OLD.workspace_id <> NEW.workspace_id
                       OR OLD.schema_name <> NEW.schema_name)
    EXECUTE FUNCTION deskdb.pg_read_on_base();

CREATE FUNCTION deskdb.pg_read_on_workspace() RETURNS trigger
LANGUAGE plpgsql
AS $fn$
BEGIN
    PERFORM deskdb.pg_read_changed(NEW.id, NULL, NULL, 'shrink');
    RETURN NULL;
END
$fn$;
CREATE TRIGGER pg_read_changed AFTER UPDATE ON deskdb.workspaces
    FOR EACH ROW WHEN (NEW.require_two_factor AND NOT OLD.require_two_factor)
    EXECUTE FUNCTION deskdb.pg_read_on_workspace();

CREATE FUNCTION deskdb.pg_read_on_user() RETURNS trigger
LANGUAGE plpgsql
AS $fn$
BEGIN
    PERFORM deskdb.pg_read_changed(NULL, NULL, NEW.id, 'shrink');
    RETURN NULL;
END
$fn$;
CREATE TRIGGER pg_read_changed AFTER UPDATE ON deskdb.users
    FOR EACH ROW WHEN (OLD.disabled_at IS NULL AND NEW.disabled_at IS NOT NULL)
    EXECUTE FUNCTION deskdb.pg_read_on_user();

-- However a connection goes (revoked, or with its base, workspace or user),
-- its login goes too: closed for reading at once, because the views look for
-- this row, and dropped by the job.
CREATE FUNCTION deskdb.pg_read_dropped() RETURNS trigger
LANGUAGE plpgsql
AS $fn$
BEGIN
    DELETE FROM deskdb.pg_read_changes WHERE connection_id = OLD.id;
    UPDATE deskdb.pg_logins SET state = 'dropping', pending_verifier = NULL, version = version + 1, updated_at = now()
    WHERE id = OLD.login_id AND state <> 'dropping';
    IF FOUND THEN
        INSERT INTO deskdb.jobs (kind, payload, max_attempts, priority)
        VALUES ('pgconn.apply', jsonb_build_object('loginId', OLD.login_id), 6, 10);
    END IF;
    RETURN NULL;
END
$fn$;
CREATE TRIGGER pg_read_dropped AFTER DELETE ON deskdb.pg_read_connections
    FOR EACH ROW EXECUTE FUNCTION deskdb.pg_read_dropped();

-- The owner of the views (deskdb_bases) reads what their condition needs, and
-- of a login only its state. Kept by every migration run and restore
-- (db.SyncRoles).
CREATE FUNCTION deskdb.sync_pg_read_grants() RETURNS void
LANGUAGE plpgsql
AS $fn$
BEGIN
    IF to_regrole('deskdb_owner') IS NULL OR to_regrole('deskdb_bases') IS NULL OR to_regrole('deskdb_app') IS NULL THEN
        RETURN;
    END IF;
    IF NOT pg_has_role(current_user, 'deskdb_owner', 'MEMBER')
       AND NOT (SELECT rolsuper FROM pg_roles WHERE rolname = current_user) THEN
        RETURN;
    END IF;
    REVOKE ALL ON deskdb.pg_read_connections, deskdb.pg_read_changes, deskdb.pg_logins FROM deskdb_bases;
    GRANT SELECT (login_id, id, expires_at) ON deskdb.pg_read_connections TO deskdb_bases;
    GRANT SELECT ON deskdb.pg_read_changes TO deskdb_bases;
    GRANT SELECT (id, state) ON deskdb.pg_logins TO deskdb_bases;
    REVOKE EXECUTE ON FUNCTION deskdb.sync_pg_read_grants() FROM PUBLIC, deskdb_app, deskdb_bases;
END
$fn$;

SELECT deskdb.sync_pg_read_grants();
