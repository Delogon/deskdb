package db

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The base schema lock is a transaction advisory lock per base. A schema
// change takes it exclusively before it locks any table of the base, so
// schema changes of one base run one at a time. A backup takes it shared
// before it locks the tables it dumps.
//
// The backup's share matters because the backup holds its table locks while
// pg_dump, a second session, asks for the same locks. A schema change that
// asked for its ACCESS EXCLUSIVE lock in between would wait for the backup,
// and pg_dump would queue behind it: a wait in a circle that PostgreSQL does
// not see, since the backup waits for pg_dump in the application. Held
// shared, the lock makes the schema change wait before it asks for any table
// lock.

func baseSchemaLockKey(baseID uuid.UUID) string { return "base:" + baseID.String() }

// LockBaseSchema takes the schema lock of a base exclusively, for the rest of
// the transaction.
func LockBaseSchema(ctx context.Context, tx pgx.Tx, baseID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, baseSchemaLockKey(baseID)); err != nil {
		return fmt.Errorf("db: lock the schema of base %s: %w", baseID, err)
	}
	return nil
}

// ShareBaseSchemas takes the schema locks of the bases shared, for the rest
// of the transaction, in a fixed order. The wait is bounded by the
// transaction's lock_timeout.
func ShareBaseSchemas(ctx context.Context, tx pgx.Tx, baseIDs []uuid.UUID) error {
	keys := make([]string, len(baseIDs))
	for i, id := range baseIDs {
		keys[i] = baseSchemaLockKey(id)
	}
	slices.Sort(keys)
	for _, k := range slices.Compact(keys) {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(hashtextextended($1, 0))`, k); err != nil {
			return err
		}
	}
	return nil
}
