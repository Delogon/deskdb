package db

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// ApplyTx runs every pending migration inside the caller's transaction and
// returns the versions it applied. A restore uses it so that the schema and
// the data of an archive arrive together or not at all. It takes the same
// lock as Apply, scoped to the transaction.
func (m *Migrations) ApplyTx(ctx context.Context, tx pgx.Tx) ([]int64, error) {
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", migrationLockKey); err != nil {
		return nil, fmt.Errorf("lock migrations: %w", err)
	}
	if _, err := tx.Exec(ctx, bootstrapSQL); err != nil {
		return nil, fmt.Errorf("prepare migrations table: %w", err)
	}
	done, err := applied(ctx, tx)
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, mig := range m.list {
		if rec, ok := done[mig.Version]; ok {
			if rec.Checksum != mig.Checksum {
				return out, fmt.Errorf("migration %d (%s) was changed after it was applied", mig.Version, mig.Name)
			}
			continue
		}
		if _, err := tx.Exec(ctx, "SET LOCAL search_path = deskdb"); err != nil {
			return out, fmt.Errorf("migration %d: %w", mig.Version, err)
		}
		if _, err := tx.Exec(ctx, m.sql[mig.Version]); err != nil {
			return out, fmt.Errorf("migration %d (%s): %w", mig.Version, mig.Name, err)
		}
		if _, err := tx.Exec(ctx,
			"INSERT INTO deskdb.schema_migrations (version, name, checksum) VALUES ($1, $2, $3)",
			mig.Version, mig.Name, mig.Checksum); err != nil {
			return out, fmt.Errorf("migration %d: record: %w", mig.Version, err)
		}
		out = append(out, mig.Version)
	}
	if _, err := tx.Exec(ctx, "SET LOCAL search_path TO DEFAULT"); err != nil {
		return out, err
	}
	// M5-S09: the grants follow the schema, however it got here.
	if err := SyncRoles(ctx, tx); err != nil {
		return out, err
	}
	return out, nil
}
