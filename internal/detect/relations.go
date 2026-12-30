package detect

// Relation suggestions (M8-P17): a column that names records of another
// table, and a column that copies a field of the linked record. Unlike the
// other detectors these return a few values, the ones that did not match, for
// a caller that has checked who may read them.

import (
	"slices"
	"strings"
	"unicode"
)

// Thresholds of the relation suggestions.
const (
	// RelationMinDistinct is the fewest distinct values a column needs before
	// it can be called a reference.
	RelationMinDistinct = 5
	// RelationMinShare is the share of the distinct values that must name
	// exactly one record of the target.
	RelationMinShare = 0.9
	// RelationCopyShare is the share of records whose value equals that of
	// the linked record before it is called a copy.
	RelationCopyShare = 0.95
	// RelationExamples is how many values that do not match are kept.
	RelationExamples = 5
	// relationListShare is the share of filled cells that must hold a
	// separator before a column is read as lists.
	relationListShare = 0.2
)

// RelationKey is how two values are compared: without case, and with every
// run of white space as one space.
func RelationKey(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(value), " "))
}

// RelationNumberKey is RelationKey for a number written as text by the
// database or typed by a person: "5", "5.0" and " 5.00 " are one value.
func RelationNumberKey(value string) string {
	v := strings.TrimSpace(value)
	if strings.Contains(v, ".") {
		v = strings.TrimRight(strings.TrimRight(v, "0"), ".")
	}
	return v
}

// RelationItems splits a cell that holds a list, separated by commas or
// semicolons. Empty items are dropped.
func RelationItems(value string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ';' }) {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// RelationColumn collects the distinct values of one column, both as whole
// cells and as the items of lists.
type RelationColumn struct {
	number bool
	whole  relationSet
	items  relationSet
	filled int
	listed int
}

// relationSet is the distinct keys of a column in the order they were first
// seen, each with the spelling it was first seen in.
type relationSet struct {
	spelling map[string]string
	order    []string
}

func (s *relationSet) add(key, spelling string) {
	if key == "" {
		return
	}
	if s.spelling == nil {
		s.spelling = map[string]string{}
	}
	if _, ok := s.spelling[key]; !ok {
		s.spelling[key] = strings.TrimSpace(spelling)
		s.order = append(s.order, key)
	}
}

// NewRelationColumn starts a column; number says whether its values are
// numbers, which are never read as lists.
func NewRelationColumn(number bool) *RelationColumn { return &RelationColumn{number: number} }

// Add takes one cell.
func (c *RelationColumn) Add(value string) {
	if strings.TrimSpace(value) == "" {
		return
	}
	c.filled++
	if c.number {
		c.whole.add(RelationNumberKey(value), value)
		return
	}
	c.whole.add(RelationKey(value), value)
	if strings.ContainsAny(value, ",;") {
		c.listed++
	}
	for _, item := range RelationItems(value) {
		c.items.add(RelationKey(item), item)
	}
}

// Lists reports whether enough cells hold a separator to read the column as
// lists.
func (c *RelationColumn) Lists() bool {
	return !c.number && c.filled > 0 && float64(c.listed) >= relationListShare*float64(c.filled)
}

// Candidate reports whether the column has enough distinct values to refer to
// anything.
func (c *RelationColumn) Candidate() bool {
	return len(c.whole.order) >= RelationMinDistinct || c.Lists() && len(c.items.order) >= RelationMinDistinct
}

// RelationMatch counts how often the values of a column are found among the
// values of one key field. Add every value of the key field, then ask Result.
type RelationMatch struct {
	col  *RelationColumn
	hits map[string]int
}

// Match starts matching the column against one key field.
func (c *RelationColumn) Match() *RelationMatch {
	return &RelationMatch{col: c, hits: map[string]int{}}
}

// Add takes one value of the key field. Only values the column holds are
// kept, so a large target costs no more memory than the column.
func (m *RelationMatch) Add(value string) {
	key := RelationKey(value)
	if m.col.number {
		key = RelationNumberKey(value)
	}
	_, whole := m.col.whole.spelling[key]
	_, item := m.col.items.spelling[key]
	if whole || item {
		m.hits[key]++
	}
}

// Reference is a column whose values name records of another table.
type Reference struct {
	// List is true when the cells are lists of names.
	List bool
	// Distinct is how many distinct values (or list items) the column has,
	// Matched how many of them name exactly one record.
	Distinct, Matched int
	// Examples are up to RelationExamples values that do not.
	Examples []string
}

// Share is Matched of Distinct.
func (r Reference) Share() float64 {
	if r.Distinct == 0 {
		return 0
	}
	return float64(r.Matched) / float64(r.Distinct)
}

// Result says whether the column refers to the key field. Whole cells are
// tried first; a column that mostly holds separators is then tried item by
// item. A value that two records of the target share names neither.
func (m *RelationMatch) Result() (Reference, bool) {
	try := func(set relationSet, list bool) (Reference, bool) {
		r := Reference{List: list, Distinct: len(set.order)}
		for _, key := range set.order {
			if m.hits[key] == 1 {
				r.Matched++
			} else if len(r.Examples) < RelationExamples {
				r.Examples = append(r.Examples, set.spelling[key])
			}
		}
		return r, r.Distinct >= RelationMinDistinct && r.Share() >= RelationMinShare
	}
	if r, ok := try(m.col.whole, false); ok {
		return r, true
	}
	if m.col.Lists() {
		return try(m.col.items, true)
	}
	return Reference{}, false
}

// RelationNamed reports whether the name of a column points at a table or its
// key field: they share a word, ignoring case and a plural s. Numbers match
// too easily by chance (quantities, ranks), so a number column is only
// suggested when its name says so.
func RelationNamed(column, table, key string) bool {
	words := func(s string) []string {
		var out []string
		for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) }) {
			if len(w) > 3 {
				w = strings.TrimSuffix(w, "s")
			}
			if len(w) > 2 {
				out = append(out, w)
			}
		}
		return out
	}
	target := append(words(table), words(key)...)
	return slices.ContainsFunc(words(column), func(w string) bool { return slices.Contains(target, w) })
}

// Copy is a column that holds what a field of the linked record holds.
type Copy struct {
	// Records is how many linked records had a value on either side, Equal
	// how many of them agree.
	Records, Equal int
}

// Share is Equal of Records.
func (c Copy) Share() float64 {
	if c.Records == 0 {
		return 0
	}
	return float64(c.Equal) / float64(c.Records)
}

// CopyCount compares a column with a field of the linked record, one linked
// record at a time.
type CopyCount struct {
	Copy
	values map[string]bool
}

// Add takes the value of a record and that of the record it links to.
func (c *CopyCount) Add(own, linked string) {
	a, b := RelationKey(own), RelationKey(linked)
	if a == "" && b == "" {
		return
	}
	c.Records++
	if a != b {
		return
	}
	c.Equal++
	if len(c.values) < 2 {
		if c.values == nil {
			c.values = map[string]bool{}
		}
		c.values[a] = true
	}
}

// Result says whether the column is a copy. It needs enough records and at
// least two different values: a column that always says the same proves
// nothing.
func (c *CopyCount) Result() (Copy, bool) {
	return c.Copy, c.Records >= RelationMinDistinct && len(c.values) >= 2 && c.Share() >= RelationCopyShare
}
