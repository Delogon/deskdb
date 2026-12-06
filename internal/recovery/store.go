package recovery

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/pqsign"
	"github.com/Delogon/deskdb/internal/secrets"
)

// sealContext binds a sealed recovery key to its purpose.
const sealContext = "deskdb.recovery_key"

// ErrBadCode is returned when the typed check code is not the kit's.
var ErrBadCode = errors.New("recovery: the check code does not match the kit")

// DB is a pool or a transaction.
type DB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Ensure returns the current recovery key, creating it (and the kit record)
// on the first call. Concurrent callers end up with the same key.
func Ensure(ctx context.Context, db DB, k *secrets.Keyring) (*Key, error) {
	if k == nil {
		return nil, secrets.ErrNoKey
	}
	cur, err := Current(ctx, db, k)
	if err == nil {
		if err := ensureKit(ctx, db, cur.ID()); err != nil {
			return nil, err
		}
		return cur, nil
	}
	if !errors.Is(err, ErrNoKey) {
		return nil, err
	}
	fresh, err := GenerateKey()
	if err != nil {
		return nil, err
	}
	sealed, err := k.Seal([]byte(fresh.String()), sealContext)
	if err != nil {
		return nil, err
	}
	// The partial unique index lets one concurrent insert win.
	if _, err := db.Exec(ctx, `INSERT INTO deskdb.recovery_keys (id, sealed_key) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
		fresh.ID(), sealed); err != nil {
		return nil, fmt.Errorf("recovery: store the key: %w", err)
	}
	cur, err = Current(ctx, db, k)
	if err != nil {
		return nil, err
	}
	if err := ensureKit(ctx, db, cur.ID()); err != nil {
		return nil, err
	}
	return cur, nil
}

func ensureKit(ctx context.Context, db DB, keyID string) error {
	if _, err := db.Exec(ctx, `INSERT INTO deskdb.recovery_kit (key_id) VALUES ($1) ON CONFLICT DO NOTHING`, keyID); err != nil {
		return fmt.Errorf("recovery: record the kit: %w", err)
	}
	return nil
}

// Current returns the current recovery key, or ErrNoKey.
func Current(ctx context.Context, db DB, k *secrets.Keyring) (*Key, error) {
	keys, err := load(ctx, db, k, `state = 'current'`)
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, ErrNoKey
	}
	return keys[0], nil
}

// All returns the current key first, then the retired ones, newest first.
func All(ctx context.Context, db DB, k *secrets.Keyring) ([]*Key, error) {
	return load(ctx, db, k, `true`)
}

func load(ctx context.Context, db DB, k *secrets.Keyring, where string) ([]*Key, error) {
	if k == nil {
		return nil, secrets.ErrNoKey
	}
	rows, err := db.Query(ctx, `SELECT id, sealed_key FROM deskdb.recovery_keys WHERE `+where+
		` ORDER BY (state = 'current') DESC, created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("recovery: read keys: %w", err)
	}
	defer rows.Close()
	var out []*Key
	for rows.Next() {
		var id string
		var sealed []byte
		if err := rows.Scan(&id, &sealed); err != nil {
			return nil, fmt.Errorf("recovery: read keys: %w", err)
		}
		plain, err := k.Open(sealed, sealContext)
		if err != nil {
			return nil, fmt.Errorf("recovery: open the stored key %s: %w", id, err)
		}
		key, err := ParseKey(string(plain))
		if err != nil || key.ID() != id {
			return nil, fmt.Errorf("recovery: the stored key %s is damaged", id)
		}
		out = append(out, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("recovery: read keys: %w", err)
	}
	return out, nil
}

// Rotate makes a new current recovery key. The old key is retired, not
// deleted: this instance keeps it sealed so it can still restore older
// archives. The kit becomes unconfirmed. actor is the administrator, or the
// zero UUID for the command line.
func Rotate(ctx context.Context, db DB, k *secrets.Keyring, actor uuid.UUID) (*Key, error) {
	if k == nil {
		return nil, secrets.ErrNoKey
	}
	if _, err := Ensure(ctx, db, k); err != nil {
		return nil, err
	}
	fresh, err := GenerateKey()
	if err != nil {
		return nil, err
	}
	sealed, err := k.Seal([]byte(fresh.String()), sealContext)
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('deskdb.recovery_rotate'))`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.recovery_keys SET state = 'retired', retired_at = now() WHERE state = 'current'`); err != nil {
			return fmt.Errorf("retire the key: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO deskdb.recovery_keys (id, sealed_key) VALUES ($1, $2)`, fresh.ID(), sealed); err != nil {
			return fmt.Errorf("store the key: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.recovery_kit SET key_id = $1, created_at = now(),
				check_code_hash = NULL, confirmed_by = NULL, confirmed_at = NULL`, fresh.ID()); err != nil {
			return fmt.Errorf("reset the kit: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: actorID(actor), Action: audit.RecoveryKeyRotate, ObjectType: "recovery_kit", ObjectID: fresh.ID(),
			Details: map[string]any{"keyId": fresh.ID(), "via": via(actor)},
		})
	})
	if err != nil {
		return nil, fmt.Errorf("recovery: rotate: %w", err)
	}
	return fresh, nil
}

func actorID(actor uuid.UUID) *uuid.UUID {
	if actor == uuid.Nil {
		return nil
	}
	return &actor
}

func via(actor uuid.UUID) string {
	if actor == uuid.Nil {
		return "cli"
	}
	return "admin"
}

// State is what the database knows about the kit; it holds no key material.
type State struct {
	KeyID       string
	Created     time.Time
	Confirmed   bool
	ConfirmedAt *time.Time
	ConfirmedBy *uuid.UUID
}

// Status reads the kit's state, or ErrNoKey when there is no kit yet.
func Status(ctx context.Context, db DB) (State, error) {
	var s State
	err := db.QueryRow(ctx, `SELECT key_id, created_at, confirmed_at, confirmed_by FROM deskdb.recovery_kit`).
		Scan(&s.KeyID, &s.Created, &s.ConfirmedAt, &s.ConfirmedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return State{}, ErrNoKey
	}
	if err != nil {
		return State{}, fmt.Errorf("recovery: read the kit: %w", err)
	}
	s.Confirmed = s.ConfirmedAt != nil
	return s, nil
}

// Build assembles the kit of the current recovery key. It is key material.
func Build(ctx context.Context, db DB, k *secrets.Keyring, instance string) (Kit, error) {
	rk, err := Ensure(ctx, db, k)
	if err != nil {
		return Kit{}, err
	}
	st, err := Status(ctx, db)
	if err != nil {
		return Kit{}, err
	}
	secret := k.KeyText()
	kit := Kit{Instance: instance, Created: st.Created, SecretKey: secret, RecoveryKey: rk, CheckCode: CheckCode(secret, rk)}
	// M5-S15: the public half of the signing key goes into the kit.
	signing := pqsign.NewStore(db, k)
	if err := signing.Ensure(ctx); err != nil {
		return Kit{}, fmt.Errorf("recovery: the signing key: %w", err)
	}
	pub, err := signing.Public(ctx)
	if err != nil {
		return Kit{}, err
	}
	kit.SigningKey, kit.SigningKeyID = pub.Text(), pub.ID()
	return kit, nil
}

// RecordShown audits that the kit was shown. via is "admin" or "cli".
func RecordShown(ctx context.Context, db DB, actor *uuid.UUID, via string) error {
	st, err := Status(ctx, db)
	if err != nil {
		return err
	}
	return audit.Record(ctx, db, audit.Entry{
		ActorID: actor, Action: audit.RecoveryKitShow, ObjectType: "recovery_kit", ObjectID: st.KeyID,
		Details: map[string]any{"keyId": st.KeyID, "via": via},
	})
}

// Confirm records that the administrator saved the kit: code must be the
// kit's check code. Confirming twice is not an error.
func Confirm(ctx context.Context, db DB, k *secrets.Keyring, instance string, actor uuid.UUID, code string) error {
	kit, err := Build(ctx, db, k, instance)
	if err != nil {
		return err
	}
	if !CodesEqual(code, kit.CheckCode) {
		return ErrBadCode
	}
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE deskdb.recovery_kit SET check_code_hash = $1, confirmed_by = $2, confirmed_at = now()
			WHERE confirmed_at IS NULL AND key_id = $3`, codeHash(kit.CheckCode), actor, kit.RecoveryKey.ID())
		if err != nil {
			return fmt.Errorf("recovery: confirm the kit: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &actor, Action: audit.RecoveryKitConfirm, ObjectType: "recovery_kit", ObjectID: kit.RecoveryKey.ID(),
			Details: map[string]any{"keyId": kit.RecoveryKey.ID()},
		})
	})
}
