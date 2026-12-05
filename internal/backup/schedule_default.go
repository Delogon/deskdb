package backup

// The default backup schedule (M5-S04): a daily run at a quiet local-night
// hour. It is not stored: a schedule that was never set is read as the
// default, and one that an admin saved (even an empty one, which switches
// scheduled backups off) or that DESKDB_BACKUP_SCHEDULE sets always wins.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/settings"
)

// quietHour is the local hour at which the default schedule starts a backup.
const quietHour = 3

// DefaultSchedule is the cron expression (in UTC, as the schedule always is)
// for a daily run at quietHour:spread in the time zone loc, as the offset of
// loc is at now. spread (0-59) is the instance's own minute, so that many
// instances do not start at the same moment. Daylight saving time moves the
// UTC hour; the schedule is derived again whenever it is read.
func DefaultSchedule(now time.Time, loc *time.Location, spread int) string {
	if loc == nil {
		loc = time.Local
	}
	l := now.In(loc)
	at := time.Date(l.Year(), l.Month(), l.Day(), quietHour, spread%60, 0, 0, loc).UTC()
	return fmt.Sprintf("%d %d * * *", at.Minute(), at.Hour())
}

// DefaultScheduleInfo says what the default is, for the admin panel.
type DefaultScheduleInfo struct {
	// Schedule is the cron expression in UTC.
	Schedule string `json:"schedule"`
	// LocalTime is the time of day in the server time zone, such as 03:17.
	LocalTime string `json:"localTime"`
	// TimeZone is the server time zone's abbreviation, such as CET.
	TimeZone string `json:"timeZone"`
	// Upgraded is true when the instance came from a version that took no
	// backup unless an admin set it up: the panel then says that the default
	// was switched on.
	Upgraded bool `json:"upgraded"`
}

// scheduleDefault reads the per-instance state behind the default.
func scheduleDefault(ctx context.Context, pool *pgxpool.Pool, now time.Time, loc *time.Location) (DefaultScheduleInfo, error) {
	if loc == nil {
		loc = time.Local
	}
	var spread int
	var upgraded bool
	err := pool.QueryRow(ctx, `SELECT minute_spread, upgraded FROM deskdb.backup_defaults`).Scan(&spread, &upgraded)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return DefaultScheduleInfo{}, fmt.Errorf("backup: read the default schedule: %w", err)
	}
	local := time.Date(now.In(loc).Year(), now.In(loc).Month(), now.In(loc).Day(), quietHour, spread%60, 0, 0, loc)
	zone, _ := local.Zone()
	return DefaultScheduleInfo{
		Schedule: DefaultSchedule(now, loc, spread), LocalTime: local.Format("15:04"), TimeZone: zone, Upgraded: upgraded,
	}, nil
}

// EffectiveSchedule is the schedule in force: the environment's, else the one
// an admin saved, else the default. The second result is non-nil only while
// the default is in force. The admin panel's scorecard and the scheduler both
// read it, so that they never disagree.
func EffectiveSchedule(ctx context.Context, st *settings.Store, pool *pgxpool.Pool, now time.Time, loc *time.Location) (string, *DefaultScheduleInfo, error) {
	v, err := st.Get(ctx, KeySchedule)
	if err != nil {
		return "", nil, err
	}
	if v.Locked || v.Stored {
		s, _ := v.Value.(string)
		return s, nil, nil
	}
	info, err := scheduleDefault(ctx, pool, now, loc)
	if err != nil {
		return "", nil, err
	}
	return info.Schedule, &info, nil
}

func (s *Scheduler) effectiveSchedule(ctx context.Context) (string, *DefaultScheduleInfo, error) {
	return EffectiveSchedule(ctx, s.o.Settings, s.o.Pool, s.o.Now(), s.o.Location)
}
