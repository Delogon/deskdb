package partition

import (
	"context"

	"github.com/Delogon/deskdb/internal/settings"
)

// The instance settings of the partitioning engine. Migration 0082's
// deskdb.history_partition_ensure reads both from deskdb.instance_settings
// itself, so they are plain stored settings without an environment lock.
const (
	// KeyMaxPartitions caps the partitions of one partitioned table.
	KeyMaxPartitions = "storage.max_partitions"
	// KeyHistoryWidth is the width of new partitions of the record history.
	KeyHistoryWidth = "history.partition_width"
)

// DefaultMaxPartitions is storage.max_partitions while nothing is stored.
const DefaultMaxPartitions = 500

// Widths are the partition widths, narrowest first.
var Widths = []string{WidthDay, WidthWeek, WidthMonth, WidthYear}

// DefineSettings declares the settings of the partitioning engine.
func DefineSettings(s *settings.Store) {
	s.Define(settings.Def{
		Key: KeyMaxPartitions, Kind: settings.KindInt, Default: int64(DefaultMaxPartitions), Min: 10, Max: 5000,
		Description: "Most partitions one partitioned table (the record history, a time series) may have. A backup locks " +
			"every partition, so more partitions need a larger max_locks_per_transaction in PostgreSQL.",
	})
	s.Define(settings.Def{
		Key: KeyHistoryWidth, Kind: settings.KindEnum, Default: WidthMonth, Choices: Widths,
		Description: "How much time one partition of the record history covers. Retention drops whole partitions, " +
			"so a narrower width removes old history more evenly. Existing partitions keep their width.",
	})
}

// maxPartitions is the cap for s: its own, else the setting, else the default.
func (e *Engine) maxPartitions(ctx context.Context, s Spec) int {
	if s.MaxPartitions > 0 {
		return s.MaxPartitions
	}
	if e.settings != nil {
		if n, err := e.settings.Int(ctx, KeyMaxPartitions); err == nil && n > 0 {
			return int(n)
		}
	}
	return DefaultMaxPartitions
}
