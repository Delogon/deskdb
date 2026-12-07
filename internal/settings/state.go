package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Delogon/deskdb/internal/db"
)

// Machine state is JSON a module keeps between runs, such as the outcome of
// the scorecard's last test message or the last attempt to create an
// extension. It lives in deskdb.instance_settings under keys that no Def
// declares, so Get and All never show it and Update never accepts it. Use a
// key prefixed with the module's name and ".state.".

// execer writes; a pool, a connection and a transaction satisfy it.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// ReadState reads the state stored under key into dst. It reports false when
// nothing is stored, or when what is stored does not decode into dst: state
// that cannot be read counts as none.
func ReadState(ctx context.Context, q db.Querier, key string, dst any) (bool, error) {
	var raw []byte
	err := q.QueryRow(ctx, `SELECT value FROM deskdb.instance_settings WHERE key = $1`, key).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("settings: read %s: %w", key, err)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return false, nil
	}
	return true, nil
}

// WriteState stores v as JSON under key, replacing what was there.
func WriteState(ctx context.Context, x execer, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("settings: encode %s: %w", key, err)
	}
	if _, err := x.Exec(ctx, `
		INSERT INTO deskdb.instance_settings (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = $2, updated_at = now()`, key, raw); err != nil {
		return fmt.Errorf("settings: write %s: %w", key, err)
	}
	return nil
}

// ChangedAt is when the stored value of a setting was last changed. ok is
// false when no value is stored: the setting has its default, or only the
// environment sets it.
func (s *Store) ChangedAt(ctx context.Context, key string) (at time.Time, ok bool, err error) {
	err = s.pool.QueryRow(ctx, `SELECT updated_at FROM deskdb.instance_settings WHERE key = $1`, key).Scan(&at)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("settings: read when %s changed: %w", key, err)
	}
	return at, true, nil
}
