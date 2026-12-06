package tablehealth

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/db"
)

// This file reads PostgreSQL's catalogue statistics of the user tables. It is
// the only place of the package that touches a base schema, and what it reads
// is counts, sizes, timestamps and the planner's per-column numbers
// (null_frac, n_distinct, avg_width, correlation). It never reads
// most_common_vals, most_common_freqs, most_common_elem_freqs or
// histogram_bounds, which hold cell values (TestCatalogueQueriesReadNoValues).
//
// One query answers for every table of every base (or of one base, or one
// table): a table that PostgreSQL partitions (D03) is the sum of its
// partitions, found through pg_inherits.

// tableStat is what the catalogue says about one DeskDB table.
type tableStat struct {
	TableID uuid.UUID
	// Rows is the estimate of live rows. Dead is the estimate of dead rows.
	Rows, Dead int64
	// Bytes is the heap, IndexBytes the indexes, ToastBytes the out-of-line
	// storage including its index. Together they are what the table takes.
	Bytes, IndexBytes, ToastBytes int64
	// Inserts, Updates and Deletes are PostgreSQL's running totals.
	Inserts, Updates, Deletes int64
	// ModSinceAnalyze is the rows changed since the last analyze.
	ModSinceAnalyze int64
	// The latest of manual and automatic runs; nil when never.
	LastVacuum, LastAnalyze *time.Time
	// LastAutovacuum is the latest automatic vacuum; nil when never.
	LastAutovacuum *time.Time
	// Partitions is how many leaf relations the table has; 1 for an ordinary table.
	Partitions int
}

// Total is what the table takes on disk.
func (t tableStat) Total() int64 { return t.Bytes + t.IndexBytes + t.ToastBytes }

// DeadRatio is the share of dead rows among live and dead, 0 to 1.
func (t tableStat) DeadRatio() float64 {
	if t.Rows+t.Dead <= 0 {
		return 0
	}
	return float64(t.Dead) / float64(t.Rows+t.Dead)
}

// catalogueSQL is the statistics query. $1 is a base id and $2 a table id;
// either may be null.
//
// The row estimate is the live-tuple count PostgreSQL keeps (n_live_tup),
// else the planner's reltuples; a partitioned parent has none of its own.
const catalogueSQL = `
WITH RECURSIVE tbl AS (
	SELECT t.id AS table_id, c.oid AS relid
	FROM deskdb.tables t
	JOIN deskdb.bases b ON b.id = t.base_id
	JOIN pg_namespace n ON n.nspname = b.schema_name
	JOIN pg_class c ON c.relnamespace = n.oid AND c.relname = t.physical_name
	WHERE t.deleted_at IS NULL AND b.deleted_at IS NULL
	  AND ($1::uuid IS NULL OR t.base_id = $1)
	  AND ($2::uuid IS NULL OR t.id = $2)
), rels AS (
	SELECT table_id, relid FROM tbl
	UNION ALL
	SELECT r.table_id, i.inhrelid FROM rels r JOIN pg_inherits i ON i.inhparent = r.relid
)
SELECT r.table_id,
       coalesce(sum(CASE WHEN s.n_live_tup > 0 THEN s.n_live_tup WHEN c.reltuples > 0 THEN c.reltuples::bigint ELSE 0 END), 0)::bigint,
       coalesce(sum(s.n_dead_tup), 0)::bigint,
       coalesce(sum(pg_relation_size(c.oid)), 0)::bigint,
       coalesce(sum(pg_indexes_size(c.oid)), 0)::bigint,
       coalesce(sum(CASE WHEN c.reltoastrelid <> 0 THEN pg_total_relation_size(c.reltoastrelid) ELSE 0 END), 0)::bigint,
       coalesce(sum(s.n_tup_ins), 0)::bigint,
       coalesce(sum(s.n_tup_upd), 0)::bigint,
       coalesce(sum(s.n_tup_del), 0)::bigint,
       coalesce(sum(s.n_mod_since_analyze), 0)::bigint,
       max(greatest(s.last_vacuum, s.last_autovacuum)),
       max(greatest(s.last_analyze, s.last_autoanalyze)),
       max(s.last_autovacuum),
       count(*)::int
FROM rels r
JOIN pg_class c ON c.oid = r.relid AND c.relkind IN ('r', 'm', 'f')
LEFT JOIN pg_stat_user_tables s ON s.relid = c.oid
GROUP BY r.table_id`

// readStats reads the statistics of the tables selected by base and table
// (nil selects all).
func readStats(ctx context.Context, q db.Querier, base, table *uuid.UUID) (map[uuid.UUID]tableStat, error) {
	rows, err := q.Query(ctx, catalogueSQL, base, table)
	if err != nil {
		return nil, fmt.Errorf("tablehealth: read catalogue statistics: %w", err)
	}
	defer rows.Close()
	out := map[uuid.UUID]tableStat{}
	for rows.Next() {
		var t tableStat
		if err := rows.Scan(&t.TableID, &t.Rows, &t.Dead, &t.Bytes, &t.IndexBytes, &t.ToastBytes,
			&t.Inserts, &t.Updates, &t.Deletes, &t.ModSinceAnalyze,
			&t.LastVacuum, &t.LastAnalyze, &t.LastAutovacuum, &t.Partitions); err != nil {
			return nil, fmt.Errorf("tablehealth: read catalogue statistics: %w", err)
		}
		out[t.TableID] = t
	}
	return out, rows.Err()
}

// columnSQL reads the planner's statistics of the columns of the selected
// tables. Only numbers: null_frac, n_distinct, avg_width, correlation. A
// partitioned parent has its statistics under inherited = true; they win over
// the rows of an ordinary table.
const columnSQL = `
SELECT DISTINCT ON (t.id, f.id)
       t.id, f.id, s.null_frac::float8, s.n_distinct::float8, s.avg_width, coalesce(s.correlation, 0)::float8
FROM deskdb.tables t
JOIN deskdb.bases b ON b.id = t.base_id
JOIN deskdb.fields f ON f.table_id = t.id AND f.deleted_at IS NULL AND f.physical_name <> ''
JOIN pg_stats s ON s.schemaname = b.schema_name AND s.tablename = t.physical_name AND s.attname = f.physical_name
WHERE t.deleted_at IS NULL AND b.deleted_at IS NULL
  AND ($1::uuid IS NULL OR t.base_id = $1)
  AND ($2::uuid IS NULL OR t.id = $2)
ORDER BY t.id, f.id, s.inherited DESC`

// readColumns reads the column statistics, grouped by table.
func readColumns(ctx context.Context, q db.Querier, base, table *uuid.UUID) (map[uuid.UUID][]ColumnStats, error) {
	rows, err := q.Query(ctx, columnSQL, base, table)
	if err != nil {
		return nil, fmt.Errorf("tablehealth: read column statistics: %w", err)
	}
	defer rows.Close()
	out := map[uuid.UUID][]ColumnStats{}
	for rows.Next() {
		var tableID uuid.UUID
		var c ColumnStats
		if err := rows.Scan(&tableID, &c.FieldID, &c.NullFrac, &c.Distinct, &c.AvgWidth, &c.Correlation); err != nil {
			return nil, fmt.Errorf("tablehealth: read column statistics: %w", err)
		}
		out[tableID] = append(out[tableID], c)
	}
	return out, rows.Err()
}

// history is what the daily samples say about one table.
type history struct {
	// First is the first sample ever kept; Window is the oldest within the
	// growth window. Zero SampledAt means none.
	First, Window sample
}

// sample is one row of deskdb.table_stats.
type sample struct {
	SampledAt                 time.Time
	Rows, Total               int64
	Inserts, Updates, Deletes int64
}

func (s sample) ok() bool { return !s.SampledAt.IsZero() }

// growthWindow is how far back growth is measured.
const growthWindow = 30 * 24 * time.Hour

// readHistory reads the first sample and the oldest sample within the growth
// window of the selected tables (nil: all).
func readHistory(ctx context.Context, q db.Querier, ids []uuid.UUID, now time.Time) (map[uuid.UUID]history, error) {
	const cols = `table_id, sampled_at, rows, bytes + index_bytes + toast_bytes, inserts, updates, deletes`
	out := map[uuid.UUID]history{}
	read := func(sql string, args []any, set func(*history, sample)) error {
		rows, err := q.Query(ctx, sql, args...)
		if err != nil {
			return fmt.Errorf("tablehealth: read samples: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var s sample
			if err := rows.Scan(&id, &s.SampledAt, &s.Rows, &s.Total, &s.Inserts, &s.Updates, &s.Deletes); err != nil {
				return fmt.Errorf("tablehealth: read samples: %w", err)
			}
			h := out[id]
			set(&h, s)
			out[id] = h
		}
		return rows.Err()
	}
	if err := read(`SELECT DISTINCT ON (table_id) `+cols+` FROM deskdb.table_stats
		WHERE ($1::uuid[] IS NULL OR table_id = ANY($1)) ORDER BY table_id, day`,
		[]any{ids}, func(h *history, s sample) { h.First = s }); err != nil {
		return nil, err
	}
	if err := read(`SELECT DISTINCT ON (table_id) `+cols+` FROM deskdb.table_stats
		WHERE ($1::uuid[] IS NULL OR table_id = ANY($1)) AND sampled_at >= $2 ORDER BY table_id, day`,
		[]any{ids, now.Add(-growthWindow)}, func(h *history, s sample) { h.Window = s }); err != nil {
		return nil, err
	}
	return out, nil
}
