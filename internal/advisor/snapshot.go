package advisor

import (
	"context"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
)

// The size classes of the fallback snapshot, used until the table health
// service gives the advisor its own snapshots (it knows storage.large_rows).
const (
	fallbackMediumRows = 50_000
	fallbackLargeRows  = 1_000_000
)

// CatalogueSnapshot reads what a source needs about one table from
// PostgreSQL's catalogue: sizes, the planner's row estimate and column
// statistics. It never reads a value (no most common values, no histograms).
func (s *Service) CatalogueSnapshot(ctx context.Context, t tables.Table) (tablehealth.Snapshot, error) {
	snap := tablehealth.Snapshot{Table: t}
	err := s.pool.QueryRow(ctx, `
		SELECT greatest(c.reltuples, 0)::bigint, pg_table_size(c.oid), pg_indexes_size(c.oid),
		       coalesce(pg_total_relation_size(nullif(c.reltoastrelid, 0)), 0)
		FROM pg_class c WHERE c.oid = to_regclass($1)`, qualified(t)).
		Scan(&snap.Rows, &snap.Bytes, &snap.IndexBytes, &snap.ToastBytes)
	if err != nil {
		return snap, err
	}
	switch {
	case snap.Rows >= fallbackLargeRows:
		snap.Class = tablehealth.Large
	case snap.Rows >= fallbackMediumRows:
		snap.Class = tablehealth.Medium
	}
	byColumn := map[string]uuid.UUID{}
	for _, f := range t.Fields {
		byColumn[f.PhysicalName] = f.ID
	}
	rows, err := s.pool.Query(ctx, `
		SELECT attname, null_frac, n_distinct, avg_width, coalesce(correlation, 0)
		FROM pg_stats WHERE schemaname = $1 AND tablename = $2`, t.SchemaName, t.PhysicalName)
	if err != nil {
		return snap, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			name string
			cs   tablehealth.ColumnStats
			nf   float32
			nd   float32
			corr float32
		)
		if err := rows.Scan(&name, &nf, &nd, &cs.AvgWidth, &corr); err != nil {
			return snap, err
		}
		id, ok := byColumn[name]
		if !ok {
			continue
		}
		cs.FieldID, cs.NullFrac, cs.Distinct, cs.Correlation = id, float64(nf), float64(nd), float64(corr)
		snap.Columns = append(snap.Columns, cs)
	}
	return snap, rows.Err()
}
