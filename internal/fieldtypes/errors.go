package fieldtypes

import "fmt"

// errUnsupported reports an operator the type does not offer. The query engine
// checks the operator list first, so this guards against a programming error.
func errUnsupported(op Operator) error {
	return fmt.Errorf("fieldtypes: operator %q is not supported here", op)
}

// errUnexpected reports a value of a Go type the driver should never return
// for this column.
func errUnexpected(kind string, value any) error {
	return fmt.Errorf("fieldtypes: unexpected %T where a %s value was expected", value, kind)
}
