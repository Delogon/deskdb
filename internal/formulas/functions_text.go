package formulas

import (
	"regexp"
	"strconv"
	"strings"
)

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
