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
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/partition"
	"github.com/Delogon/deskdb/internal/tables"
)

// CreateOnEmptyTx builds the index of spec on a table created in tx, which
// holds no record yet, with a plain CREATE INDEX (valid on a partitioned
// parent; partitions attached later get it), and records it as ready. The
// caps do not apply: the caller asks for the indexes a new table needs.
func (s *Service) CreateOnEmptyTx(ctx context.Context, tx pgx.Tx, spec IndexSpec) (uuid.UUID, error) {
	p, err := s.plan(spec)
	if err != nil {
		return uuid.Nil, err
	}
	if err := db.ExecAsBases(ctx, tx, p.plain()); err != nil {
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
		id, t.BaseID, t.ID, t.SchemaName, p.fieldIDs, spec.Kind, p.name, p.definition(), reason, spec.By); err != nil {
		return uuid.Nil, fmt.Errorf("advisor: record index: %w", err)
	}
	if err := record(ctx, tx, audit.IndexManagedCreated, t.WorkspaceID, spec.By, "table", t.ID, map[string]any{
		"index": p.name, "kind": spec.Kind, "fieldIds": p.fieldIDs, "reason": reason, "bytes": 0, "by": byWho(spec.By),
	}); err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

// buildPartitioned builds an index of a time series, whose table is a
// partitioned parent, partition by partition.
func (s *Service) buildPartitioned(ctx context.Context, p jobs.Progress, x Index, t tables.Table) error {
	body, ok := x.bodyOn(sqlbuilder.Ident(x.schema, t.PhysicalName))
	if !ok {
		return fmt.Errorf("advisor: unexpected index definition")
	}
	spec := partition.Spec{Schema: x.schema, Table: t.PhysicalName, Key: "id", Kind: partition.KeyUUIDv7}
	p.Set(0, 1, "building")
	attach := func(stmt string) error {
		return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if err := db.LockBaseSchema(ctx, tx, x.BaseID); err != nil {
				return err
			}
			return s.tables.WhenFree(ctx, tx, x.BaseID, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, stmt)
				return err
			})
		})
	}
	if err := s.partitions.CreateIndex(ctx, spec, x.Name, body, attach); err != nil {
		return err
	}
	var size int64
	_ = s.pool.QueryRow(ctx, `SELECT coalesce(sum(pg_relation_size(i.indexrelid)), 0)::bigint
		FROM pg_partition_tree(to_regclass($1)) pt JOIN pg_index i ON i.indexrelid = pt.relid`,
		sqlbuilder.Ident(x.schema, x.Name)).Scan(&size)
	p.Set(1, 1, "done")
	return s.markReady(ctx, x, size)
}
