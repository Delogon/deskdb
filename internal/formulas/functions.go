package formulas

import (
	"strconv"
	"strings"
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
