-- M7-D03: the partitioning engine and a partitioned record history.
--
-- 1. Functions every partitioned table uses (internal/partition): the lowest
--    UUIDv7 of a moment and the moment of a UUIDv7, the partitions of a parent
--    with their ranges, and the two operations that change partitions: ensure
--    (create what is missing for a range) and drop before a cutoff. They run
--    with the rights of the caller: the server creates the partitions of base
--    tables as deskdb_bases, which owns them.
-- 2. deskdb.record_history becomes partitioned by created_at, a month per
--    partition by default (setting history.partition_width). Retention drops
--    whole partitions instead of deleting row by row.
-- 3. The runtime role (deskdb_app) does not own record_history, and partition
--    DDL needs the owner. History is written with every record write, so its
--    partitions must never depend on the maintenance process: two functions
--    that run as their owner (SECURITY DEFINER) create and drop the
--    partitions of this one table, with fixed rules and a fixed search_path.
--
-- Partitions are named <parent>_p<yyyymmdd> after their start (UTC). Ranges
-- are explicit, so partitions of different widths live under one parent; the
-- width is only the default for new ones. There is never a DEFAULT partition.

-- ------------------------------------------------------------ helpers

-- The lowest UUIDv7 of the millisecond of t: the 48-bit Unix time in
-- milliseconds, version 7, variant 10, everything else zero. Bytewise order of
-- UUIDv7 values is time order, so these are the bounds of a uuid partition key.
CREATE FUNCTION deskdb.uuidv7_floor(t timestamptz) RETURNS uuid
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
    SELECT (lpad(to_hex(floor(extract(epoch FROM t) * 1000)::bigint), 12, '0') || '70008000000000000000')::uuid
$$;

-- The millisecond a UUIDv7 was made in.
CREATE FUNCTION deskdb.uuidv7_time(u uuid) RETURNS timestamptz
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
    SELECT to_timestamp((('x' || substr(replace(u::text, '-', ''), 1, 12))::bit(48)::bigint)::numeric / 1000)
$$;

-- The partitions of a parent with their ranges as moments, oldest first.
-- key_kind is 'timestamptz' or 'uuidv7'. An open end (MINVALUE, MAXVALUE) is
-- -infinity or infinity; a DEFAULT partition is left out (DeskDB never makes
-- one). Bounds print in the session's time zone, hence the fixed settings.
CREATE FUNCTION deskdb.partition_list(parent regclass, key_kind text)
RETURNS TABLE (name text, from_ts timestamptz, to_ts timestamptz)
LANGUAGE plpgsql STABLE
SET search_path = pg_catalog, deskdb, pg_temp
SET TimeZone = 'UTC'
SET DateStyle = 'ISO, YMD'
AS $fn$
DECLARE
    r     record;
    m     text[];
    lo    text;
    hi    text;
BEGIN
    IF key_kind NOT IN ('timestamptz', 'uuidv7') THEN
        RAISE EXCEPTION 'partition key kind % is not known', key_kind;
    END IF;
    FOR r IN SELECT c.relname::text AS rel, pg_get_expr(c.relpartbound, c.oid) AS bound
             FROM pg_catalog.pg_inherits i JOIN pg_catalog.pg_class c ON c.oid = i.inhrelid
             WHERE i.inhparent = parent AND c.relispartition LOOP
        m := regexp_match(r.bound, '^FOR VALUES FROM \((.*)\) TO \((.*)\)$');
        IF m IS NULL THEN
            CONTINUE;
        END IF;
        lo := m[1];
        hi := m[2];
        name := r.rel;
        from_ts := CASE
            WHEN lo = 'MINVALUE' THEN '-infinity'::timestamptz
            WHEN key_kind = 'uuidv7' THEN deskdb.uuidv7_time(btrim(lo, '''')::uuid)
            ELSE btrim(lo, '''')::timestamptz END;
        to_ts := CASE
            WHEN hi = 'MAXVALUE' THEN 'infinity'::timestamptz
            WHEN key_kind = 'uuidv7' THEN deskdb.uuidv7_time(btrim(hi, '''')::uuid)
            ELSE btrim(hi, '''')::timestamptz END;
        RETURN NEXT;
    END LOOP;
END
$fn$;

-- Creates the partitions that are missing for [from_ts, to_ts) and returns
-- how many it created. A gap is filled with partitions of the given width
-- (UTC days, ISO weeks starting Monday, months, years); the first and last
-- one are clipped to existing neighbours rather than overlapping them. Safe
-- for concurrent callers: an advisory lock per parent serialises them, and a
-- caller that waited finds the partitions the other one made. A partition is
-- created standing alone and then attached, which needs only SHARE UPDATE
-- EXCLUSIVE on the parent, so writers of the parent are never blocked.
-- Refuses to go beyond max_parts partitions (setting storage.max_partitions).
CREATE FUNCTION deskdb.partition_ensure(parent regclass, key_kind text, width text, max_parts integer,
                                        from_ts timestamptz, to_ts timestamptz)
RETURNS integer
LANGUAGE plpgsql
SET search_path = pg_catalog, deskdb, pg_temp
SET TimeZone = 'UTC'
SET DateStyle = 'ISO, YMD'
AS $fn$
DECLARE
    step      interval;
    sch       text;
    rel       text;
    kind      "char";
    froms     timestamptz[];
    tos       timestamptz[];
    n         integer;
    cur       timestamptz;
    nxt       timestamptz;
    covered   timestamptz;
    neighbour timestamptz;
    pname     text;
    lo        text;
    hi        text;
    created   integer := 0;
BEGIN
    step := CASE width WHEN 'day' THEN interval '1 day' WHEN 'week' THEN interval '1 week'
                       WHEN 'month' THEN interval '1 month' WHEN 'year' THEN interval '1 year' END;
    IF step IS NULL THEN
        RAISE EXCEPTION 'partition width % is not one of day, week, month, year', width;
    END IF;
    IF from_ts IS NULL OR to_ts IS NULL OR NOT isfinite(from_ts) OR NOT isfinite(to_ts) THEN
        RAISE EXCEPTION 'a partition range needs two finite moments';
    END IF;
    IF to_ts <= from_ts THEN
        RETURN 0;
    END IF;
    SELECT n2.nspname, c.relname, c.relkind INTO sch, rel, kind
    FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n2 ON n2.oid = c.relnamespace WHERE c.oid = parent;
    IF kind IS DISTINCT FROM 'p' THEN
        RAISE EXCEPTION '% is not a partitioned table', parent;
    END IF;
    IF length(rel) > 53 THEN
        RAISE EXCEPTION 'the name of % leaves no room for the partition suffix', parent;
    END IF;
    -- One caller per parent at a time. The first key is fixed ('dpar').
    PERFORM pg_advisory_xact_lock(1685086578, parent::oid::integer);

    SELECT coalesce(array_agg(l.from_ts ORDER BY l.from_ts), '{}'), coalesce(array_agg(l.to_ts ORDER BY l.from_ts), '{}')
    INTO froms, tos FROM deskdb.partition_list(parent, key_kind) l;
    n := cardinality(froms);

    cur := date_trunc(width, from_ts);
    WHILE cur < to_ts LOOP
        SELECT max(x.t) INTO covered FROM unnest(froms, tos) AS x(f, t) WHERE x.f <= cur AND x.t > cur;
        IF covered IS NOT NULL THEN
            cur := covered;
            CONTINUE;
        END IF;
        nxt := date_trunc(width, cur) + step;
        SELECT min(x.f) INTO neighbour FROM unnest(froms, tos) AS x(f, t) WHERE x.f > cur;
        IF neighbour IS NOT NULL AND neighbour < nxt THEN
            nxt := neighbour;
        END IF;
        IF n >= max_parts THEN
            RAISE EXCEPTION USING ERRCODE = 'program_limit_exceeded',
                MESSAGE = format('%s.%s already has %s partitions, the most the setting storage.max_partitions allows; '
                                 'a %s partition from %s is needed. Raise storage.max_partitions or choose a wider partition width.',
                                 sch, rel, n, width, to_char(cur, 'YYYY-MM-DD')),
                HINT = 'storage.max_partitions';
        END IF;
        pname := rel || '_p' || to_char(cur, 'YYYYMMDD');
        IF key_kind = 'uuidv7' THEN
            lo := deskdb.uuidv7_floor(cur)::text;
            hi := deskdb.uuidv7_floor(nxt)::text;
        ELSE
            lo := cur::text;
            hi := nxt::text;
        END IF;
        EXECUTE format('CREATE TABLE %I.%I (LIKE %I.%I INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING STORAGE INCLUDING COMPRESSION)',
                       sch, pname, sch, rel);
        EXECUTE format('ALTER TABLE %I.%I ATTACH PARTITION %I.%I FOR VALUES FROM (%L) TO (%L)', sch, rel, sch, pname, lo, hi);
        froms := froms || cur;
        tos := tos || nxt;
        n := n + 1;
        created := created + 1;
        cur := nxt;
    END LOOP;
    RETURN created;
END
$fn$;

-- Drops the partitions that lie entirely before cutoff and returns them with
-- their row counts. Partitions with an open start (MINVALUE) are kept.
CREATE FUNCTION deskdb.partition_drop_before(parent regclass, key_kind text, cutoff timestamptz)
RETURNS TABLE (name text, from_ts timestamptz, to_ts timestamptz, rows bigint)
LANGUAGE plpgsql
SET search_path = pg_catalog, deskdb, pg_temp
SET TimeZone = 'UTC'
AS $fn$
DECLARE
    sch text;
    r   record;
    names  text[] := '{}';
    froms  timestamptz[] := '{}';
    tos    timestamptz[] := '{}';
    counts bigint[] := '{}';
    i      integer;
BEGIN
    IF cutoff IS NULL OR NOT isfinite(cutoff) THEN
        RAISE EXCEPTION 'a cutoff needs a finite moment';
    END IF;
    SELECT n2.nspname INTO sch FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n2 ON n2.oid = c.relnamespace
    WHERE c.oid = parent AND c.relkind = 'p';
    IF sch IS NULL THEN
        RAISE EXCEPTION '% is not a partitioned table', parent;
    END IF;
    PERFORM pg_advisory_xact_lock(1685086578, parent::oid::integer);
    -- Count first, then drop: DROP takes an exclusive lock on the parent until
    -- the transaction ends, so nothing slow may run after the first one. The
    -- list is kept in variables, never in a table a caller could prepare.
    FOR r IN SELECT l.name, l.from_ts, l.to_ts FROM deskdb.partition_list(parent, key_kind) l
             WHERE l.to_ts <= cutoff AND isfinite(l.from_ts) ORDER BY l.from_ts LOOP
        EXECUTE format('SELECT count(*) FROM %I.%I', sch, r.name) INTO rows;
        names := names || r.name;
        froms := froms || r.from_ts;
        tos := tos || r.to_ts;
        counts := counts || rows;
    END LOOP;
    FOR i IN 1 .. coalesce(array_length(names, 1), 0) LOOP
        EXECUTE format('DROP TABLE %I.%I', sch, names[i]);
        name := names[i];
        from_ts := froms[i];
        to_ts := tos[i];
        rows := counts[i];
        RETURN NEXT;
    END LOOP;
END
$fn$;

-- ------------------------------------------------- the record history

-- The old table steps aside; its indexes are not needed for the move and
-- their names go to the new parent.
ALTER TABLE deskdb.record_history ALTER COLUMN id DROP IDENTITY;
ALTER TABLE deskdb.record_history RENAME TO record_history_old;
ALTER TABLE deskdb.record_history_old RENAME CONSTRAINT record_history_pkey TO record_history_old_pkey;
DROP INDEX deskdb.record_history_record_idx;
DROP INDEX deskdb.record_history_created_idx;
DROP INDEX deskdb.record_history_change_idx;

-- A sequence default rather than an identity column: identity on partitioned
-- tables differs between PostgreSQL releases, a sequence works the same on
-- every one (a partition copies the default).
CREATE SEQUENCE deskdb.record_history_id_seq;

-- One row per write to one record (migration 0014; change_id and token_id
-- from 0061). The primary key includes the partition key, as PostgreSQL
-- requires; an id is still unique, the sequence sees to that.
CREATE TABLE deskdb.record_history (
    id           bigint NOT NULL DEFAULT nextval('deskdb.record_history_id_seq'),
    workspace_id uuid NOT NULL,
    table_id     uuid NOT NULL,
    record_id    uuid NOT NULL,
    action       text NOT NULL,
    source       text NOT NULL,
    actor_id     uuid,
    changes      jsonb NOT NULL DEFAULT '[]'::jsonb,
    created_at   timestamptz NOT NULL DEFAULT now(),
    change_id    uuid,
    token_id     uuid,
    CONSTRAINT record_history_action_check
        CHECK (action IN ('create', 'update', 'delete', 'restore', 'link', 'unlink', 'comment')),
    CONSTRAINT record_history_source_check
        CHECK (source IN ('web', 'api', 'import', 'automation', 'form', 'mcp')),
    PRIMARY KEY (created_at, id)
) PARTITION BY RANGE (created_at);

ALTER SEQUENCE deskdb.record_history_id_seq OWNED BY deskdb.record_history.id;

-- One record's history, newest first: what the record drawer pages through.
CREATE INDEX record_history_record_idx ON deskdb.record_history (table_id, record_id, id DESC);
-- The entries of one change, in the order they were written.
CREATE INDEX record_history_change_idx ON deskdb.record_history (change_id, id)
    WHERE change_id IS NOT NULL;
-- No index on created_at: retention drops whole partitions, and the one
-- partition the cutoff crosses is read through the primary key.

-- Monthly partitions from the oldest entry's month to three months ahead.
DO $$
DECLARE
    oldest timestamptz;
    newest timestamptz;
    made   integer;
    moved  bigint;
    r      record;
BEGIN
    SELECT min(created_at) INTO oldest FROM deskdb.record_history_old;
    oldest := least(coalesce(oldest, now()), now());
    SELECT greatest(coalesce(max(created_at), now()), now()) + interval '3 months' INTO newest FROM deskdb.record_history_old;
    made := deskdb.partition_ensure('deskdb.record_history'::regclass, 'timestamptz', 'month', 500,
                                    oldest, newest);
    RAISE NOTICE 'record history: % monthly partitions from % on', made, to_char(oldest AT TIME ZONE 'UTC', 'YYYY-MM');
    INSERT INTO deskdb.record_history
        (id, workspace_id, table_id, record_id, action, source, actor_id, changes, created_at, change_id, token_id)
    SELECT id, workspace_id, table_id, record_id, action, source, actor_id, changes, created_at, change_id, token_id
    FROM deskdb.record_history_old;
    GET DIAGNOSTICS moved = ROW_COUNT;
    FOR r IN SELECT l.name FROM deskdb.partition_list('deskdb.record_history'::regclass, 'timestamptz') l ORDER BY l.from_ts LOOP
        RAISE NOTICE 'record history: partition % ready', r.name;
    END LOOP;
    RAISE NOTICE 'record history: % entries moved', moved;
END
$$;

SELECT setval('deskdb.record_history_id_seq', coalesce(max(id), 1), max(id) IS NOT NULL) FROM deskdb.record_history;

DROP TABLE deskdb.record_history_old;

-- ------------------------------- what the runtime role may do with it

-- Creates the partitions of the record history that cover [from_ts, to_ts),
-- with the width of the setting history.partition_width (month unless set)
-- and at most storage.max_partitions (500 unless set) of them. It runs as its
-- owner, who owns the table: the runtime role calls it when a write finds no
-- partition for its month, the daily job keeps three months ready.
CREATE FUNCTION deskdb.history_partition_ensure(from_ts timestamptz, to_ts timestamptz)
RETURNS integer
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, deskdb, pg_temp
SET TimeZone = 'UTC'
AS $fn$
DECLARE
    width text;
    maxp  integer;
BEGIN
    IF from_ts IS NULL OR to_ts IS NULL OR NOT isfinite(from_ts) OR NOT isfinite(to_ts) THEN
        RAISE EXCEPTION 'a partition range needs two finite moments';
    END IF;
    IF to_ts <= from_ts THEN
        RETURN 0;
    END IF;
    IF to_ts - from_ts > interval '10 years' THEN
        RAISE EXCEPTION 'a record history range covers at most ten years';
    END IF;
    IF from_ts < '1970-01-01 00:00:00+00'::timestamptz OR to_ts > now() + interval '2 years' THEN
        RAISE EXCEPTION 'a record history range lies between 1970 and two years from now';
    END IF;
    SELECT s.value #>> '{}' INTO width FROM deskdb.instance_settings s WHERE s.key = 'history.partition_width';
    IF width IS NULL OR width NOT IN ('day', 'week', 'month', 'year') THEN
        width := 'month';
    END IF;
    SELECT CASE WHEN jsonb_typeof(s.value) = 'number' THEN (s.value #>> '{}')::numeric::integer END INTO maxp
    FROM deskdb.instance_settings s WHERE s.key = 'storage.max_partitions';
    IF maxp IS NULL OR maxp < 1 THEN
        maxp := 500;
    END IF;
    RETURN deskdb.partition_ensure('deskdb.record_history'::regclass, 'timestamptz', width, maxp, from_ts, to_ts);
END
$fn$;

-- Drops the partitions of the record history that lie entirely before cutoff
-- (which may not be in the future). The caller writes the audit event
-- history.partitions.dropped first, in the same transaction.
CREATE FUNCTION deskdb.history_partition_drop_before(cutoff timestamptz)
RETURNS TABLE (name text, from_ts timestamptz, to_ts timestamptz, rows bigint)
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, deskdb, pg_temp
SET TimeZone = 'UTC'
AS $fn$
BEGIN
    IF cutoff IS NULL OR NOT isfinite(cutoff) OR cutoff > now() THEN
        RAISE EXCEPTION 'the cutoff for dropping record history lies in the past';
    END IF;
    RETURN QUERY SELECT d.name, d.from_ts, d.to_ts, d.rows
                 FROM deskdb.partition_drop_before('deskdb.record_history'::regclass, 'timestamptz', cutoff) d;
END
$fn$;

REVOKE EXECUTE ON FUNCTION deskdb.history_partition_ensure(timestamptz, timestamptz),
                           deskdb.history_partition_drop_before(timestamptz) FROM PUBLIC;
DO $$
BEGIN
    IF to_regrole('deskdb_app') IS NOT NULL THEN
        GRANT EXECUTE ON FUNCTION deskdb.history_partition_ensure(timestamptz, timestamptz),
                                  deskdb.history_partition_drop_before(timestamptz) TO deskdb_app;
        GRANT SELECT, INSERT, UPDATE, DELETE ON deskdb.record_history TO deskdb_app;
        GRANT USAGE, SELECT ON SEQUENCE deskdb.record_history_id_seq TO deskdb_app;
    END IF;
END
$$;
