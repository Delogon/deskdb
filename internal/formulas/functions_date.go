package formulas

import (
	"strings"
	"time"
)

// dateComparisonCall compiles IS_BEFORE and IS_AFTER.
func dateComparisonCall(name, op string) func(c *checker, n *callExpr) (string, Type) {
	return func(c *checker, n *callExpr) (string, Type) {
		if !c.arity(functions[name], n) {
			return c.nullOf(Boolean), Boolean
		}
		x, y, _, ok := c.datePair(n.args[0], n.args[1])
		c.failsLike(n, n.args...)
		if !ok {
			return c.nullOf(Boolean), Boolean
		}
		return "((" + x + ") " + op + " (" + y + "))", Boolean
	}
}

// datePair checks two arguments that have to be dates, dates and times or
// blanks, and returns them promoted to the type they share.
func (c *checker) datePair(a, b node) (string, string, Type, bool) {
	x, xt := c.expr(a, Invalid)
	y, yt := c.expr(b, Invalid)
	if !c.requireDateLike(a, xt) || !c.requireDateLike(b, yt) {
		return "", "", Invalid, false
	}
	unified, ok := c.unify(a, b, xt, yt)
	if !ok {
		return "", "", Invalid, false
	}
	if unified == Blank || unified == Untyped {
		unified = DateTime
	}
	return c.coerce(a, x, xt, unified), c.coerce(b, y, yt, unified), unified, true
}

// requireDateLike reports an operand that is not a date.
func (c *checker) requireDateLike(n node, t Type) bool {
	switch t {
	case Date, DateTime, Blank:
		return true
	case Invalid:
		return false
	}
	c.report(n, "type", "A "+t.String()+" value cannot be used as a date.",
		"Use a date field, TODAY(), NOW(), DATEADD(...) or a text like \"2026-01-31\".")
	return false
}

// isSameCall compiles IS_SAME(a, b[, unit]), which is true when both fall in
// the same unit.
func isSameCall(c *checker, n *callExpr) (string, Type) {
	if !c.arity(functions["IS_SAME"], n) {
		return c.nullOf(Boolean), Boolean
	}
	unit, ok := c.timeUnit(n, 2, "days")
	if !ok {
		return c.nullOf(Boolean), Boolean
	}
	x, y, _, ok := c.datePair(n.args[0], n.args[1])
	c.failsLike(n, n.args...)
	if !ok {
		return c.nullOf(Boolean), Boolean
	}
	// date_trunc takes the singular name of a unit.
	part := truncUnits[unit]
	return "(date_trunc('" + part + "', (" + x + ")) = date_trunc('" + part + "', (" + y + ")))", Boolean
}

// dateAddCall compiles DATEADD(date, count, unit).
func dateAddCall(c *checker, n *callExpr) (string, Type) {
	if !c.arity(functions["DATEADD"], n) {
		return c.nullOf(DateTime), DateTime
	}
	x, xt := c.expr(n.args[0], Invalid)
	if !c.requireDateLike(n.args[0], xt) {
		return c.nullOf(DateTime), DateTime
	}
	if xt == Blank || xt == Untyped {
		// A blank date is a date and time, so the sum is one and not an
		// untyped NULL.
		x, xt = c.coerce(n.args[0], x, xt, DateTime), DateTime
	}
	count, ct := c.expr(n.args[1], Number)
	if !c.requireNumberAt(n.args[1], ct) {
		return c.nullOf(DateTime), DateTime
	}
	unit, ok := c.timeUnit(n, 2, "days")
	if !ok {
		return c.nullOf(DateTime), DateTime
	}
	c.failsLike(n, n.args...)
	interval := dateAddInterval(unit, count)
	if xt == Date {
		switch unit {
		case "hours", "minutes", "seconds":
			c.report(n.args[2], "type", "A date has no time of day, so "+unit+" cannot be added to it.",
				"Use a date and time field, or add days, weeks, months or years.")
			return c.nullOf(DateTime), Date
		}
		return "((" + x + ") + " + interval + ")::date", Date
	}
	return "((" + x + ") + " + interval + ")", DateTime
}

// dateAddInterval writes the interval a DATEADD unit and count add. Days and
// months are calendar arithmetic, so DATEADD(day, 1) over a daylight-saving
// change keeps the wall-clock time for a date and time.
func dateAddInterval(unit, count string) string {
	n := "(" + count + ")::int"
	switch unit {
	case "years":
		return "make_interval(years => " + n + ")"
	case "quarters":
		return "make_interval(months => (" + n + " * 3))"
	case "months":
		return "make_interval(months => " + n + ")"
	case "weeks":
		return "make_interval(days => (" + n + " * 7))"
	case "hours":
		return "make_interval(hours => " + n + ")"
	case "minutes":
		return "make_interval(mins => " + n + ")"
	case "seconds":
		return "make_interval(secs => " + n + ")"
	default:
		return "make_interval(days => " + n + ")"
	}
}

// datetimeDiffCall compiles DATETIME_DIFF(a, b, unit): how many whole units lie
// between b and a.
func datetimeDiffCall(c *checker, n *callExpr) (string, Type) {
	if !c.arity(functions["DATETIME_DIFF"], n) {
		return c.nullOf(Number), Number
	}
	unit, ok := c.timeUnit(n, 2, "days")
	if !ok {
		return c.nullOf(Number), Number
	}
	x, y, _, ok := c.datePair(n.args[0], n.args[1])
	c.failsLike(n, n.args...)
	if !ok {
		return c.nullOf(Number), Number
	}
	return "(" + datetimeDiffExpr(unit, x, y) + ")", Number
}

// datetimeDiffExpr writes the difference of two instants in one unit.
func datetimeDiffExpr(unit, x, y string) string {
	elapsed := "extract(epoch from ((" + x + ")::timestamptz - (" + y + ")::timestamptz))"
	months := "(extract(year from (" + x + ")) * 12 + extract(month from (" + x + ")))" +
		" - (extract(year from (" + y + ")) * 12 + extract(month from (" + y + ")))"
	switch unit {
	case "years":
		return "trunc((" + months + ") / 12)"
	case "quarters":
		return "trunc((" + months + ") / 3)"
	case "months":
		return "(" + months + ")"
	case "weeks":
		return "trunc(" + elapsed + " / 604800)"
	case "days":
		return "trunc(" + elapsed + " / 86400)"
	case "hours":
		return "trunc(" + elapsed + " / 3600)"
	case "minutes":
		return "trunc(" + elapsed + " / 60)"
	default:
		return "trunc(" + elapsed + ")"
	}
}

// datetimeParseCall compiles DATETIME_PARSE(text), which needs the value in the
// formula so it is checked here and can never fail a query.
func datetimeParseCall(c *checker, n *callExpr) (string, Type) {
	if !c.arity(functions["DATETIME_PARSE"], n) {
		return c.nullOf(DateTime), DateTime
	}
	lit, isText := n.args[0].(*stringLit)
	if !isText {
		c.report(n.args[0], "unsupported", "DATETIME_PARSE needs a date written in the formula.",
			"Write it as a text value, such as \"2026-01-31\".")
		return c.nullOf(DateTime), DateTime
	}
	literal := "(" + c.b.Placeholder(lit.value) + "::text)"
	if _, err := time.Parse(time.DateOnly, lit.value); err == nil {
		return c.castLiteral(lit, literal, Date)
	}
	if _, err := time.Parse(time.RFC3339, lit.value); err == nil {
		return c.castLiteral(lit, literal, DateTime)
	}
	c.report(lit, "invalid-value", quoteValue(lit.value)+" is not a date.",
		"Write YYYY-MM-DD for a day, or an ISO 8601 instant with its offset such as \"2026-01-31T09:30:00Z\".")
	return c.nullOf(DateTime), DateTime
}

// timeUnit reads the unit argument of a date function. fallback is the unit
// used when the argument is absent.
func (c *checker) timeUnit(n *callExpr, index int, fallback string) (string, bool) {
	if len(n.args) <= index {
		return fallback, true
	}
	lit, isText := n.args[index].(*stringLit)
	if !isText {
		c.report(n.args[index], "unsupported", "The unit of "+strings.ToUpper(n.name)+" must be written in the formula.",
			"Write it as a text value, such as \"days\" or \"months\".")
		return "", false
	}
	unit, ok := dateUnits[strings.ToLower(strings.TrimSpace(lit.value))]
	if !ok {
		c.report(lit, "invalid-value", quoteValue(lit.value)+" is not a unit of time.",
			"Use years, quarters, months, weeks, days, hours, minutes or seconds.")
		return "", false
	}
	return unit, true
}

// truncUnits spells a unit the way date_trunc wants it, which is singular.
var truncUnits = map[string]string{
	"years": "year", "quarters": "quarter", "months": "month", "weeks": "week",
	"days": "day", "hours": "hour", "minutes": "minute", "seconds": "second",
}

// dateUnits maps the unit names a formula may write to the interval unit they
// mean.
var dateUnits = map[string]string{
	"year": "years", "years": "years",
	"quarter": "quarters", "quarters": "quarters",
	"month": "months", "months": "months",
	"week": "weeks", "weeks": "weeks",
	"day": "days", "days": "days",
	"hour": "hours", "hours": "hours",
	"minute": "minutes", "minutes": "minutes", "mins": "minutes",
	"second": "seconds", "seconds": "seconds", "secs": "seconds",
}
