package partition

import (
	"time"

	"github.com/google/uuid"
)

// Floor returns the lowest UUIDv7 of the millisecond of t: the 48-bit Unix
// time in milliseconds, the version 7 nibble, the variant bits 10, all other
// bits zero. Every UUIDv7 made at or after t sorts at or after it, bytewise
// and in PostgreSQL's uuid order, so Floor(t) bounds a partition of a uuid
// key that holds UUIDv7 values. deskdb.uuidv7_floor (migration 0082) is the
// same function in SQL.
func Floor(t time.Time) uuid.UUID {
	ms := uint64(t.UnixMilli()) //nolint:gosec // times before 1970 are refused by the callers
	var u uuid.UUID
	u[0] = byte(ms >> 40)
	u[1] = byte(ms >> 32)
	u[2] = byte(ms >> 24)
	u[3] = byte(ms >> 16)
	u[4] = byte(ms >> 8)
	u[5] = byte(ms)
	u[6] = 0x70 // version 7
	u[8] = 0x80 // variant 10
	return u
}

// TimeOf returns the millisecond a UUIDv7 was made in.
func TimeOf(u uuid.UUID) time.Time {
	ms := int64(u[0])<<40 | int64(u[1])<<32 | int64(u[2])<<24 | int64(u[3])<<16 | int64(u[4])<<8 | int64(u[5])
	return time.UnixMilli(ms).UTC()
}
