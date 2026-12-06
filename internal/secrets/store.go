package secrets

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Delogon/deskdb/internal/audit"
)

// checkContext and checkValue make the check value that deskdb.secret_keys
// keeps for each key version. Opening it proves the configured key is the one
// that sealed the stored data.
const (
	checkContext = "deskdb.secret_keys"
	checkValue   = "deskdb secret key check"
)

// DB is the part of a pool or transaction that Verify needs.
type DB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Verify compares the keyring with the key versions that have sealed data in
// the database, and records the current version when it is new. The server
// calls it at start and refuses to run when it fails, so a missing or wrong
// key is reported once, clearly, instead of on every read of a secret.
//
// A version is recorded the first time the server starts with that key,
// before anything can be sealed under it, so a recorded version stands for
// data that may exist.
func Verify(ctx context.Context, db DB, k *Keyring) error {
	stored, err := storedChecks(ctx, db)
	if err != nil {
		return err
	}
	versions := make([]uint32, 0, len(stored))
	for v := range stored {
		versions = append(versions, v)
	}
	slices.Sort(versions)

	if k == nil {
		if len(versions) > 0 {
			return fmt.Errorf("the database holds encrypted secrets (key version %d) but no key is configured: "+
				"set DESKDB_SECRET_KEY or DESKDB_SECRET_KEY_FILE to the key this server used before", versions[len(versions)-1])
		}
		return nil
	}

	for _, v := range versions {
		if err := k.checkVersion(v, stored[v]); err != nil {
			return err
		}
	}
	if _, ok := stored[k.current]; ok {
		return nil
	}

	sealed, err := k.Seal([]byte(checkValue), checkContext)
	if err != nil {
		return err
	}
	tag, err := db.Exec(ctx, `
		INSERT INTO deskdb.secret_keys (version, check_value) VALUES ($1, $2)
		ON CONFLICT (version) DO NOTHING`, int64(k.current), sealed)
	if err != nil {
		return fmt.Errorf("record the secret key: %w", err)
	}
	if tag.RowsAffected() == 1 {
		// The event names the key version only, never the key.
		if err := audit.Record(ctx, db, audit.Entry{
			Action: audit.SecretKeyAdd, ObjectType: "secret_key", ObjectID: fmt.Sprint(k.current),
			Details: map[string]any{"version": k.current},
		}); err != nil {
			return err
		}
	}
	// Another server may have recorded the same version with a different key
	// at the same moment; read back what won.
	stored, err = storedChecks(ctx, db)
	if err != nil {
		return err
	}
	return k.checkVersion(k.current, stored[k.current])
}

// afterRestore names the remedy after a restore from another machine, where
// the first start made a new automatic key.
const afterRestore = " (after restoring another instance's backup: the \"Secret key:\" line of its recovery kit, in DESKDB_SECRET_KEY or in secret.key in DESKDB_DATA_DIR)"

func (k *Keyring) checkVersion(v uint32, check []byte) error {
	if !k.Has(v) {
		return fmt.Errorf("the database holds secrets encrypted with key version %d, which is not configured: "+
			"DESKDB_SECRET_KEY must be the key this server used before"+afterRestore, v)
	}
	plain, err := k.Open(check, checkContext)
	if errors.Is(err, ErrInvalid) || (err == nil && string(plain) != checkValue) {
		return fmt.Errorf("the configured secret key (version %d) is not the key that encrypted the stored secrets: "+
			"set DESKDB_SECRET_KEY to the key this server used before"+afterRestore, v)
	}
	return err
}

func storedChecks(ctx context.Context, db DB) (map[uint32][]byte, error) {
	rows, err := db.Query(ctx, `SELECT version, check_value FROM deskdb.secret_keys`)
	if err != nil {
		return nil, fmt.Errorf("read the secret key versions: %w", err)
	}
	out := map[uint32][]byte{}
	for rows.Next() {
		var v int64
		var check []byte
		if err := rows.Scan(&v, &check); err != nil {
			rows.Close()
			return nil, fmt.Errorf("read the secret key versions: %w", err)
		}
		out[uint32(v)] = check
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the secret key versions: %w", err)
	}
	return out, nil
}
