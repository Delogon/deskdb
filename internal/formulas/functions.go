package formulas

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// paramKind is the type of argument a function expects.
type paramKind int

const (
	paramText paramKind = iota
	paramNumber
	paramBoolean
	// paramDateLike accepts a date or a date and time.
	paramDateLike
	// paramDateTime accepts a date and time only, because the function reads
	// its time of day.
	paramDateTime
)

// want is the type an argument of this kind must have, or Invalid when either
// date type is accepted as it is.
func (k paramKind) want() Type {
	switch k {
	case paramText:
		return Text
	case paramNumber:
		return Number
	case paramBoolean:
		return Boolean
	case paramDateTime:
		return DateTime
	default:
		return Invalid
	}
}

// blankType is the type a blank argument of this kind is cast to, so an
// untyped NULL never reaches PostgreSQL.
func (k paramKind) blankType() Type {
	switch k {
	case paramText:
		return Text
	case paramNumber:
		return Number
	case paramBoolean:
		return Boolean
	default:
		return DateTime
	}
}

// functionDef is one entry of the allow-list. Only the entries of this list
// can reach a statement: a name in the source text is a key into it, never SQL.
type functionDef struct {
	// name is the canonical name, used in diagnostics.
	name string
	// params are the parameters of the fixed part.
	params []paramKind
	// variadic repeats the last of params for the arguments beyond it.
	variadic bool
	// minArgs is the smallest number of arguments accepted.
	minArgs int
	// maxArgs is the largest number of arguments, for the functions whose
	// signature does not say, such as the ones with optional arguments.
	maxArgs int
	// returns is the result type, for a function whose result does not depend
	// on its arguments.
	returns Type
	// emit writes the SQL of a call from the SQL of its arguments. It is used
	// for the functions whose signature is enough to compile them.
	emit func(a []string) string
	// special checks and emits a function whose argument rules or result type
	// depend on the arguments.
	special func(c *checker, n *callExpr) (string, Type)
}

// paramAt returns the kind of the argument at an index.
func (d *functionDef) paramAt(i int) paramKind {
	if i < len(d.params) {
		return d.params[i]
	}
	if d.variadic && len(d.params) > 0 {
		return d.params[len(d.params)-1]
	}
	return paramText
}

// arguments bounds the number of arguments a call may have.
func (d *functionDef) arguments() (min, max int) {
	if d.maxArgs > 0 {
		return d.minArgs, d.maxArgs
	}
	max = len(d.params)
	if d.variadic {
		max = MaxArguments
	}
	min = d.minArgs
	if min == 0 && !d.variadic {
		min = len(d.params)
	}
	return min, max
}

// define registers a function with a fixed signature.
func define(name string, params []paramKind, returns Type, emit func(a []string) string) *functionDef {
	return &functionDef{name: name, params: params, returns: returns, emit: emit}
}

// defineVariadic registers a function whose last parameter repeats.
func defineVariadic(name string, params []paramKind, minArgs int, returns Type, emit func(a []string) string) *functionDef {
	return &functionDef{name: name, params: params, variadic: true, minArgs: minArgs, returns: returns, emit: emit}
}

// defineSpecial registers a function that checks its own arguments.
func defineSpecial(name string, minArgs, maxArgs int, special func(c *checker, n *callExpr) (string, Type)) *functionDef {
	return &functionDef{name: name, minArgs: minArgs, maxArgs: maxArgs, special: special}
}

// defineGuarded registers a function with a fixed signature that also decides,
// from its arguments, where it fails on data.
func defineGuarded(name string, params []paramKind, special func(c *checker, n *callExpr) (string, Type)) *functionDef {
	return &functionDef{name: name, params: params, special: special}
}

// functions is the allow-list. Every name a formula may call is here, with the
// SQL it compiles to; a name that is not here is a diagnostic.
var functions map[string]*functionDef

// init fills the allow-list. It fills a variable declared beside the code that
// reads it, because a definition refers to the checker that reads the list.
func init() {
	functions = map[string]*functionDef{
		// --------------------------------------------------------------- text
		"CONCATENATE": defineSpecial("CONCATENATE", 1, MaxArguments, concatCall),
		"FIND": define("FIND", []paramKind{paramText, paramText}, Number,
			func(a []string) string { return "(position((" + a[0] + ") in (" + a[1] + ")))::numeric" }),
		"LEFT": define("LEFT", []paramKind{paramText, paramNumber}, Text,
			func(a []string) string { return "left((" + a[0] + "), (" + a[1] + ")::int)" }),
		"LEN": define("LEN", []paramKind{paramText}, Number,
			func(a []string) string { return "(length(" + a[0] + "))::numeric" }),
		"LOWER": define("LOWER", []paramKind{paramText}, Text,
			func(a []string) string { return "lower(" + a[0] + ")" }),
		"MID": define("MID", []paramKind{paramText, paramNumber, paramNumber}, Text,
			func(a []string) string { return "substr((" + a[0] + "), (" + a[1] + ")::int, (" + a[2] + ")::int)" }),
		"REGEX_EXTRACT": defineSpecial("REGEX_EXTRACT", 2, 3, regexExtractCall),
		"REGEX_MATCH":   defineSpecial("REGEX_MATCH", 2, 2, regexMatchCall),
		"REGEX_REPLACE": defineSpecial("REGEX_REPLACE", 3, 3, regexReplaceCall),
		"REPT": define("REPT", []paramKind{paramText, paramNumber}, Text,
			func(a []string) string { return "repeat((" + a[0] + "), (" + a[1] + ")::int)" }),
		"RIGHT": define("RIGHT", []paramKind{paramText, paramNumber}, Text,
			func(a []string) string { return "right((" + a[0] + "), (" + a[1] + ")::int)" }),
		"SEARCH": define("SEARCH", []paramKind{paramText, paramText}, Number,
			func(a []string) string { return "(position(lower(" + a[0] + ") in lower(" + a[1] + ")))::numeric" }),
		"SUBSTITUTE": define("SUBSTITUTE", []paramKind{paramText, paramText, paramText}, Text,
			func(a []string) string { return "replace((" + a[0] + "), (" + a[1] + "), (" + a[2] + "))" }),
		"T": defineSpecial("T", 1, 1, toTextCall),
		"TRIM": define("TRIM", []paramKind{paramText}, Text,
			func(a []string) string { return "btrim(" + a[0] + ")" }),
		"UPPER": define("UPPER", []paramKind{paramText}, Text,
			func(a []string) string { return "upper(" + a[0] + ")" }),

		// -------------------------------------------------------------- logic
		"AND": defineSpecial("AND", 1, MaxArguments, andCall),
		"BLANK": define("BLANK", nil, Blank,
			func([]string) string { return "NULL" }),
		"IF":      defineSpecial("IF", 3, 3, ifCall),
		"ISBLANK": defineSpecial("ISBLANK", 1, 1, isBlankCall),
		"NOT":     defineSpecial("NOT", 1, 1, notCall),
		"OR":      defineSpecial("OR", 1, MaxArguments, orCall),
		"SWITCH":  defineSpecial("SWITCH", 3, MaxArguments, switchCall),

		// ------------------------------------------------------------- number
		"ABS": define("ABS", []paramKind{paramNumber}, Number,
			func(a []string) string { return "abs(" + a[0] + ")" }),
		"CEILING": define("CEILING", []paramKind{paramNumber}, Number,
			func(a []string) string { return "ceil(" + a[0] + ")" }),
		"FLOOR": define("FLOOR", []paramKind{paramNumber}, Number,
			func(a []string) string { return "floor(" + a[0] + ")" }),
		"INT": define("INT", []paramKind{paramNumber}, Number,
			func(a []string) string { return "trunc(" + a[0] + ")" }),
		"MAX": defineVariadic("MAX", []paramKind{paramNumber}, 1, Number,
			func(a []string) string { return "greatest(" + strings.Join(a, ", ") + ")" }),
		"MIN": defineVariadic("MIN", []paramKind{paramNumber}, 1, Number,
			func(a []string) string { return "least(" + strings.Join(a, ", ") + ")" }),
		"MOD":       defineGuarded("MOD", []paramKind{paramNumber, paramNumber}, modCall),
		"POWER":     defineGuarded("POWER", []paramKind{paramNumber, paramNumber}, powerCall),
		"ROUND":     defineSpecial("ROUND", 1, 2, roundCall),
		"ROUNDDOWN": defineSpecial("ROUNDDOWN", 1, 2, roundDownCall),
		"ROUNDUP":   defineSpecial("ROUNDUP", 1, 2, roundUpCall),
		"SQRT":      defineGuarded("SQRT", []paramKind{paramNumber}, sqrtCall),

		// --------------------------------------------------------------- date
		"DATEADD":        defineSpecial("DATEADD", 3, 3, dateAddCall),
		"DATETIME_DIFF":  defineSpecial("DATETIME_DIFF", 3, 3, datetimeDiffCall),
		"DATETIME_PARSE": defineSpecial("DATETIME_PARSE", 1, 1, datetimeParseCall),
		"DAY": define("DAY", []paramKind{paramDateLike}, Number,
			func(a []string) string { return "(extract(day from " + a[0] + "))::numeric" }),
		"HOUR": define("HOUR", []paramKind{paramDateTime}, Number,
			func(a []string) string { return "(extract(hour from " + a[0] + "))::numeric" }),
		"IS_AFTER":  defineSpecial("IS_AFTER", 2, 2, dateComparisonCall("IS_AFTER", ">")),
		"IS_BEFORE": defineSpecial("IS_BEFORE", 2, 2, dateComparisonCall("IS_BEFORE", "<")),
		"IS_SAME":   defineSpecial("IS_SAME", 2, 3, isSameCall),
		"MINUTE": define("MINUTE", []paramKind{paramDateTime}, Number,
			func(a []string) string { return "(extract(minute from " + a[0] + "))::numeric" }),
		"MONTH": define("MONTH", []paramKind{paramDateLike}, Number,
			func(a []string) string { return "(extract(month from " + a[0] + "))::numeric" }),
		"NOW": define("NOW", nil, DateTime,
			func([]string) string { return "now()" }),
		"SECOND": define("SECOND", []paramKind{paramDateTime}, Number,
			func(a []string) string { return "(trunc(extract(second from " + a[0] + ")))::numeric" }),
		"TODAY": define("TODAY", nil, Date,
			func([]string) string { return "CURRENT_DATE" }),
		"WEEKDAY": define("WEEKDAY", []paramKind{paramDateLike}, Number,
			func(a []string) string { return "(extract(dow from " + a[0] + "))::numeric" }),
		"YEAR": define("YEAR", []paramKind{paramDateLike}, Number,
			func(a []string) string { return "(extract(year from " + a[0] + "))::numeric" }),
	}
}

// --------------------------------------------------------------- checking

// call checks a call: it looks the name up in the allow-list, checks the number
// of arguments and compiles it.
func (c *checker) call(n *callExpr) (string, Type) {
	def, ok := functions[strings.ToUpper(n.name)]
	if !ok {
		c.report(n, "unknown-function", "There is no function called "+quoteValue(n.name)+".",
			unknownFunctionHint(n.name))
		return "NULL", Invalid
	}
	if def.special != nil {
		return def.special(c, n)
	}
	return c.plainCall(def, n)
}

// plainCall compiles a function whose signature is enough. It fails on data
// exactly where one of its arguments does.
func (c *checker) plainCall(def *functionDef, n *callExpr) (string, Type) {
	args, ok := c.arguments(def, n)
	if !ok {
		return c.nullOf(def.returns), def.returns
	}
	c.failsLike(n, n.args...)
	return "(" + def.emit(args) + ")", def.returns
}

// arguments checks a call's arity and its arguments' types, and returns the
// SQL of each argument, coerced to what its parameter takes. ok is false only
// for a call with the wrong number of arguments: a type problem is reported
// and its argument keeps a blank of the type the parameter takes.
func (c *checker) arguments(def *functionDef, n *callExpr) ([]string, bool) {
	if !c.arity(def, n) {
		return nil, false
	}
	args := make([]string, len(n.args))
	for i, arg := range n.args {
		kind := def.paramAt(i)
		sql, typ := c.expr(arg, kind.want())
		if !c.requireKind(kind, arg, typ) {
			args[i] = c.nullOf(kind.blankType())
			continue
		}
		switch {
		case typ == Blank:
			args[i] = c.coerce(arg, sql, typ, kind.blankType())
		case kind.want() != Invalid:
			args[i] = c.coerce(arg, sql, typ, kind.want())
		case typ == Untyped:
			// A text literal where a date is expected becomes a date and
			// time, checked here so it cannot fail at run time.
			args[i] = c.coerce(arg, sql, typ, kind.blankType())
		default:
			args[i] = sql
		}
	}
	return args, true
}

// requireKind reports an argument whose type a parameter does not accept.
func (c *checker) requireKind(kind paramKind, n node, t Type) bool {
	switch t {
	case Blank, Invalid:
		return true
	}
	switch kind {
	case paramText:
		if t == Text || t == Untyped {
			return true
		}
		c.report(n, "type", "A "+t.String()+" value cannot be used as text.",
			"Wrap it in T(...) to turn it into text, for example T({Price}).")
	case paramNumber:
		if t == Number {
			return true
		}
		c.report(n, "type", "A "+t.String()+" value cannot be used as a number.", hintFor(Number))
	case paramBoolean:
		if t == Boolean {
			return true
		}
		c.report(n, "type", "A "+t.String()+" value cannot be used as a condition.", hintFor(Boolean))
	case paramDateLike:
		if t == Date || t == DateTime {
			return true
		}
		c.report(n, "type", "A "+t.String()+" value cannot be used as a date.", hintFor(Date))
	case paramDateTime:
		if t == DateTime {
			return true
		}
		if t == Date {
			c.report(n, "type", "A date has no time of day, so this function cannot read it.",
				"Use a date and time field, such as a created time.")
			return false
		}
		c.report(n, "type", "A "+t.String()+" value cannot be used as a date and time.", hintFor(DateTime))
	}
	return false
}

// arity reports a call with the wrong number of arguments.
func (c *checker) arity(def *functionDef, n *callExpr) bool {
	min, max := def.arguments()
	if len(n.args) >= min && len(n.args) <= max {
		return true
	}
	var want string
	switch {
	case min == 0 && max == 0:
		want = "no arguments"
	case max == MaxArguments && min <= 1:
		want = "at least one argument"
	case max == MaxArguments:
		want = "at least " + argumentsText(min)
	case min == max:
		want = "exactly " + argumentsText(min)
	default:
		want = argumentsText(min) + " or " + argumentsText(max)
	}
	given := "the call has " + argumentsText(len(n.args))
	if len(n.args) == 0 {
		given = "the call has no arguments"
	}
	c.report(n, "arity", def.name+" takes "+want+", but "+given+".", "")
	return false
}

// argumentsText renders a number of arguments.
func argumentsText(n int) string {
	if n == 1 {
		return "1 argument"
	}
	return strconv.Itoa(n) + " arguments"
}

// unknownFunctionHint suggests the supported name a typed name is closest to.
func unknownFunctionHint(name string) string {
	upper := strings.ToUpper(name)
	best := ""
	for known := range functions {
		if strings.HasPrefix(known, upper) || strings.HasPrefix(upper, known) {
			if best == "" || len(known) < len(best) {
				best = known
			}
		}
	}
	if best != "" {
		return "Did you mean " + best + "?"
	}
	return "The supported functions are listed in docs/formulas.md."
}

// --------------------------------------------------------------- specials

// ifCall compiles IF(condition, then, otherwise).
func ifCall(c *checker, n *callExpr) (string, Type) {
	if !c.arity(functions["IF"], n) {
		return c.nullOf(Text), Text
	}
	cond, ct := c.expr(n.args[0], Boolean)
	if !c.requireBooleanAt(n.args[0], ct) {
		return c.nullOf(Text), Text
	}
	thenSQL, thenType := c.expr(n.args[1], Invalid)
	elseSQL, elseType := c.expr(n.args[2], Invalid)
	branch, ok := c.unify(n.args[1], n.args[2], thenType, elseType)
	if !ok {
		return c.nullOf(Text), Text
	}
	thenSQL = c.coerce(n.args[1], thenSQL, thenType, branch)
	elseSQL = c.coerce(n.args[2], elseSQL, elseType, branch)
	if branch == Blank || branch == Untyped || branch == Invalid {
		// A branch without a type of its own still compiles; text is the
		// friendliest result.
		branch = Text
	}
	// The failure follows the evaluation: the condition's, or that of the
	// branch that was chosen. A branch that was not chosen cannot fail the
	// formula.
	c.coalesce(n, c.failed(n.args[0]), c.chosen(n.args[1], n.args[2], cond))
	return "(CASE WHEN (" + cond + ") THEN (" + thenSQL + ") ELSE (" + elseSQL + ") END)", branch
}

// switchCall compiles SWITCH(value, case, result, ..., [otherwise]).
func switchCall(c *checker, n *callExpr) (string, Type) {
	if !c.arity(functions["SWITCH"], n) {
		return c.nullOf(Text), Text
	}
	value, valueType := c.expr(n.args[0], Invalid)
	rest := n.args[1:]
	pairs := len(rest) / 2
	hasDefault := len(rest)%2 == 1

	cases := make([]string, 0, pairs)
	branchNodes := make([]node, 0, pairs)
	branchSQLs := make([]string, 0, pairs)
	branchTypes := make([]Type, 0, pairs)
	var result Type
	var resultNode node

	for i := 0; i < pairs; i++ {
		caseNode, branchNode := rest[2*i], rest[2*i+1]
		caseSQL, caseType := c.expr(caseNode, Invalid)
		if unified, ok := c.unify(n.args[0], caseNode, valueType, caseType); ok {
			value = c.coerce(n.args[0], value, valueType, unified)
			valueType = unified
			caseSQL = c.coerce(caseNode, caseSQL, caseType, unified)
		}
		branchSQL, branchType := c.expr(branchNode, Invalid)
		if resultNode == nil {
			resultNode, result = branchNode, branchType
		} else if unified, ok := c.unify(resultNode, branchNode, result, branchType); ok {
			result = unified
		}
		cases = append(cases, caseSQL)
		branchNodes = append(branchNodes, branchNode)
		branchSQLs = append(branchSQLs, branchSQL)
		branchTypes = append(branchTypes, branchType)
	}

	var defaultNode node
	var defaultSQL string
	var defaultType Type
	if hasDefault {
		defaultNode = rest[len(rest)-1]
		defaultSQL, defaultType = c.expr(defaultNode, Invalid)
		if unified, ok := c.unify(resultNode, defaultNode, result, defaultType); ok {
			result = unified
		}
	}
	if result == Blank || result == Untyped || result == Invalid {
		result = Text
	}

	var b strings.Builder
	b.WriteString("(CASE (" + value + ")")
	for i := range cases {
		b.WriteString(" WHEN ")
		b.WriteString(cases[i])
		b.WriteString(" THEN (")
		b.WriteString(c.coerce(branchNodes[i], branchSQLs[i], branchTypes[i], result))
		b.WriteString(")")
	}
	b.WriteString(" ELSE ")
	if hasDefault {
		b.WriteString("(" + c.coerce(defaultNode, defaultSQL, defaultType, result) + ")")
	} else {
		b.WriteString(c.nullOf(result))
	}
	b.WriteString(" END)")

	// Evaluate case failures and matches in order so an earlier match skips
	// both the expressions and the results of subsequent cases.
	var chosen strings.Builder
	chosen.WriteString("CASE")
	canFail := c.failed(defaultNode) != NoFailure
	for i, caseSQL := range cases {
		if failure := c.failed(rest[2*i]); failure != NoFailure {
			chosen.WriteString(" WHEN (" + caseSQL + ") IS NULL AND (" + failure + ") IS NOT NULL THEN (" + failure + ")")
			canFail = true
		}
		failure := c.failed(branchNodes[i])
		chosen.WriteString(" WHEN (" + value + ") = (" + caseSQL + ") THEN " + failure)
		canFail = canFail || failure != NoFailure
	}
	chosen.WriteString(" ELSE " + c.failed(defaultNode) + " END")
	if canFail {
		c.coalesce(n, c.failed(n.args[0]), chosen.String())
	} else {
		c.failsLike(n, n.args[0])
	}
	return b.String(), result
}

// andCall compiles AND(a, b, ...).
func andCall(c *checker, n *callExpr) (string, Type) { return c.junction(n, " AND ") }

// orCall compiles OR(a, b, ...).
func orCall(c *checker, n *callExpr) (string, Type) { return c.junction(n, " OR ") }

// junction compiles AND and OR, which differ only in how they join.
func (c *checker) junction(n *callExpr, join string) (string, Type) {
	if !c.arity(functions[strings.ToUpper(n.name)], n) {
		return c.nullOf(Boolean), Boolean
	}
	args := make([]string, len(n.args))
	ok := true
	for i, arg := range n.args {
		sql, typ := c.expr(arg, Boolean)
		if !c.requireBooleanAt(arg, typ) {
			ok = false
		}
		args[i] = "(" + sql + ")"
	}
	c.failsLike(n, n.args...)
	if !ok {
		return c.nullOf(Boolean), Boolean
	}
	return "(" + strings.Join(args, join) + ")", Boolean
}

// notCall compiles NOT(condition).
func notCall(c *checker, n *callExpr) (string, Type) {
	if !c.arity(functions["NOT"], n) {
		return c.nullOf(Boolean), Boolean
	}
	sql, typ := c.expr(n.args[0], Boolean)
	c.failsLike(n, n.args...)
	if !c.requireBooleanAt(n.args[0], typ) {
		return c.nullOf(Boolean), Boolean
	}
	return "(NOT (" + sql + "))", Boolean
}

// isBlankCall compiles ISBLANK(value).
func isBlankCall(c *checker, n *callExpr) (string, Type) {
	if !c.arity(functions["ISBLANK"], n) {
		return c.nullOf(Boolean), Boolean
	}
	sql, _ := c.expr(n.args[0], Invalid)
	c.failsLike(n, n.args...)
	return "((" + sql + ") IS NULL)", Boolean
}

// concatCall compiles CONCATENATE(a, b, ...), which joins the text of its
// arguments and ignores blanks.
func concatCall(c *checker, n *callExpr) (string, Type) {
	if !c.arity(functions["CONCATENATE"], n) {
		return c.nullOf(Text), Text
	}
	args := make([]string, len(n.args))
	for i, arg := range n.args {
		sql, typ := c.expr(arg, Invalid)
		args[i] = c.textOf(arg, sql, typ)
	}
	c.failsLike(n, n.args...)
	return "(concat(" + strings.Join(args, ", ") + "))", Text
}

// textOf turns a value into its text form, the way T does, with empty text for
// a blank.
func (c *checker) textOf(n node, sql string, typ Type) string {
	switch typ {
	case Untyped, Invalid:
		return sql
	case Blank:
		return "''"
	case Date:
		return "COALESCE(to_char(" + sql + ", 'YYYY-MM-DD'), '')"
	case DateTime:
		return "COALESCE(to_char((" + sql + ") AT TIME ZONE 'UTC', 'YYYY-MM-DD\"T\"HH24:MI:SS\"Z\"'), '')"
	case Boolean, Number, Text:
		return "COALESCE((" + sql + ")::text, '')"
	default:
		c.report(n, "unsupported", "This value cannot be turned into text.", "")
		return "''"
	}
}

// toTextCall compiles T(value): the text of a value, and empty text for a
// blank.
func toTextCall(c *checker, n *callExpr) (string, Type) {
	if !c.arity(functions["T"], n) {
		return c.nullOf(Text), Text
	}
	sql, typ := c.expr(n.args[0], Invalid)
	c.failsLike(n, n.args...)
	if typ == Untyped {
		return sql, Text
	}
	return "(" + c.textOf(n.args[0], sql, typ) + ")", Text
}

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

// regexMatchCall compiles REGEX_MATCH(text, pattern).
func regexMatchCall(c *checker, n *callExpr) (string, Type) {
	if !c.arity(functions["REGEX_MATCH"], n) {
		return c.nullOf(Boolean), Boolean
	}
	subject, _ := c.expr(n.args[0], Text)
	c.failsLike(n, n.args...)
	pattern, _, ok := c.pattern(n.args[1])
	if !ok {
		return c.nullOf(Boolean), Boolean
	}
	return "((" + subject + ") ~ " + c.patternSQL(pattern) + ")", Boolean
}

// regexExtractCall compiles REGEX_EXTRACT(text, pattern[, group]): the first
// match, or the capturing group its index names.
func regexExtractCall(c *checker, n *callExpr) (string, Type) {
	if !c.arity(functions["REGEX_EXTRACT"], n) {
		return c.nullOf(Text), Text
	}
	subject, _ := c.expr(n.args[0], Text)
	c.failsLike(n, n.args...)
	pattern, groups, ok := c.pattern(n.args[1])
	if !ok {
		return c.nullOf(Text), Text
	}
	whole := pattern
	if groups > 0 {
		// regexp_match returns the capturing groups when the pattern has any,
		// so the whole match is wrapped in a group of its own.
		whole = "(" + pattern + ")"
	}
	group := 0
	if len(n.args) == 3 {
		index, written, whole := literalCount(n.args[2])
		switch {
		case !written:
			c.report(n.args[2], "unsupported", "The group of REGEX_EXTRACT must be a whole number written in the formula.",
				"Write the number of the capturing group, with 0 for the whole match.")
			return c.nullOf(Text), Text
		case !whole || index < 0 || index > groups:
			c.report(n.args[2], "invalid-value", "REGEX_EXTRACT names a group the pattern does not have.",
				"The pattern has "+strconv.Itoa(groups)+" capturing groups; write a number from 0 to "+strconv.Itoa(groups)+".")
			return c.nullOf(Text), Text
		}
		group = index
	}
	if group == 0 {
		return "((regexp_match((" + subject + "), " + c.patternSQL(whole) + "))[1])", Text
	}
	return "((regexp_match((" + subject + "), " + c.patternSQL(pattern) + "))[" + strconv.Itoa(group) + "])", Text
}

// regexReplaceCall compiles REGEX_REPLACE(text, pattern, replacement).
func regexReplaceCall(c *checker, n *callExpr) (string, Type) {
	if !c.arity(functions["REGEX_REPLACE"], n) {
		return c.nullOf(Text), Text
	}
	subject, _ := c.expr(n.args[0], Text)
	c.failsLike(n, n.args...)
	pattern, groups, ok := c.pattern(n.args[1])
	if !ok {
		return c.nullOf(Text), Text
	}
	// The pattern's parameter is reserved before the replacement's, so the
	// placeholders follow the order of the statement.
	patternSQL := c.patternSQL(pattern)
	replacement, ok := n.args[2].(*stringLit)
	if !ok {
		c.report(n.args[2], "unsupported", "The replacement of REGEX_REPLACE must be written in the formula.",
			"Write the replacement as a text value, such as \"-\".")
		return c.nullOf(Text), Text
	}
	if group, ok := badBackReference(replacement.value, groups); !ok {
		c.report(replacement, "invalid-value", "The replacement of REGEX_REPLACE refers to \\"+group+", which the pattern does not have.",
			"The pattern has "+strconv.Itoa(groups)+" capturing groups.")
		return c.nullOf(Text), Text
	}
	value, _ := c.expr(replacement, Text)
	return "(regexp_replace((" + subject + "), " + patternSQL + ", (" + value + "), 'g'))", Text
}

// pattern checks that an argument is a regular expression written in the
// formula. A pattern taken from a field would let one row break the query for
// every row, so it is refused; a pattern that is not a valid expression is a
// diagnostic here rather than an error at run time.
func (c *checker) pattern(n node) (value string, groups int, ok bool) {
	lit, isText := n.(*stringLit)
	if !isText {
		c.report(n, "unsupported", "A regular expression must be written in the formula.",
			"A pattern from a field could make the whole query fail; write it as a text value instead.")
		return "", 0, false
	}
	re, err := regexp.Compile(lit.value)
	if err != nil {
		c.report(lit, "invalid-value", quoteValue(lit.value)+" is not a valid regular expression.",
			"Patterns use the extended syntax PostgreSQL understands; lookahead and backreferences are not supported in a pattern.")
		return "", 0, false
	}
	return lit.value, re.NumSubexp(), true
}

// patternSQL writes a pattern as a parameter, which is the only place a
// pattern reaches a statement.
func (c *checker) patternSQL(pattern string) string {
	return "(" + c.b.Placeholder(pattern) + "::text)"
}

// badBackReference reports a \n in a replacement that the pattern has no group
// for. PostgreSQL would fail the query at run time over it.
func badBackReference(replacement string, groups int) (string, bool) {
	for i := 0; i+1 < len(replacement); i++ {
		if replacement[i] != '\\' {
			continue
		}
		ch := replacement[i+1]
		i++
		if ch < '1' || ch > '9' {
			continue
		}
		if int(ch-'0') > groups {
			return string(ch), false
		}
	}
	return "", true
}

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
