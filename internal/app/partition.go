package app

// M7-D03: the partitioning engine. Its settings (storage.max_partitions,
// history.partition_width), the daily maintenance job (a maintenance kind:
// analysing the record history needs the owner), and the lock budget source
// of table health.

import (
	"github.com/Delogon/deskdb/internal/partition"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

// partitionEngine is the type of App.Partitions; the alias keeps the import
// in this file.
type partitionEngine = partition.Engine

// partitionMaintainKind is the daily maintenance job's kind, a maintenance
// kind (maintain.go).
const partitionMaintainKind = partition.MaintainKind

func (a *App) wirePartitions(opts Options) error {
	partition.DefineSettings(a.Settings)
	a.Partitions = partition.New(opts.Pool, a.Settings)
	tablehealth.Register(partition.NewSource(opts.Pool))
	a.Partitions.UseHeavy(a.Heavy)
	return a.Partitions.RegisterMaintenance(a.Jobs, a.log)
}
