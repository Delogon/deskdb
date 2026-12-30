package records

import "time"

// AutoBucketPoints is what an automatic bucket keeps an answer under.
const AutoBucketPoints = 500

// bucketSpans are the lengths the automatic bucket compares with; a month and
// a quarter are counted at their shortest, so the answer stays under the
// point limit.
var bucketSpans = []struct {
	unit string
	span time.Duration
}{
	{BucketMinute, time.Minute}, {BucketHour, time.Hour}, {BucketDay, 24 * time.Hour},
	{BucketWeek, 7 * 24 * time.Hour}, {BucketMonth, 28 * 24 * time.Hour},
	{BucketQuarter, 90 * 24 * time.Hour}, {BucketYear, 365 * 24 * time.Hour},
}

// AutoBucket picks the finest bucket that keeps a span under AutoBucketPoints.
func AutoBucket(span time.Duration) string {
	for _, b := range bucketSpans {
		if span/b.span < AutoBucketPoints {
			return b.unit
		}
	}
	return BucketYear
}
