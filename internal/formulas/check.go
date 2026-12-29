package formulas

import (
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

// checker type-checks a formula while it emits its SQL. Checking and emitting
// together means one pass over the tree and one diagnostic per problem, and it
// keeps the two decisions that must agree, the type of a value and the cast
// around it, in one place.
//
// An error never stops the traversal: the node is given a placeholder of the
// type the context expects, so one Compile call reports every problem a user
// has to fix rather than only the first.
type checker struct {
	src      *source
	resolver FieldResolver
	b        *sqlbuilder.Builder
	// diagnostics is the list report appends to, in the order problems are
	// found.
	diagnostics []Diagnostic
	// references are the field references in source order.
	references []Reference
	// failures is, for every node emitted, the SQL of a text value naming
	// the evaluation error the node hit for a row, or NoFailure when it
	// cannot hit one.
	failures map[node]string
	// collation orders text comparisons; see Options.TextCollation.
	collation string
}

// report records a diagnostic at a node's position.
func (c *checker) report(n node, code, message, hint string) {
	start, end := n.bounds()
	c.diagnostics = append(c.diagnostics, c.src.diagnostic(code, syntaxProblem{
		start:   start,
		end:     end,
		message: message,
		hint:    hint,
	}))
}

// failed returns the failure SQL of a node that was emitted.
func (c *checker) failed(n node) string {
	if sql, ok := c.failures[n]; ok {
		return sql
	}
	return NoFailure
}

// cannotFail records that a node never fails on data.
func (c *checker) cannotFail(n node) { c.failures[n] = NoFailure }

// failsLike records that a node fails exactly where its operands do: the
// first failure among them, in the order they are written. Operands that
// cannot fail are left out, and a node whose operands all cannot fail cannot
// fail either.
func (c *checker) failsLike(n node, operands ...node) {
	parts := make([]string, 0, len(operands))
	for _, operand := range operands {
		parts = append(parts, c.failed(operand))
	}
	c.coalesce(n, parts...)
}

// guard is the failure of a guarded operation: code when condition holds,
// which it cannot when an operand is blank, so a blank operand keeps the
// result blank rather than failed.
func guard(condition, code string) string {
	return "CASE WHEN " + condition + " THEN '" + code + "' END"
}

// coalesce records that a node fails where the first of parts that is not
// NULL says, and cannot fail when none of the parts can. A part that is
// NoFailure is left out.
func (c *checker) coalesce(n node, parts ...string) {
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != NoFailure {
			kept = append(kept, part)
		}
	}
	if len(kept) == 0 {
		c.cannotFail(n)
		return
	}
	if len(kept) == 1 {
		c.failures[n] = kept[0]
		return
	}
	c.failures[n] = "COALESCE(" + strings.Join(kept, ", ") + ")"
}

// chosen is the failure of a conditional with two branches: that of the branch
// the condition selects, and none when neither branch can fail.
func (c *checker) chosen(then, els node, condition string) string {
	if c.failed(then) == NoFailure && c.failed(els) == NoFailure {
		return NoFailure
	}
	return "CASE WHEN (" + condition + ") THEN " + c.failed(then) + " ELSE " + c.failed(els) + " END"
}

// fieldIDs lists the referenced field ids once each, in the order they first
// appear.
func (c *checker) fieldIDs() []uuid.UUID {
	var ids []uuid.UUID
	seen := make(map[uuid.UUID]bool, len(c.references))
	for _, ref := range c.references {
		if seen[ref.ID] {
			continue
		}
		seen[ref.ID] = true
		ids = append(ids, ref.ID)
	}
	return ids
}

// nullOf returns a NULL of the given type, so a placeholder never leaves
// PostgreSQL guessing which type it is.
func (c *checker) nullOf(t Type) string {
	if sql := t.SQLName(); sql != "" {
		return "CAST(NULL AS " + sql + ")"
	}
	return "NULL"
}

// expr checks one node with the type its context expects and emits its SQL.
// want is Invalid when the context accepts any type.
func (c *checker) expr(n node, want Type) (string, Type) {
	// Unless the node's own emission says it can fail on data, it cannot.
	c.cannotFail(n)
	switch e := n.(type) {
	case *numberLit:
		return c.number(e, want)
	case *stringLit:
		return c.text(e, want)
	case *boolLit:
		if e.value {
			return "TRUE", Boolean
		}
		return "FALSE", Boolean
	case *fieldRef:
		return c.field(e)
	case *unaryExpr:
		return c.unary(e)
	case *binaryExpr:
		return c.binary(e)
	case *callExpr:
		return c.call(e)
	default:
		return c.nullOf(want), want
	}
}

// number checks a decimal literal. The digits travel as text and are cast by
// PostgreSQL, so 0.1 is 0.1 and never a float.
func (c *checker) number(n *numberLit, want Type) (string, Type) {
	switch want {
	case Text, Date, DateTime, Boolean:
		c.report(n, "type", "A number cannot be used as "+want.describe()+".", hintFor(want))
		return c.nullOf(want), want
	default:
		return "(" + c.b.Placeholder(n.text) + "::numeric)", Number
	}
}

// text checks a text literal. The value travels as a parameter; when the
// context needs a number, a date or a date and time, the literal is parsed
// here so a wrong value is a diagnostic rather than a query that fails at
// eight o'clock on a Sunday.
func (c *checker) text(n *stringLit, want Type) (string, Type) {
	literal := "(" + c.b.Placeholder(n.value) + "::text)"
	switch want {
	case Untyped, Blank, Text, Invalid:
		return literal, Untyped
	default:
		return c.castLiteral(n, literal, want)
	}
}

// castLiteral validates a text literal against a type and returns it cast.
func (c *checker) castLiteral(n node, sql string, want Type) (string, Type) {
	lit, ok := n.(*stringLit)
	if !ok {
		return c.nullOf(want), want
	}
	switch want {
	case Number:
		if !isDecimalLiteral(lit.value) {
			c.report(lit, "invalid-value", quoteValue(lit.value)+" is not a number.",
				"Write digits, an optional decimal point and an optional exponent, without a thousands separator.")
			return c.nullOf(Number), Number
		}
		return "(" + sql + "::numeric)", Number
	case Date:
		if _, err := time.Parse(time.DateOnly, lit.value); err != nil {
			c.report(lit, "invalid-value", quoteValue(lit.value)+" is not a date.",
				"Write a date as YYYY-MM-DD, for example \"2026-01-31\".")
			return c.nullOf(Date), Date
		}
		return "(" + sql + "::date)", Date
	case DateTime:
		if _, err := time.Parse(time.RFC3339, lit.value); err != nil {
			c.report(lit, "invalid-value", quoteValue(lit.value)+" is not a date and time.",
				"Write an instant in ISO 8601 form with its offset, for example \"2026-01-31T09:30:00Z\".")
			return c.nullOf(DateTime), DateTime
		}
		return "(" + sql + "::timestamptz)", DateTime
	case Boolean:
		c.report(lit, "type", "A text value cannot be used as a boolean.",
			"Write TRUE or FALSE, or compare the text with something.")
		return c.nullOf(Boolean), Boolean
	default:
		return sql, Untyped
	}
}

// isIdentifier reports whether name is a plain SQL identifier, which is what
// every generated column name is. It keeps a resolver that returns something
// else from reaching the statement.
func isIdentifier(name string) bool {
	if name == "" || len(name) > 63 {
		return false
	}
	for i := 0; i < len(name); i++ {
		ch := name[i]
		ok := ch == '_' || (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (i > 0 && ch >= '0' && ch <= '9')
		if !ok {
			return false
		}
	}
	return true
}

// field resolves a field reference to its quoted column.
func (c *checker) field(n *fieldRef) (string, Type) {
	if c.resolver == nil {
		c.report(n, "unknown-field", "The formula references a field, and this table's fields were not supplied.",
			"Compile the formula with a resolver built from the fields of its table.")
		return "NULL", Invalid
	}
	f, ok := c.resolver.ResolveField(n.reference)
	if !ok {
		c.report(n, "unknown-field", "The table has no field "+quoteValue(n.reference)+".",
			"Pick a field of this table, or check the spelling of the name.")
		return "NULL", Invalid
	}
	switch f.Kind {
	case Text, Number, Boolean, Date, DateTime:
	default:
		c.report(n, "unsupported", "The field "+quoteValue(f.Name)+" cannot be used in a formula.",
			"Only fields that hold text, a number, a boolean, a date or a date and time can be referenced, and lookups and rollups that give one of these.")
		return "NULL", Invalid
	}
	if !isIdentifier(f.Column) {
		c.report(n, "unsupported", "The field "+quoteValue(f.Name)+" has no usable column.",
			"The column of a field must be a plain name of letters, digits and underscores.")
		return "NULL", Invalid
	}
	if f.FailureColumn != "" {
		if !isIdentifier(f.FailureColumn) {
			c.report(n, "unsupported", "The field "+quoteValue(f.Name)+" has no usable failure column.",
				"The failure column of a field must be a plain name of letters, digits and underscores.")
			return "NULL", Invalid
		}
		// The field is itself computed, so it fails where its value failed.
		c.failures[n] = sqlbuilder.New().Ident(f.FailureColumn).Text()
	}
	start, end := n.bounds()
	c.references = append(c.references, Reference{
		ID:    f.ID,
		Name:  f.Name,
		Text:  n.reference,
		Start: c.src.position(start),
		End:   c.src.position(end),
	})
	return sqlbuilder.New().Ident(f.Column).Text(), f.Kind
}

// unary checks a sign and emits it.
func (c *checker) unary(n *unaryExpr) (string, Type) {
	sql, typ := c.expr(n.x, Number)
	c.failsLike(n, n.x)
	if !c.requireNumberAt(n.x, typ) {
		return c.nullOf(Number), Number
	}
	if n.op == "+" {
		return "(" + sql + ")", Number
	}
	return "(-" + sql + ")", Number
}

// binary checks an infix operator.
func (c *checker) binary(n *binaryExpr) (string, Type) {
	switch n.op {
	case "&":
		return c.concatenate(n)
	case "=", "!=", "<>", "<", "<=", ">", ">=":
		return c.compare(n)
	default:
		return c.arithmetic(n)
	}
}

// arithmetic checks +, -, *, / and % and emits it. A number is always numeric,
// so 10 / 4 is 2.5 and nothing is rounded on the way.
func (c *checker) arithmetic(n *binaryExpr) (string, Type) {
	x, xt := c.expr(n.x, Number)
	y, yt := c.expr(n.y, Number)
	okLeft := c.requireNumberAt(n.x, xt)
	okRight := c.requireNumberAt(n.y, yt)
	c.failsLike(n, n.x, n.y)
	if !okLeft || !okRight {
		return c.nullOf(Number), Number
	}
	if n.op == "/" || n.op == "%" {
		// Division by zero is blank rather than an error, so no row can make
		// the whole query fail. It is a failure of the formula, though, which
		// the failure expression names, unless the left side is blank: a
		// blank operand keeps the result blank.
		call := "(" + x + ") / (" + y + ")"
		if n.op == "%" {
			call = "mod((" + x + "), (" + y + "))"
		}
		c.coalesce(n, c.failed(n.x), c.failed(n.y),
			guard("("+x+") IS NOT NULL AND ("+y+") = 0", FailureDivisionByZero))
		return "(CASE WHEN (" + y + ") = 0 THEN NULL ELSE " + call + " END)", Number
	}
	return "(" + x + " " + n.op + " " + y + ")", Number
}

// concatenate checks "&", which joins text and is blank when either side is
// blank.
func (c *checker) concatenate(n *binaryExpr) (string, Type) {
	x, xt := c.expr(n.x, Text)
	y, yt := c.expr(n.y, Text)
	c.failsLike(n, n.x, n.y)
	if !c.requireTextAt(n.x, xt) || !c.requireTextAt(n.y, yt) {
		return c.nullOf(Text), Text
	}
	return "((" + x + ") || (" + y + "))", Text
}

// compare checks a comparison and emits it.
func (c *checker) compare(n *binaryExpr) (string, Type) {
	x, xt := c.expr(n.x, Invalid)
	y, yt := c.expr(n.y, Invalid)
	c.failsLike(n, n.x, n.y)
	unified, ok := c.unify(n.x, n.y, xt, yt)
	if !ok {
		return c.nullOf(Boolean), Boolean
	}
	x = c.coerce(n.x, x, xt, unified)
	y = c.coerce(n.y, y, yt, unified)
	op := n.op
	if op == "!=" {
		op = "<>"
	}
	if unified == Text && c.collation != "" && op != "=" && op != "==" && op != "<>" {
		// Only the ordering operators follow the reader's language; equality
		// stays what the database stores.
		x = sqlbuilder.Collate(x, c.collation)
	}
	return "((" + x + ") " + op + " (" + y + "))", Boolean
}

// unify returns the type two operands share, or reports that they share none.
//
// A blank fits any type; a text literal becomes the other side's type, which
// is what makes {Due} < "2026-01-31" a date comparison; a date and a date and
// time are compared as instants, with the date taken at midnight in the
// database's time zone.
func (c *checker) unify(left, right node, a, b Type) (Type, bool) {
	if a == Invalid || b == Invalid {
		return Invalid, false
	}
	switch {
	case a == b && a != Blank && a != Untyped:
		return a, true
	case a == Blank && b == Blank:
		return Blank, true
	case a == Blank:
		return b, true
	case b == Blank:
		return a, true
	case a == Untyped && b == Untyped:
		return Text, true
	case a == Untyped || b == Untyped:
		other := a
		if a == Untyped {
			other = b
		}
		switch other {
		case Text, Number, Date, DateTime:
			return other, true
		}
		c.report(right, "type", "A text literal cannot be used as "+other.describe()+".", hintFor(other))
		return Invalid, false
	case (a == Date && b == DateTime) || (a == DateTime && b == Date):
		return DateTime, true
	}
	c.report(right, "type", "A "+a.String()+" value and a "+b.String()+" value cannot be used together.",
		"The two sides of a comparison must have the same type. Convert one of them, for example with T().")
	return Invalid, false
}

// coerce converts an already emitted operand to a type unify settled on.
func (c *checker) coerce(n node, sql string, got, want Type) string {
	if got == want || want == Invalid || got == Invalid {
		return sql
	}
	switch {
	case got == Untyped:
		cast, _ := c.castLiteral(n, sql, want)
		return cast
	case got == Blank:
		if name := want.SQLName(); name != "" {
			return "CAST(" + sql + " AS " + name + ")"
		}
		return sql
	case got == Date && want == DateTime:
		return "((" + sql + ")::timestamptz)"
	case got == DateTime && want == Date:
		return "((" + sql + ")::date)"
	}
	return sql
}

// requireNumberAt reports an operand that is not a number.
func (c *checker) requireNumberAt(n node, t Type) bool {
	switch t {
	case Number, Blank:
		return true
	case Invalid, Untyped:
		return false
	}

	c.report(n, "type", "A "+t.String()+" value cannot be used in arithmetic.",
		"Convert it with a number function, or use a number field.")
	return false
}

// requireTextAt reports an operand that is not text.
func (c *checker) requireTextAt(n node, t Type) bool {
	switch t {
	case Text, Untyped, Blank:
		return true
	case Invalid:
		return false
	}
	c.report(n, "type", "A "+t.String()+" value cannot be joined as text.",
		"Wrap it in T(...) to turn it into text, for example T({Price}) & \" EUR\".")
	return false
}

// requireBooleanAt reports an operand that is not a condition.
func (c *checker) requireBooleanAt(n node, t Type) bool {
	switch t {
	case Boolean, Blank:
		return true
	case Invalid:
		return false
	}
	c.report(n, "type", "A "+t.String()+" value cannot be used as a condition.",
		"Compare it with something, for example {Price} > 0, or write TRUE.")
	return false
}

// hintFor suggests how to turn a value into a missing type.
func hintFor(t Type) string {
	switch t {
	case Text:
		return "Wrap the value in T(...) to turn it into text."
	case Number:
		return "Use a number field, or a number written in the formula."
	case Boolean:
		return "Compare the value with something, or write TRUE or FALSE."
	case Date:
		return "Write a date as \"YYYY-MM-DD\", or use TODAY()."
	case DateTime:
		return "Use NOW(), or a date and time field."
	default:
		return ""
	}
}

// quoteValue renders a user value in a diagnostic.
func quoteValue(value string) string {
	const max = 60
	runes := []rune(value)
	if len(runes) > max {
		value = string(runes[:max]) + "…"
	}
	return "\"" + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + "\""
}
