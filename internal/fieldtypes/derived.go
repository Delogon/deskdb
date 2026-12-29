package fieldtypes

import "encoding/json"

// Values read through links. A lookup and a rollup have no SQL expression of
// their own: the record service reads the linked records after the page query
// and works the value out from them. A formula that reads one of them,
// directly or through another such formula, is a derived formula and is
// evaluated after that too. None of them can be sorted, filtered, grouped or
// summarised beyond counting records, and none can carry an index.

// IsDerived reports whether the field's value comes from linked records: a
// lookup, a rollup, or a formula that reads one. It is the one place that
// decides it, from the type and the stored options.
func IsDerived(id ID, options json.RawMessage) bool {
	switch id {
	case Lookup, Rollup:
		return true
	case Formula:
		var o FormulaOptions
		return json.Unmarshal(options, &o) == nil && o.Derived
	}
	return false
}

// OperatorsOf lists the filter operators a field with these options offers:
// those of the type, for a formula those of its result, and none for a value
// that comes from linked records.
func OperatorsOf(t Type, options json.RawMessage) []Operator {
	switch {
	case IsDerived(t.ID(), options):
		return nil
	case t.ID() == Formula:
		return FormulaOperators(options)
	}
	return t.Operators()
}

// SortableWith reports whether records can be ordered, and so grouped, by a
// field with these options.
func SortableWith(t Type, options json.RawMessage) bool {
	return t.Sortable() && !IsDerived(t.ID(), options)
}
