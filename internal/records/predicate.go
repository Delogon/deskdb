package records

import (
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/tables"
)

// FilterPredicate compiles a filter on t into one SQL predicate, with its
// arguments added to b, exactly as a records query compiles it. Columns are
// qualified with the table's schema and physical name, so the predicate fits
// any statement that reads the table under its own name. M7-D12 uses it to
// filter a search by meaning without building SQL from the filter itself. t
// must be the table as the caller may see it: a condition on a field the
// table does not hold is refused.
func (s *Service) FilterPredicate(b *sqlbuilder.Builder, t tables.Table, f api.Filter) (string, error) {
	return s.filterPredicate(b, t, f, 0)
}
