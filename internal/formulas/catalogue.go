package formulas

import (
	"sort"
	"strconv"
	"strings"
)

// FunctionInfo describes one function of the allow-list for a reader that is
// not the parser, such as the prompt of a language model. It is built from the
// allow-list itself, so a function added there shows up here without any other
// change.
type FunctionInfo struct {
	// Name is the canonical, upper-case name.
	Name string
	// Signature is the call as written, such as "LEFT(text, number)" or
	// "ROUND(…): 1 to 2 arguments" for a function that checks its own arguments.
	Signature string
	// Returns names the type of the result, or "depends on the arguments".
	Returns string
}

// Catalogue lists the functions of the allow-list in alphabetical order.
func Catalogue() []FunctionInfo {
	out := make([]FunctionInfo, 0, len(functions))
	for name, def := range functions {
		out = append(out, FunctionInfo{Name: name, Signature: def.signature(), Returns: def.result()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// kindName is how a parameter kind reads in a signature.
func (k paramKind) kindName() string {
	switch k {
	case paramText:
		return "text"
	case paramNumber:
		return "number"
	case paramBoolean:
		return "boolean"
	case paramDateTime:
		return "date and time"
	default:
		return "date or date and time"
	}
}

func (d *functionDef) signature() string {
	min, max := d.arguments()
	if d.special != nil && len(d.params) == 0 {
		return d.name + "(…): " + argumentRange(min, max, d.maxArgs == MaxArguments)
	}
	parts := make([]string, 0, len(d.params))
	for _, p := range d.params {
		parts = append(parts, p.kindName())
	}
	if d.variadic && len(parts) > 0 {
		parts[len(parts)-1] += ", …"
	}
	return d.name + "(" + strings.Join(parts, ", ") + ")"
}

func argumentRange(min, max int, many bool) string {
	switch {
	case many:
		return strconv.Itoa(min) + " or more arguments"
	case min == max:
		return strconv.Itoa(min) + " arguments"
	default:
		return strconv.Itoa(min) + " to " + strconv.Itoa(max) + " arguments"
	}
}

func (d *functionDef) result() string {
	if d.returns == Invalid {
		return "depends on the arguments"
	}
	if d.returns == Blank {
		return "blank"
	}
	return d.returns.String()
}
