package timeseries

import "time"

// M7-D14: the time buckets of summary tables and of the aggregate API, in
// UTC, finest first: minute, hour, day, week (Monday), month.

// FloorBucket is the start of the bucket of the given unit that holds t.
func FloorBucket(unit string, t time.Time) time.Time {
	t = t.UTC()
	switch unit {
	case "minute":
		return t.Truncate(time.Minute)
	case "hour":
		return t.Truncate(time.Hour)
	case "day":
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	case "week":
		d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
		return d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
	case "month":
		return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	return t
}

// AddBuckets moves t, a bucket start, n buckets on.
func AddBuckets(unit string, t time.Time, n int) time.Time {
	switch unit {
	case "minute":
		return t.Add(time.Duration(n) * time.Minute)
	case "hour":
		return t.Add(time.Duration(n) * time.Hour)
	case "day":
		return t.AddDate(0, 0, n)
	case "week":
		return t.AddDate(0, 0, 7*n)
	case "month":
		return t.AddDate(0, n, 0)
	}
	return t
}

// BucketsInto lists the units of the aggregate API that a summary of unit can
// answer exactly: those whose buckets are whole multiples of its own.
func BucketsInto(unit string) []string {
	switch unit {
	case "minute":
		return []string{"minute", "hour", "day", "week", "month", "quarter", "year"}
	case "hour":
		return []string{"hour", "day", "week", "month", "quarter", "year"}
	case "day":
		return []string{"day", "week", "month", "quarter", "year"}
	case "week":
		return []string{"week"}
	case "month":
		return []string{"month", "quarter", "year"}
	}
	return nil
}
