// Package timeseries holds what makes a time-series table (M7-D07): record
// ids made from the time of the reading, the range of times a table accepts,
// the partitions a write needs, and the work done when such a table is
// created.
//
// A record's id is a UUIDv7 whose 48-bit timestamp is the record's time in
// milliseconds (contracts section 2). PostgreSQL orders uuid values bytewise,
// so id order is time order, and the table is range-partitioned on id. The
// time column keeps the full precision (microseconds); the id carries
// milliseconds.
package timeseries

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

// IDFor is the id of a reading at t: the millisecond of t, the version and
// variant bits of a UUIDv7, and the 74 bits of rnd that fit (the low nibble
// of rnd[0], rnd[1], the low six bits of rnd[2] and rnd[3:10]).
func IDFor(t time.Time, rnd [10]byte) uuid.UUID {
	u := Floor(t)
	u[6] = 0x70 | rnd[0]&0x0f
	u[7] = rnd[1]
	u[8] = 0x80 | rnd[2]&0x3f
	copy(u[9:], rnd[3:10])
	return u
}

// NewID is IDFor with random bits.
func NewID(t time.Time) uuid.UUID {
	var rnd [10]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		// crypto/rand does not fail on the platforms Go supports.
		panic("timeseries: no randomness: " + err.Error())
	}
	return IDFor(t, rnd)
}

// IDForSeries is the id of the reading of a series at t when a table keeps
// one record per time and series (Dedupe): the random bits come from
// SHA-256 over a canonical encoding of the series values, in the order of
// the table's series fields. The same time (to the millisecond) and the same
// values give the same id.
//
// Each value is encoded with a type tag and its length, so that no two
// different lists encode alike: nil (an empty value), a string, raw JSON (a
// canonical value of a field), an integer, a uuid, or anything else as its
// default text.
func IDForSeries(t time.Time, series []any) uuid.UUID {
	h := sha256.New()
	var buf [9]byte
	put := func(tag byte, b []byte) {
		buf[0] = tag
		binary.BigEndian.PutUint64(buf[1:], uint64(len(b)))
		h.Write(buf[:])
		h.Write(b)
	}
	for _, v := range series {
		switch x := v.(type) {
		case nil:
			put('n', nil)
		case json.RawMessage:
			if len(x) == 0 || string(x) == "null" {
				put('n', nil)
			} else {
				put('j', x)
			}
		case string:
			put('s', []byte(x))
		case int:
			put('i', binary.BigEndian.AppendUint64(nil, uint64(x))) //nolint:gosec // the bits are hashed, the sign does not matter
		case int64:
			put('i', binary.BigEndian.AppendUint64(nil, uint64(x))) //nolint:gosec // as above
		case uuid.UUID:
			put('u', x[:])
		default:
			put('v', []byte(fmt.Sprint(x)))
		}
	}
	var rnd [10]byte
	copy(rnd[:], h.Sum(nil))
	return IDFor(t, rnd)
}

// Floor returns the lowest UUIDv7 of the millisecond of t: the 48-bit Unix
// time in milliseconds, the version 7 nibble, the variant bits 10, all other
// bits zero. Every UUIDv7 made at or after t sorts at or after it, bytewise
// and in PostgreSQL's uuid order, so Floor bounds a partition of a uuid key
// that holds UUIDv7 values (internal/partition uses it). deskdb.uuidv7_floor
// (migration 0082) is the same function in SQL.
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

// IsMissingPartition reports the error of an insert whose row has no
// partition (SQLSTATE 23514, "no partition of relation … found for row").
func IsMissingPartition(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23514" && pgErr.ConstraintName == ""
}

// KeyFutureWindowDays is how far ahead of now a reading may lie.
const KeyFutureWindowDays = "timeseries.future_window_days"

// Earliest is the first moment a reading may have.
var Earliest = time.Unix(0, 0).UTC()

// DefaultFutureWindowDays is timeseries.future_window_days while nothing is
// stored: readings up to two years ahead of now.
const DefaultFutureWindowDays = 730

// Latest is the last moment a reading may have, window days after now.
func Latest(now time.Time, windowDays int) time.Time {
	if windowDays < 0 {
		windowDays = 0
	}
	return now.UTC().AddDate(0, 0, windowDays)
}

// RangeError is the refusal of a time outside the accepted range.
type RangeError struct{ Latest time.Time }

func (e RangeError) Error() string {
	return fmt.Sprintf("The time must be between 1970 and %s.", e.Latest.Format("2006-01-02"))
}

// CheckTime refuses a time before 1970 or after Latest(now, windowDays).
func CheckTime(t, now time.Time, windowDays int) error {
	latest := Latest(now, windowDays)
	if t.Before(Earliest) || t.After(latest) {
		return RangeError{Latest: latest}
	}
	return nil
}
