package formulas

// span is where a node sits in the source: byte offsets, end exclusive.
type span struct {
	start int
	end   int
}

// bounds returns where the node sits in the source.
func (s span) bounds() (int, int) { return s.start, s.end }

// node is one element of the syntax tree.
type node interface {
	// bounds is where the node sits in the source.
	bounds() (int, int)
}

// numberLit is a decimal number, kept as written so no digit is lost.
type numberLit struct {
	span
	text string
}

// stringLit is a text value.
type stringLit struct {
	span
	value string
}

// boolLit is TRUE or FALSE.
type boolLit struct {
	span
	value bool
}

// fieldRef is a reference to a field, without its braces.
type fieldRef struct {
	span
	reference string
}

// unaryExpr is a prefixed operator: -x or +x.
type unaryExpr struct {
	span
	op string
	x  node
}

// binaryExpr is an infix operator: arithmetic, concatenation or comparison.
type binaryExpr struct {
	span
	op   string
	x, y node
}

// callExpr is a call of a function.
type callExpr struct {
	span
	// name is the name as written.
	name string
	args []node
}
