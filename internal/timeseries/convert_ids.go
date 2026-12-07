package timeseries

import (
	"time"

	"github.com/google/uuid"
)

// ConvertedID is the id a record of a standard table gets when the table is
// converted to a time series (M7-D15): the millisecond of its time, and the
// last ten bytes of its old id as the random part (IDFor keeps their 74 free
// bits and sets the version and variant bits). The same record always gets
// the same id, so a copy that stopped can go on where it was. The SQL
// function deskdb.convert_ts_id (migration 0090) is the same.
func ConvertedID(t time.Time, old uuid.UUID) uuid.UUID {
	var rnd [10]byte
	copy(rnd[:], old[6:16])
	return IDFor(t, rnd)
}
