package kernel

// Batch ingest (M7-D13, contracts sections 12 to 14). The per-request limits
// are instance settings (internal/timeseries/ingest declares them); the rate
// limits of the ingest bucket depend on the profile and are decided here.

const (
	// IngestMaxRecords is timeseries.ingest_max_records until an admin changes it.
	IngestMaxRecords int64 = 10_000
	// IngestMaxBytes is timeseries.ingest_max_bytes until an admin changes it.
	IngestMaxBytes int64 = 8 << 20
	// IngestHardMaxRecords and IngestHardMaxBytes bound what the settings may be.
	IngestHardMaxRecords int64 = 100_000
	IngestHardMaxBytes   int64 = 64 << 20
)

// IngestRates are the limits of the ingest bucket of one token.
type IngestRates struct {
	RequestsPerMinute int
	RecordsPerMinute  int
}

// IngestRateLimits gives the default rate limits of a profile: about 25 per
// cent above the throughput targets (20,000 records a second on standard,
// 2,000 on pi).
func IngestRateLimits(p Profile) IngestRates {
	switch p {
	case ProfilePi:
		return IngestRates{RequestsPerMinute: 120, RecordsPerMinute: 150_000}
	case ProfileMini:
		return IngestRates{RequestsPerMinute: 300, RecordsPerMinute: 400_000}
	default:
		return IngestRates{RequestsPerMinute: 600, RecordsPerMinute: 1_500_000}
	}
}
