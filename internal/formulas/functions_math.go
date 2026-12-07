package formulas

import (
	"strconv"
	"strings"
)

// roundCall compiles ROUND(value[, precision]).
func roundCall(c *checker, n *callExpr) (string, Type) {
	return c.roundWith(n, func(value, precision string) string {
		return "(round((" + value + "), " + precision + "))"
	})
}

// roundUpCall compiles ROUNDUP(value[, precision]), which rounds away from
// zero.
func roundUpCall(c *checker, n *callExpr) (string, Type) {
	return c.roundWith(n, func(value, precision string) string {
		scaled := "sign((" + value + ")) * ceil(abs((" + value + ")) * " + scale(precision) +
			") / " + scale(precision)
		return "(round(" + scaled + ", " + precision + "))"
	})
}

// roundDownCall compiles ROUNDDOWN(value[, precision]), which drops the digits
// past the precision.
func roundDownCall(c *checker, n *callExpr) (string, Type) {
	return c.roundWith(n, func(value, precision string) string {
		return "(trunc((" + value + "), " + precision + "))"
	})
}

// scale is the factor that moves a decimal point by precision digits.
func scale(precision string) string { return "power(10::numeric, " + precision + ")" }

// roundWith checks the arguments of the rounding functions. The precision has
// to be a whole number written in the formula, between 0 and 10: it keeps the
// arithmetic bounded, and it matches the precision a number field offers.
func (c *checker) roundWith(n *callExpr, emit func(value, precision string) string) (string, Type) {
	name := strings.ToUpper(n.name)
	if !c.arity(functions[name], n) {
		return c.nullOf(Number), Number
	}
	value, typ := c.expr(n.args[0], Number)
	c.failsLike(n, n.args...)
	if !c.requireNumberAt(n.args[0], typ) {
		return c.nullOf(Number), Number
	}
	precision := "0"
	if len(n.args) == 2 {
		digits, written, whole := literalCount(n.args[1])
		switch {
		case !written:
			c.report(n.args[1], "unsupported", "The precision of "+name+" must be a whole number written in the formula.",
				"Write it as a number from 0 to 10, for example "+name+"({Price}, 2).")
			return c.nullOf(Number), Number
		case !whole || digits < 0 || digits > 10:
			c.report(n.args[1], "invalid-value", "The precision of "+name+" must be a whole number from 0 to 10.",
				"It is the number of decimal places to keep.")
			return c.nullOf(Number), Number
		}
		precision = strconv.Itoa(digits)
	}
	return "(" + emit(value, precision) + ")", Number
}

// literalCount reads a whole number written in the formula, with an optional
// minus sign. written reports whether the argument is a literal at all, and
// whole whether it is a whole number.
func literalCount(n node) (value int, written, whole bool) {
	negative := false
	if unary, ok := n.(*unaryExpr); ok && unary.op == "-" {
		negative = true
		n = unary.x
	}
	lit, ok := n.(*numberLit)
	if !ok {
		return 0, false, false
	}
	digits, ok := wholeNumber(lit.text)
	if !ok {
		return 0, true, false
	}
	if negative {
		digits = -digits
	}
	return digits, true, true
}

// wholeNumber reads a literal that has to be a whole number.
func wholeNumber(text string) (int, bool) {
	if !isDecimalLiteral(text) {
		return 0, false
	}
	value := 0
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			return 0, false
		}
		value = value*10 + int(text[i]-'0')
		if value > 1000 {
			return 0, false
		}
	}
	return value, true
}

// modCall compiles MOD(number, divisor). A divisor of zero is blank rather
// than an error, so no row can fail a query; it is a failure of the formula,
// unless the number is blank, which keeps the result blank.
func modCall(c *checker, n *callExpr) (string, Type) {
	args, ok := c.arguments(functions["MOD"], n)
	if !ok {
		return c.nullOf(Number), Number
	}
	x, y := args[0], args[1]
	c.coalesce(n, c.failed(n.args[0]), c.failed(n.args[1]),
		guard("("+x+") IS NOT NULL AND ("+y+") = 0", FailureDivisionByZero))
	return "((CASE WHEN (" + y + ") = 0 THEN NULL ELSE mod((" + x + "), (" + y + ")) END))", Number
}

// sqrtCall compiles SQRT(number). The square root of a negative number is
// blank rather than an error; it is a failure of the formula.
func sqrtCall(c *checker, n *callExpr) (string, Type) {
	args, ok := c.arguments(functions["SQRT"], n)
	if !ok {
		return c.nullOf(Number), Number
	}
	x := args[0]
	c.coalesce(n, c.failed(n.args[0]), guard("("+x+") < 0", FailureNegativeSquareRoot))
	return "((CASE WHEN (" + x + ") < 0 THEN NULL ELSE sqrt(" + x + ") END))", Number
}

// powerCall compiles POWER(base, exponent). A result PostgreSQL cannot
// represent is blank rather than an error, so no row can fail a query; it is
// a failure of the formula.
func powerCall(c *checker, n *callExpr) (string, Type) {
	args, ok := c.arguments(functions["POWER"], n)
	if !ok {
		return c.nullOf(Number), Number
	}
	base, exponent := "("+args[0]+")", "("+args[1]+")"
	c.coalesce(n, c.failed(n.args[0]), c.failed(n.args[1]),
		guard(base+" < 0 AND "+exponent+" <> trunc("+exponent+")", FailureInvalidPower),
		guard(base+" = 0 AND "+exponent+" < 0", FailureInvalidPower),
		guard(base+" IS NOT NULL AND abs("+exponent+") > 10000", FailureInvalidPower))
	return "(" + powerEmit(args) + ")", Number
}

// powerEmit writes POWER(base, exponent). A result PostgreSQL cannot represent
// is blank rather than an error, so no row can fail a query.
func powerEmit(a []string) string {
	base, exponent := "("+a[0]+")", "("+a[1]+")"
	return "(CASE WHEN " + base + " < 0 AND " + exponent + " <> trunc(" + exponent + ") THEN NULL" +
		" WHEN " + base + " = 0 AND " + exponent + " < 0 THEN NULL" +
		" WHEN abs(" + exponent + ") > 10000 THEN NULL" +
		" ELSE power(" + base + ", " + exponent + ") END)"
}
