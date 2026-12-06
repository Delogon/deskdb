package advisor

// M7-D07: managed indexes of partitioned tables (time series). PostgreSQL has
// no CREATE INDEX CONCURRENTLY on a partitioned parent: a new, empty time
// series gets its indexes inside the transaction that creates it, and a later
// build on a parent goes partition by partition (partition.Engine.CreateIndex).

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/partition"
)

const concurrentHead = "CREATE INDEX CONCURRENTLY IF NOT EXISTS "

// CreateOnEmptyTx builds the index of spec on a table created in tx, which
// holds no record yet, with a plain CREATE INDEX (valid on a partitioned
// parent; partitions attached later get it), and records it as ready. The
// caps do not apply: the caller asks for the indexes a new table needs.
func (s *Service) CreateOnEmptyTx(ctx context.Context, tx pgx.Tx, spec IndexSpec) (uuid.UUID, error) {
	p, err := s.plan(spec)
	if err != nil {
		return uuid.Nil, err
	}
	if !strings.HasPrefix(p.definition, concurrentHead) {
		return uuid.Nil, fmt.Errorf("advisor: unexpected index definition")
	}
	plain := "CREATE INDEX IF NOT EXISTS " + strings.TrimPrefix(p.definition, concurrentHead)
	if err := db.ExecAsBases(ctx, tx, plain); err != nil {
		return uuid.Nil, fmt.Errorf("advisor: create index: %w", err)
	}
	t := spec.Table
	id := kernel.NewID()
	reason := strings.TrimSpace(spec.Reason)
	if _, err := tx.Exec(ctx, `
		INSERT INTO deskdb.managed_indexes (id, base_id, table_id, schema_name, field_ids, kind, index_name, definition, reason,
			created_by, state, ready_at, last_used_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 'ready', now(), now())
		ON CONFLICT (table_id, index_name) DO NOTHING`,
		id, t.BaseID, t.ID, t.SchemaName, p.fieldIDs, spec.Kind, p.name, p.definition, reason, spec.By); err != nil {
		return uuid.Nil, fmt.Errorf("advisor: record index: %w", err)
	}
	if err := record(ctx, tx, audit.IndexManagedCreated, t.WorkspaceID, spec.By, "table", t.ID, map[string]any{
		"index": p.name, "kind": spec.Kind, "fieldIds": p.fieldIDs, "reason": reason, "bytes": 0, "by": byWho(spec.By),
	}); err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

// buildPartitioned builds an index of a partitioned parent partition by
// partition. It reports false when the table is not partitioned.
func (s *Service) buildPartitioned(ctx context.Context, p jobs.Progress, x Index) (bool, error) {
	var kind string
	err := s.pool.QueryRow(ctx, `SELECT c.relkind::text FROM pg_class c
		JOIN deskdb.tables t ON t.id = $1 JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $2 AND c.relname = t.physical_name`, x.TableID, x.schema).Scan(&kind)
	if err != nil || kind != "p" {
		return false, nil
	}
	if !strings.HasPrefix(x.definition, concurrentHead) {
		return true, fmt.Errorf("advisor: unexpected index definition")
	}
	rest := strings.TrimPrefix(x.definition, concurrentHead+x.Name+" ON ")
	var physical string
	if err := s.pool.QueryRow(ctx, `SELECT physical_name FROM deskdb.tables WHERE id = $1`, x.TableID).Scan(&physical); err != nil {
		return true, err
	}
	table := pgx.Identifier{x.schema, physical}.Sanitize()
	if !strings.HasPrefix(rest, table) {
		return true, fmt.Errorf("advisor: unexpected index definition")
	}
	rest = strings.TrimSpace(strings.TrimPrefix(rest, table))
	spec := partition.Spec{Schema: x.schema, Table: physical, Key: "id", Kind: partition.KeyUUIDv7}
	p.Set(0, 1, "building")
	if err := partition.New(s.pool, s.settings).CreateIndex(ctx, spec, x.Name, rest); err != nil {
		return true, err
	}
	var size int64
	_ = s.pool.QueryRow(ctx, `SELECT coalesce(sum(pg_relation_size(i.indexrelid)), 0)::bigint
		FROM pg_partition_tree(to_regclass($1)) pt JOIN pg_index i ON i.indexrelid = pt.relid`,
		pgx.Identifier{x.schema, x.Name}.Sanitize()).Scan(&size)
	p.Set(1, 1, "done")
	return true, s.markReady(ctx, x, size)
}
