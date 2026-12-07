package formulas

import "strings"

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
