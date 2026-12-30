// Package tablehealth knows how each user table is doing: its size and growth
// from PostgreSQL's statistics, its size class, and findings with evidence
// that other parts of DeskDB (the index advisor, the partitioning engine, the
// shape detection) add through sources. Nothing here ever reads a cell value:
// only catalogue statistics without most common values or histogram bounds,
// and DeskDB's own metadata.
//
// This file is the contract that several M7 items build against; the service
// itself (snapshots, the daily samples, the REST endpoints) is in the other
// files of the package.
package tablehealth

import (
	"context"
	"slices"
	"sync"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// Severity orders findings: Info explains, Advice proposes, Attention asks a
// person to look.
type Severity int

const (
	Info Severity = iota
	Advice
	Attention
)

// String is the name used in the API: "info", "advice", "attention".
func (s Severity) String() string {
	switch s {
	case Advice:
		return "advice"
	case Attention:
		return "attention"
	default:
		return "info"
	}
}

// Finding is one thing a source noticed about a table.
type Finding struct {
	// Kind names the finding, "<area>.<what>": "index.missing",
	// "table.timeseries_candidate", "partitions.lock_budget".
	Kind     string
	Severity Severity
	BaseID   uuid.UUID
	TableID  uuid.UUID
	// FieldIDs are the fields the finding is about. A caller who cannot see
	// one of them does not get the finding.
	FieldIDs []uuid.UUID
	// Evidence holds numbers, durations, counts and names of views. Never a
	// cell value.
	Evidence map[string]any
	// Needs is a right on the base without which the finding is not shown;
	// empty: whoever may read the table gets it.
	Needs authz.Action
	// Action is what a click would do; nil when there is nothing to click.
	Action *Action
}

// Action is what applying a finding does.
type Action struct {
	// Kind is handled by the source that produced the finding.
	Kind string
	// Auto: DeskDB does it by itself when storage.auto_index (or the
	// action's own switch) is on.
	Auto bool
}

// SizeClass is how DeskDB treats a table by its size (kernel.SizeClass).
type SizeClass = kernel.SizeClass

const (
	Small  = kernel.SizeSmall
	Medium = kernel.SizeMedium
	Large  = kernel.SizeLarge
)

// ColumnStats are PostgreSQL's statistics of one column, without values.
type ColumnStats struct {
	FieldID uuid.UUID
	// NullFrac is the share of null values, 0 to 1.
	NullFrac float64
	// Distinct is PostgreSQL's n_distinct: a count when positive, minus the
	// share of distinct rows when negative.
	Distinct float64
	// AvgWidth is the average width in bytes.
	AvgWidth int
	// Correlation of physical and logical order, -1 to 1.
	Correlation float64
}

// Snapshot is what a source gets per table: catalogue statistics and DeskDB
// metadata only.
type Snapshot struct {
	// Table is loaded as the system, with every field.
	Table                         tables.Table
	Rows                          int64 // estimate; a partitioned table sums its partitions
	Bytes, IndexBytes, ToastBytes int64
	DeadRatio                     float64
	GrowthPerDay                  int64 // rows per day from the daily samples
	Inserts, Updates, Deletes     int64 // since the first sample
	Columns                       []ColumnStats
	Class                         SizeClass
}

// Source adds findings of one area and applies them.
type Source interface {
	// Kind is the area, the prefix of the source's finding kinds ("index").
	Kind() string
	// Findings looks at one table. It must be cheap: it runs for every table
	// on every health request that is not cached.
	Findings(ctx context.Context, s Snapshot) []Finding
	// Apply carries out f's action for actor, who has the schema right on
	// the table (the service checks it before calling).
	Apply(ctx context.Context, actor auth.Actor, f Finding) error
}

var (
	sourcesMu sync.RWMutex
	sources   []Source
)

// Register adds a source. Call it while the app is built, before requests
// are served. A second source with the same kind replaces the first (tests
// build several apps in one process).
func Register(s Source) {
	sourcesMu.Lock()
	defer sourcesMu.Unlock()
	sources = slices.DeleteFunc(sources, func(o Source) bool { return o.Kind() == s.Kind() })
	sources = append(sources, s)
}

// Sources returns the registered sources, ordered by kind.
func Sources() []Source {
	sourcesMu.RLock()
	defer sourcesMu.RUnlock()
	out := slices.Clone(sources)
	slices.SortFunc(out, func(a, b Source) int {
		switch {
		case a.Kind() < b.Kind():
			return -1
		case a.Kind() > b.Kind():
			return 1
		}
		return 0
	})
	return out
}

// SourceFor returns the source that handles a finding kind ("index.missing"
// belongs to the source of kind "index"), or nil.
func SourceFor(findingKind string) Source {
	area, _, _ := cut(findingKind)
	sourcesMu.RLock()
	defer sourcesMu.RUnlock()
	for _, s := range sources {
		if s.Kind() == area {
			return s
		}
	}
	return nil
}

func cut(kind string) (string, string, bool) {
	for i := range len(kind) {
		if kind[i] == '.' {
			return kind[:i], kind[i+1:], true
		}
	}
	return kind, "", false
}
