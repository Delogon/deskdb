package fieldtypes

import (
	"encoding/json"
	"strings"

	"github.com/google/uuid"
)

// M7-D05: the graph filter operators of a link field and the caps that every
// walk over deskdb.links keeps (the traversal service and these operators use
// the same numbers, so a view filter and a walk agree on what "below" means).

// The graph operators. descendant_of and ancestor_of apply to a link field
// that is a hierarchy; within_links_of applies to any link field.
const (
	// OpDescendantOf keeps the records that sit below the named record.
	OpDescendantOf Operator = "descendant_of"
	// OpAncestorOf keeps the records that sit above the named record.
	OpAncestorOf Operator = "ancestor_of"
	// OpWithinLinksOf keeps the records that are at most N links away from the
	// named record, in either direction.
	OpWithinLinksOf Operator = "within_links_of"
)

var graphOperators = []Operator{OpDescendantOf, OpAncestorOf, OpWithinLinksOf}

func parseGraphOperator(name string) (Operator, bool) {
	for _, op := range graphOperators {
		if string(op) == name {
			return op, true
		}
	}
	return "", false
}

// IsGraphOperator reports one of the three graph operators.
func IsGraphOperator(op Operator) bool {
	_, ok := parseGraphOperator(string(op))
	return ok
}

// The caps of a walk (contracts section 7).
const (
	// DefaultMaxDepth is the deepest a walk over ordinary link fields goes.
	DefaultMaxDepth = 6
	// HierarchyDepthFactor multiplies the depth cap for a hierarchy field:
	// trees are narrow, so they may be deeper (12 with the default).
	HierarchyDepthFactor = 2
	// DefaultMaxNodes is how many records a walk may return over REST.
	DefaultMaxNodes = 2000
	// FilterMaxNodes is how many records a graph operator of a filter reaches
	// from the named record. A filter cannot say "cut", so the number is ten
	// times the one of a walk: a department of a few thousand people is still
	// whole.
	FilterMaxNodes = 20000
	// FanOut is how many links of one record a walk follows in one direction.
	FanOut = 100
	// WithinLinksDefaultDepth is the depth of within_links_of when the filter
	// value names only the record.
	WithinLinksDefaultDepth = 2
)

// IsHierarchy reports whether the options of a link field mark it as a
// hierarchy.
func IsHierarchy(options json.RawMessage) bool {
	var o struct {
		Hierarchy bool `json:"hierarchy"`
	}
	if len(options) == 0 || json.Unmarshal(options, &o) != nil {
		return false
	}
	return o.Hierarchy
}

// GraphValue reads the value of a graph operator: a record id, or an object
// {"record": id, "depth": n}. depth is 0 when it is not given.
func GraphValue(raw json.RawMessage) (record uuid.UUID, depth int, err error) {
	if IsNull(raw) {
		return uuid.Nil, 0, invalid("Name the record to start from.")
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		record, err = uuid.Parse(strings.TrimSpace(text))
		if err != nil || record == uuid.Nil {
			return uuid.Nil, 0, invalid("The filter value must be the id of a record.")
		}
		return record, 0, nil
	}
	var obj struct {
		Record string `json:"record"`
		Depth  int    `json:"depth"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return uuid.Nil, 0, invalid("The filter value must be the id of a record, or an object with record and depth.")
	}
	record, err = uuid.Parse(strings.TrimSpace(obj.Record))
	if err != nil || record == uuid.Nil {
		return uuid.Nil, 0, invalid("The filter value must be the id of a record.")
	}
	if obj.Depth < 0 {
		return uuid.Nil, 0, invalid("The depth cannot be negative.")
	}
	return record, obj.Depth, nil
}
