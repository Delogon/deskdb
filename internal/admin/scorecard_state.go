package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/settings"
)

// The settings an administrator changes from the scorecard.
const (
	// KeySecretKeyConfirmed records that an admin confirmed the secret key is
	// backed up somewhere outside the server.
	KeySecretKeyConfirmed = "scorecard.secret_key_backed_up"
	// KeyUpdateCheck turns the check for a newer release on. Off by default:
	// the server makes no network call of its own to find out.
	KeyUpdateCheck = "scorecard.update_check"
)

// DefineScorecard declares the scorecard's settings.
func DefineScorecard(s *settings.Store) {
	s.Define(settings.Def{
		Key: KeySecretKeyConfirmed, Kind: settings.KindBool, Default: false,
		Description: "An administrator confirmed that the secret key is stored safely outside the server.",
	})
	s.Define(settings.Def{
		Key: KeyUpdateCheck, Kind: settings.KindBool, Default: false,
		Description: "Look up the latest release on GitHub once a day. Off by default: DeskDB sends no telemetry.",
	})
}

// Machine state of the scorecard lives in deskdb.instance_settings under keys
// no Def declares, so the settings store ignores them and no table is needed.
const (
	stateEmailTest = "scorecard.state.email_test"
	stateUpdate    = "scorecard.state.update"
	stateAlerts    = "scorecard.state.alerts"
)

// emailTestState is the last test message and what came of it.
type emailTestState struct {
	OK    bool      `json:"ok"`
	At    time.Time `json:"at"`
	Host  string    `json:"host"`
	Error string    `json:"error,omitempty"`
}

// updateState is what the last update check found.
type updateState struct {
	Latest    string    `json:"latest"`
	CheckedAt time.Time `json:"checkedAt"`
	Error     string    `json:"error,omitempty"`
}

// alertState remembers, per check, its last status and when admins were last
// told, so that nobody hears about the same check more than once a day.
type alertState map[string]alertEntry

type alertEntry struct {
	Status     Status    `json:"status"`
	NotifiedAt time.Time `json:"notifiedAt,omitzero"`
}

type queryer interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func readState(ctx context.Context, db queryer, key string, dst any) (bool, error) {
	var raw []byte
	err := db.QueryRow(ctx, `SELECT value FROM deskdb.instance_settings WHERE key = $1`, key).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("admin: read %s: %w", key, err)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return false, nil // unreadable state counts as none
	}
	return true, nil
}

func writeState(ctx context.Context, pool *pgxpool.Pool, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("admin: encode %s: %w", key, err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO deskdb.instance_settings (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = $2, updated_at = now()`, key, raw); err != nil {
		return fmt.Errorf("admin: write %s: %w", key, err)
	}
	return nil
}
