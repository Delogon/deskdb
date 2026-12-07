package workspaces

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
)

// DefaultTimeZone is the zone of a workspace that has not set one. A bucket
// that names no time zone uses the workspace's zone.
const DefaultTimeZone = "UTC"

// Zone is the time zone the workspace's days begin and end in. A workspace
// that cannot be read gives DefaultTimeZone. q is a pool or a transaction.
func Zone(ctx context.Context, q db.Querier, workspaceID uuid.UUID) string {
	zone, err := readZone(ctx, q, workspaceID)
	if err != nil || zone == "" {
		return DefaultTimeZone
	}
	return zone
}

func readZone(ctx context.Context, q db.Querier, workspaceID uuid.UUID) (string, error) {
	var zone string
	err := q.QueryRow(ctx, `SELECT time_zone FROM deskdb.workspaces WHERE id = $1`, workspaceID).Scan(&zone)
	return zone, err
}

// CheckZone asks PostgreSQL whether it knows the zone. PostgreSQL's own zone
// database computes the buckets, so it decides. The answer is the name's own
// spelling, which is what is stored.
func CheckZone(ctx context.Context, q db.Querier, name string) (string, error) {
	var canonical string
	err := q.QueryRow(ctx, `SELECT name FROM pg_timezone_names WHERE lower(name) = lower($1) LIMIT 1`, name).Scan(&canonical)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", kernel.Invalid("Unknown time zone '" + name + "'. Use a name such as Europe/Berlin.")
	}
	if err != nil {
		return "", fmt.Errorf("workspaces: check time zone: %w", err)
	}
	return canonical, nil
}

// Location loads a zone for work done in Go (cron schedules, chart labels).
// The empty name and "UTC" are UTC, and "Local" is refused so a schedule never
// depends on the server's own zone. The server embeds no zone database
// (time/tzdata is left out to keep the binary small): a zone that PostgreSQL
// accepts can be unknown to Go on a minimal image, and Location then returns
// an error. Callers choose the fallback: schedules refuse the zone, chart
// labels show UTC and say so.
func Location(name string) (*time.Location, error) {
	switch name {
	case "", DefaultTimeZone:
		return time.UTC, nil
	case "Local":
		return nil, fmt.Errorf("workspaces: %q is not a time zone", name)
	}
	return time.LoadLocation(name)
}
