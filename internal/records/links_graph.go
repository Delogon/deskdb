package records

import (
	"encoding/json"
	"fmt"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// graphPredicate compiles descendant_of, ancestor_of and within_links_of
// (M7-D05) into a recursive subquery over deskdb.links. The recursion is
// bounded by depth and by the number of records it may reach, and a record
// met twice on one path ends that path (CYCLE), so a loop in old data cannot
// run away. Only the one link field of the condition is walked, and the
// predicate reads ids only: what the caller may see of the records it finds
// is decided by the records query around it, as for every filter.
func graphPredicate(b *sqlbuilder.Builder, t tables.Table, field tables.Field, op fieldtypes.Operator, value json.RawMessage) (string, error) {
	record, depth, err := fieldtypes.GraphValue(value)
	if err != nil {
		return "", err
	}
	id := column(t, colID)
	f, r := b.Placeholder(field.ID), b.Placeholder(record)
	limit := fieldtypes.FilterMaxNodes

	switch op {
	case fieldtypes.OpDescendantOf, fieldtypes.OpAncestorOf:
		if !fieldtypes.IsHierarchy(field.Options) {
			return "", kernel.Invalid(fmt.Sprintf(
				"The operator %q needs a link field that is marked as a hierarchy; %q is not.", op, field.Name))
		}
		maxDepth := fieldtypes.DefaultMaxDepth * fieldtypes.HierarchyDepthFactor
		if depth > 0 && depth < maxDepth {
			maxDepth = depth
		}
		// Below: the records whose parent chain reaches the record, so the
		// walk follows links backwards (from target to source). Above: the
		// parents, from source to target.
		from, to := "target_record_id", "source_record_id"
		if op == fieldtypes.OpAncestorOf {
			from, to = to, from
		}
		return id + " IN (WITH RECURSIVE walk(id, depth) AS (SELECT " + r + "::uuid, 0 " +
			"UNION ALL SELECT l." + to + ", walk.depth + 1 FROM deskdb.links l JOIN walk ON l." + from + " = walk.id " +
			"WHERE l.field_id = " + f + " AND walk.depth < " + b.Placeholder(maxDepth) + "::int) " +
			"CYCLE id SET is_cycle USING trail " +
			"SELECT DISTINCT id FROM walk WHERE depth > 0 AND NOT is_cycle LIMIT " + b.Placeholder(limit) + "::int)", nil
	case fieldtypes.OpWithinLinksOf:
		if depth == 0 {
			depth = fieldtypes.WithinLinksDefaultDepth
		}
		if depth > fieldtypes.DefaultMaxDepth {
			depth = fieldtypes.DefaultMaxDepth
		}
		// Both directions, one hop at a time. UNION (not UNION ALL) drops a
		// record met again at the same depth, which keeps a dense network from
		// multiplying; the depth cap ends loops.
		return id + " IN (WITH RECURSIVE near(id, depth) AS (SELECT " + r + "::uuid, 0 " +
			"UNION SELECT n.id, near.depth + 1 FROM near CROSS JOIN LATERAL (" +
			"SELECT target_record_id AS id FROM deskdb.links WHERE field_id = " + f + " AND source_record_id = near.id " +
			"UNION ALL SELECT source_record_id FROM deskdb.links WHERE field_id = " + f + " AND target_record_id = near.id" +
			") n WHERE near.depth < " + b.Placeholder(depth) + "::int) " +
			"SELECT DISTINCT id FROM near WHERE depth > 0 AND id <> " + r + "::uuid LIMIT " + b.Placeholder(limit) + "::int)", nil
	}
	return "", kernel.Invalid(fmt.Sprintf("The operator %q does not apply to the field %q.", op, field.Name))
}
