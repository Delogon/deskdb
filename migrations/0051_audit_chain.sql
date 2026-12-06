-- M5-S13: tamper-evident audit log (docs/AUDIT.md, "Tamper evidence").
--
-- Every audit row is chained to the one before it: it stores the SHA-256 hash
-- of its own canonical content and of the previous row's hash. Changing,
-- removing or reordering a row breaks the chain from that row on. Once a day
-- the head of the chain is written to deskdb.audit_anchors (and to every
-- backup manifest and to the alert channels), so that cutting the newest rows
-- off is noticed too. Retention removes the oldest rows and leaves a pruning
-- marker in deskdb.audit_prunes, which keeps the hash of the last row it
-- removed, so the chain stays verifiable from the marker on.
--
-- The chain is built when the change commits, by a deferred constraint trigger
-- (the lock that serialises the chain head is then held for the commit only,
-- never while a change still takes row locks, so audit writes cannot cause
-- deadlocks). Rows that existed before this migration are hashed by
-- deskdb.audit_backfill (the job audit.backfill; up to 10,000 rows right here).
-- While rows wait for it, new rows wait too, and are hashed in id order after
-- them, so the chain is valid once the backfill finishes.
--
-- Privileges: the runtime role may only INSERT and SELECT in audit_events and
-- only SELECT in the two new tables (sync_audit_grants, called by sync_roles,
-- keeps it so after every migration and restore). What must modify the chain
-- afterwards (backfill, anchor, pruning, signatures) runs in SECURITY DEFINER
-- functions of the owner with a pinned search_path.

ALTER TABLE deskdb.audit_events
    ADD COLUMN seq       bigint,
    ADD COLUMN prev_hash bytea,
    ADD COLUMN hash      bytea;

-- The position in the chain: 1, 2, 3... without gaps, in the order the rows
-- committed. Rows waiting for the backfill have none.
CREATE UNIQUE INDEX audit_events_seq_idx ON deskdb.audit_events (seq) WHERE seq IS NOT NULL;
CREATE INDEX audit_events_unchained_idx ON deskdb.audit_events (id) WHERE seq IS NULL;

CREATE TABLE deskdb.audit_prunes (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    pruned_at     timestamptz NOT NULL DEFAULT now(),
    -- Every row up to and including this position was removed.
    through_seq   bigint NOT NULL UNIQUE,
    -- The hash of the row at through_seq: the prev_hash of the oldest row left.
    last_hash     bytea NOT NULL,
    rows_pruned   bigint NOT NULL,
    cutoff        timestamptz NOT NULL,
    -- Set by the signer of M5-S15 (internal/auditchain.Signer); empty until then.
    signature     bytea,
    signature_alg text
);

CREATE TABLE deskdb.audit_anchors (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    anchored_at   timestamptz NOT NULL DEFAULT now(),
    -- The chain head: position and hash of the newest chained row.
    head_seq      bigint NOT NULL,
    head_hash     bytea NOT NULL,
    -- How many audit rows were stored at the time.
    row_count     bigint NOT NULL,
    signature     bytea,
    signature_alg text
);
CREATE INDEX audit_anchors_time_idx ON deskdb.audit_anchors (anchored_at DESC);

-- One field of the canonical encoding: 0x00 for NULL, else 0x01, the length in
-- bytes as 8 bytes big-endian, and the UTF-8 bytes.
CREATE FUNCTION deskdb.audit_field(v text) RETURNS bytea
LANGUAGE sql IMMUTABLE PARALLEL SAFE
SET search_path = pg_catalog
AS $$
    SELECT CASE WHEN v IS NULL THEN '\x00'::bytea
                ELSE '\x01'::bytea || int8send(octet_length(convert_to(v, 'UTF8'))::bigint) || convert_to(v, 'UTF8') END
$$;

-- The hash of a row: SHA-256 over "deskdb-audit-v1", the previous hash (32
-- bytes, zeros for the first row) and the fields below in this order. details
-- is its jsonb text form; created_at is microseconds since the Unix epoch.
CREATE FUNCTION deskdb.audit_row_hash(prev bytea, r deskdb.audit_events) RETURNS bytea
LANGUAGE sql IMMUTABLE PARALLEL SAFE
SET search_path = pg_catalog, deskdb
AS $$
    SELECT sha256(
        convert_to('deskdb-audit-v1', 'UTF8') || prev
        || deskdb.audit_field(r.seq::text)
        || deskdb.audit_field(r.id::text)
        || deskdb.audit_field((extract(epoch FROM r.created_at) * 1000000)::bigint::text)
        || deskdb.audit_field(r.workspace_id::text)
        || deskdb.audit_field(r.actor_id::text)
        || deskdb.audit_field(r.action)
        || deskdb.audit_field(r.object_type)
        || deskdb.audit_field(r.object_id)
        || deskdb.audit_field(r.ip)
        || deskdb.audit_field(r.user_agent)
        || deskdb.audit_field(r.details::text))
$$;

-- The head of the chain: the newest chained row, else the last pruning marker
-- (all rows pruned), else nothing (the chain starts at 1 with a zero hash).
-- The caller holds the chain lock.
CREATE FUNCTION deskdb.audit_head(OUT head_seq bigint, OUT head_hash bytea)
LANGUAGE plpgsql
SET search_path = pg_catalog, deskdb
AS $$
BEGIN
    SELECT e.seq, e.hash INTO head_seq, head_hash
    FROM deskdb.audit_events e WHERE e.seq IS NOT NULL ORDER BY e.seq DESC LIMIT 1;
    IF head_seq IS NULL THEN
        SELECT p.through_seq, p.last_hash INTO head_seq, head_hash
        FROM deskdb.audit_prunes p ORDER BY p.through_seq DESC LIMIT 1;
    END IF;
    IF head_seq IS NULL THEN
        head_seq := 0;
        head_hash := '\x0000000000000000000000000000000000000000000000000000000000000000'::bytea;
    END IF;
END
$$;

-- Nobody sets the chain columns of a new row but the trigger below.
CREATE FUNCTION deskdb.audit_chain_reset() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, deskdb
AS $$
BEGIN
    NEW.seq := NULL;
    NEW.prev_hash := NULL;
    NEW.hash := NULL;
    RETURN NEW;
END
$$;

-- Chains the new row when its transaction commits. The lock key is the same
-- in every function that changes the chain.
CREATE FUNCTION deskdb.audit_chain_seal() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, deskdb
AS $$
DECLARE
    r deskdb.audit_events%ROWTYPE;
    h record;
BEGIN
    PERFORM pg_advisory_xact_lock(7002011150921393969);
    SELECT * INTO r FROM deskdb.audit_events WHERE id = NEW.id;
    IF NOT FOUND OR r.seq IS NOT NULL THEN
        RETURN NULL;
    END IF;
    -- Older rows wait for the backfill: this one waits behind them.
    IF EXISTS (SELECT 1 FROM deskdb.audit_events WHERE seq IS NULL AND id < NEW.id) THEN
        RETURN NULL;
    END IF;
    SELECT * INTO h FROM deskdb.audit_head();
    r.seq := h.head_seq + 1;
    r.prev_hash := h.head_hash;
    r.hash := deskdb.audit_row_hash(h.head_hash, r);
    UPDATE deskdb.audit_events SET seq = r.seq, prev_hash = r.prev_hash, hash = r.hash WHERE id = r.id;
    RETURN NULL;
END
$$;

CREATE TRIGGER audit_events_chain_reset BEFORE INSERT ON deskdb.audit_events
    FOR EACH ROW EXECUTE FUNCTION deskdb.audit_chain_reset();
CREATE CONSTRAINT TRIGGER audit_events_chain_seal AFTER INSERT ON deskdb.audit_events
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION deskdb.audit_chain_seal();

-- Chains up to batch rows that have no position yet, oldest id first, and
-- returns how many. Zero means the backfill is done.
CREATE FUNCTION deskdb.audit_backfill(batch integer DEFAULT 5000) RETURNS integer
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, deskdb
AS $$
DECLARE
    r deskdb.audit_events%ROWTYPE;
    h record;
    n integer := 0;
BEGIN
    IF batch < 1 OR batch > 100000 THEN
        RAISE EXCEPTION 'the batch size must be 1 to 100000' USING ERRCODE = '22023';
    END IF;
    PERFORM pg_advisory_xact_lock(7002011150921393969);
    SELECT * INTO h FROM deskdb.audit_head();
    FOR r IN SELECT * FROM deskdb.audit_events WHERE seq IS NULL ORDER BY id LIMIT batch FOR UPDATE LOOP
        r.seq := h.head_seq + 1;
        r.prev_hash := h.head_hash;
        r.hash := deskdb.audit_row_hash(h.head_hash, r);
        UPDATE deskdb.audit_events SET seq = r.seq, prev_hash = r.prev_hash, hash = r.hash WHERE id = r.id;
        h.head_seq := r.seq;
        h.head_hash := r.hash;
        n := n + 1;
    END LOOP;
    RETURN n;
END
$$;

-- Writes the anchor of the day: the chain head, the number of stored rows and
-- the time. Returns it, or nothing while the chain is empty.
CREATE FUNCTION deskdb.audit_anchor_now() RETURNS deskdb.audit_anchors
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, deskdb
AS $$
DECLARE
    h record;
    a deskdb.audit_anchors%ROWTYPE;
BEGIN
    PERFORM pg_advisory_xact_lock(7002011150921393969);
    SELECT * INTO h FROM deskdb.audit_head();
    IF h.head_seq = 0 THEN
        RETURN NULL;
    END IF;
    INSERT INTO deskdb.audit_anchors (head_seq, head_hash, row_count)
    VALUES (h.head_seq, h.head_hash, (SELECT count(*) FROM deskdb.audit_events))
    RETURNING * INTO a;
    RETURN a;
END
$$;

-- Removes the oldest chained rows that are older than cutoff, up to batch of
-- them, and records the pruning marker. It removes only a run of rows from the
-- start of the chain, never the newest row, and refuses a cutoff less than 23
-- hours in the past (the shortest retention is 24 hours), so it cannot be used
-- to wipe recent history. Returns how many rows it removed.
CREATE FUNCTION deskdb.audit_prune(cutoff timestamptz, batch integer DEFAULT 10000) RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, deskdb
AS $$
DECLARE
    head_seq bigint;
    last_seq bigint;
    last_hash bytea;
    n bigint;
BEGIN
    IF cutoff > now() - interval '23 hours' THEN
        RAISE EXCEPTION 'audit events are kept for at least a day' USING ERRCODE = '22023';
    END IF;
    IF batch < 1 OR batch > 100000 THEN
        RAISE EXCEPTION 'the batch size must be 1 to 100000' USING ERRCODE = '22023';
    END IF;
    PERFORM pg_advisory_xact_lock(7002011150921393969);
    SELECT max(seq) INTO head_seq FROM deskdb.audit_events;
    IF head_seq IS NULL THEN
        RETURN 0;
    END IF;
    WITH oldest AS (
        SELECT e.seq, e.created_at FROM deskdb.audit_events e WHERE e.seq IS NOT NULL ORDER BY e.seq LIMIT batch
    ), stop AS (
        SELECT min(o.seq) AS seq FROM oldest o WHERE o.created_at >= cutoff
    )
    SELECT max(o.seq) INTO last_seq FROM oldest o, stop s
    WHERE o.created_at < cutoff AND (s.seq IS NULL OR o.seq < s.seq) AND o.seq < head_seq;
    IF last_seq IS NULL THEN
        RETURN 0;
    END IF;
    SELECT e.hash INTO last_hash FROM deskdb.audit_events e WHERE e.seq = last_seq;
    DELETE FROM deskdb.audit_events WHERE seq IS NOT NULL AND seq <= last_seq;
    GET DIAGNOSTICS n = ROW_COUNT;
    INSERT INTO deskdb.audit_prunes (through_seq, last_hash, rows_pruned, cutoff)
    VALUES (last_seq, last_hash, n, cutoff);
    RETURN n;
END
$$;

-- Stores a signature on an anchor or a pruning marker that has none yet. The
-- signer of M5-S15 calls it; nothing else changes either table afterwards.
CREATE FUNCTION deskdb.audit_set_signature(kind text, row_id bigint, sig bytea, alg text) RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, deskdb
AS $$
DECLARE
    n bigint;
BEGIN
    IF kind = 'anchor' THEN
        UPDATE deskdb.audit_anchors SET signature = sig, signature_alg = alg WHERE id = row_id AND signature IS NULL;
    ELSIF kind = 'prune' THEN
        UPDATE deskdb.audit_prunes SET signature = sig, signature_alg = alg WHERE id = row_id AND signature IS NULL;
    ELSE
        RAISE EXCEPTION 'unknown kind %', kind USING ERRCODE = '22023';
    END IF;
    GET DIAGNOSTICS n = ROW_COUNT;
    RETURN n = 1;
END
$$;

REVOKE EXECUTE ON FUNCTION deskdb.audit_chain_seal(), deskdb.audit_chain_reset() FROM PUBLIC;
REVOKE EXECUTE ON FUNCTION deskdb.audit_backfill(integer), deskdb.audit_anchor_now(),
    deskdb.audit_prune(timestamptz, integer), deskdb.audit_set_signature(text, bigint, bytea, text) FROM PUBLIC;

-- The grants of the runtime role on the audit tables. sync_roles (below) calls
-- it, so a migration and a restore keep them.
CREATE FUNCTION deskdb.sync_audit_grants() RETURNS void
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
    REVOKE UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER ON deskdb.audit_events FROM deskdb_app, deskdb_bases;
    GRANT SELECT, INSERT ON deskdb.audit_events TO deskdb_app;
    REVOKE INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER ON deskdb.audit_anchors, deskdb.audit_prunes FROM deskdb_app, deskdb_bases;
    GRANT SELECT ON deskdb.audit_anchors, deskdb.audit_prunes TO deskdb_app;
    REVOKE EXECUTE ON FUNCTION deskdb.sync_audit_grants() FROM PUBLIC, deskdb_app, deskdb_bases;
END
$fn$;

-- sync_roles of 0047 with one addition: the call of sync_audit_grants after
-- the default privileges.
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
    -- M5-S13: the audit tables are append-only for the runtime role.
    PERFORM deskdb.sync_audit_grants();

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

-- The rows of an install that already has an audit log: the first batch here
-- (all of them on a small install), the rest by the job audit.backfill.
SELECT deskdb.audit_backfill(10000);

SELECT deskdb.sync_roles();
