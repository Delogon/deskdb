package partition

import (
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/timeseries"
)

// Floor returns the lowest UUIDv7 of the millisecond of t (timeseries.Floor):
// every UUIDv7 made at or after t sorts at or after it, so Floor(t) bounds a
// partition of a uuid key that holds UUIDv7 values. deskdb.uuidv7_floor
// (migration 0082) is the same function in SQL.
func Floor(t time.Time) uuid.UUID { return timeseries.Floor(t) }

// TimeOf returns the millisecond a UUIDv7 was made in (timeseries.TimeOf).
func TimeOf(u uuid.UUID) time.Time { return timeseries.TimeOf(u) }
