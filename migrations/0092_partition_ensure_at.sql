-- Partitions for chosen moments (M7 fix pass, C3).
--
-- deskdb.partition_ensure fills a whole range, so a batch with one stray old
-- reading and a current one created every partition in between. This variant
-- creates only the partitions that contain one of the given moments (one per
-- distinct partition start). It runs as the caller, like partition_ensure,
-- and returns how many partitions it created.
CREATE FUNCTION deskdb.partition_ensure_at(parent regclass, key_kind text, width text, max_parts integer,
                                           moments timestamptz[])
RETURNS integer
LANGUAGE plpgsql
SET search_path = pg_catalog, deskdb, pg_temp
SET TimeZone = 'UTC'
AS $fn$
DECLARE
    m       timestamptz;
    created integer := 0;
BEGIN
    IF moments IS NULL THEN
        RETURN 0;
    END IF;
    IF width NOT IN ('day', 'week', 'month', 'year') THEN
        RAISE EXCEPTION 'partition width % is not one of day, week, month, year', width;
    END IF;
    FOR m IN SELECT DISTINCT date_trunc(width, x) FROM unnest(moments) AS x WHERE x IS NOT NULL AND isfinite(x) ORDER BY 1 LOOP
        created := created + deskdb.partition_ensure(parent, key_kind, width, max_parts, m, m + interval '1 microsecond');
    END LOOP;
    RETURN created;
END
$fn$;
