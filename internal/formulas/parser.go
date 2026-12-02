package formulas

import (
	"strconv"
	"strings"
)

// parser turns tokens into a syntax tree. It is a recursive descent parser with
// one function per precedence level, so the grammar below is also the shape of
// the code:
//
//	expression     := comparison
//	comparison     := concatenation [ compareOp concatenation ]
//	concatenation  := additive { "&" additive }
//	additive       := multiplicative { ("+" | "-") multiplicative }
//	multiplicative := unary { ("*" | "/" | "%") unary }
//	unary          := ("-" | "+") unary | primary
//	primary        := number | text | field | TRUE | FALSE | name "(" [args] ")" | "(" expression ")"
type parser struct {
	tokens []token
	index  int
	depth  int
}

// parse builds the syntax tree of a formula.
func parse(tokens []token) (node, *syntaxProblem) {
	p := &parser{tokens: tokens}
	root, problem := p.expression()
	if problem != nil {
		return nil, problem
	}
	if tok := p.peek(); tok.kind != tokenEOF {
		return nil, &syntaxProblem{
			start:   tok.start,
			end:     tok.end,
			message: "The formula continues after a complete expression: " + describeToken(tok) + ".",
			hint:    "Leave one expression, or join two with an operator such as & or +.",
		}
	}
	return root, nil
}

func (p *parser) peek() token { return p.tokens[p.index] }

// advance consumes the current token.
func (p *parser) advance() token {
	tok := p.tokens[p.index]
	if tok.kind != tokenEOF {
		p.index++
	}
	return tok
}

// accept consumes the current token when it is the given operator.
func (p *parser) acceptOperator(ops ...string) (token, bool) {
	tok := p.peek()
	if tok.kind != tokenOperator {
		return token{}, false
	}
	for _, op := range ops {
		if tok.text == op {
			return p.advance(), true
		}
	}
	return token{}, false
}

// expression parses a whole expression.
func (p *parser) expression() (node, *syntaxProblem) {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > MaxDepth {
		tok := p.peek()
		return nil, &syntaxProblem{
			start:   tok.start,
			end:     tok.end,
			message: "The formula is nested too deeply.",
			hint:    "Split it into several formulas, or flatten the parentheses.",
		}
	}
	return p.comparison()
}

// comparison parses at most one comparison, because a chained comparison such
// as a < b < c almost always means something else.
func (p *parser) comparison() (node, *syntaxProblem) {
	left, problem := p.concatenation()
	if problem != nil {
		return nil, problem
	}
	op, ok := p.acceptOperator("=", "!=", "<>", "<", "<=", ">", ">=")
	if !ok {
		return left, nil
	}
	right, problem := p.concatenation()
	if problem != nil {
		return nil, problem
	}
	if tok := p.peek(); tok.kind == tokenOperator && isComparison(tok.text) {
		return nil, &syntaxProblem{
			start:   tok.start,
			end:     tok.end,
			message: "A formula cannot chain comparisons.",
			hint:    "Write AND(a < b, b < c) instead of a < b < c.",
		}
	}
	start, _ := left.bounds()
	_, end := right.bounds()
	return &binaryExpr{span: span{start: start, end: end}, op: op.text, x: left, y: right}, nil
}

// concatenation parses "&", which joins text.
func (p *parser) concatenation() (node, *syntaxProblem) {
	return p.binaryLevel(p.additive, map[string]string{"&": "&"})
}

// additive parses "+" and "-".
func (p *parser) additive() (node, *syntaxProblem) {
	return p.binaryLevel(p.multiplicative, map[string]string{"+": "+", "-": "-"})
}

// multiplicative parses "*", "/" and "%".
func (p *parser) multiplicative() (node, *syntaxProblem) {
	return p.binaryLevel(p.unary, map[string]string{"*": "*", "/": "/", "%": "%"})
}

// binaryLevel parses a left-associative run of operators of one level.
func (p *parser) binaryLevel(next func() (node, *syntaxProblem), ops map[string]string) (node, *syntaxProblem) {
	left, problem := next()
	if problem != nil {
		return nil, problem
	}
	for {
		tok, ok := p.acceptOperator(keysOf(ops)...)
		if !ok {
			return left, nil
		}
		right, problem := next()
		if problem != nil {
			return nil, problem
		}
		start, _ := left.bounds()
		_, end := right.bounds()
		left = &binaryExpr{span: span{start: start, end: end}, op: ops[tok.text], x: left, y: right}
	}
}

// unary parses a leading sign.
func (p *parser) unary() (node, *syntaxProblem) {
	if tok, ok := p.acceptOperator("-", "+"); ok {
		operand, problem := p.unary()
		if problem != nil {
			return nil, problem
		}
		_, end := operand.bounds()
		return &unaryExpr{span: span{start: tok.start, end: end}, op: tok.text, x: operand}, nil
	}
	return p.primary()
}

// primary parses a value, a field reference, a call or a parenthesised
// expression.
func (p *parser) primary() (node, *syntaxProblem) {
	tok := p.peek()
	switch tok.kind {
	case tokenNumber:
		p.advance()
		return &numberLit{span: span{start: tok.start, end: tok.end}, text: tok.text}, nil
	case tokenString:
		p.advance()
		return &stringLit{span: span{start: tok.start, end: tok.end}, value: tok.text}, nil
	case tokenField:
		p.advance()
		return &fieldRef{span: span{start: tok.start, end: tok.end}, reference: tok.text}, nil
	case tokenLParen:
		p.advance()
		inner, problem := p.expression()
		if problem != nil {
			return nil, problem
		}
		closing := p.peek()
		if closing.kind != tokenRParen {
			return nil, &syntaxProblem{
				start:   closing.start,
				end:     closing.end,
				message: "A parenthesis is not closed.",
				hint:    "Add the closing ).",
			}
		}
		p.advance()
		return inner, nil
	case tokenName:
		return p.name()
	case tokenEOF:
		return nil, &syntaxProblem{
			start:   tok.start,
			end:     tok.end,
			message: "The formula ends where a value is expected.",
			hint:    "Add a value, a field reference such as {Price}, or a call such as TODAY().",
		}
	default:
		return nil, &syntaxProblem{
			start:   tok.start,
			end:     tok.end,
			message: "The formula contains " + describeToken(tok) + " where a value is expected.",
			hint:    "Add a value, a field reference such as {Price}, or a call such as TODAY().",
		}
	}
}

// name parses a keyword or a call.
func (p *parser) name() (node, *syntaxProblem) {
	tok := p.advance()
	switch strings.ToUpper(tok.text) {
	case "TRUE", "FALSE":
		if p.peek().kind == tokenLParen {
			return nil, &syntaxProblem{
				start:   tok.start,
				end:     p.peek().end,
				message: tok.text + " is a value, not a function.",
				hint:    "Write " + strings.ToUpper(tok.text) + " without parentheses.",
			}
		}
		return &boolLit{span: span{start: tok.start, end: tok.end}, value: strings.EqualFold(tok.text, "TRUE")}, nil
	}
	if p.peek().kind != tokenLParen {
		return nil, &syntaxProblem{
			start:   tok.start,
			end:     tok.end,
			message: "The formula contains a name that is not a call: " + tok.text + ".",
			hint:    "A function is written with parentheses, such as " + strings.ToUpper(tok.text) + "().",
		}
	}
	p.advance() // the "("
	args := make([]node, 0, 2)
	if p.peek().kind == tokenRParen {
		closing := p.advance()
		return &callExpr{span: span{start: tok.start, end: closing.end}, name: tok.text}, nil
	}
	for {
		arg, problem := p.expression()
		if problem != nil {
			return nil, problem
		}
		args = append(args, arg)
		if len(args) > MaxArguments {
			return nil, &syntaxProblem{
				start:   tok.start,
				end:     tok.end,
				message: "A call has too many arguments.",
				hint:    "At most " + strconv.Itoa(MaxArguments) + " arguments are allowed.",
			}
		}
		if p.peek().kind == tokenComma {
			p.advance()
			continue
		}
		break
	}
	closing := p.peek()
	if closing.kind != tokenRParen {
		return nil, &syntaxProblem{
			start:   closing.start,
			end:     closing.end,
			message: "The arguments of " + tok.text + " are not closed.",
			hint:    "Add the closing ).",
		}
	}
	p.advance()
	return &callExpr{span: span{start: tok.start, end: closing.end}, name: tok.text, args: args}, nil
}

// describeToken names a token in a diagnostic.
func describeToken(tok token) string {
	switch tok.kind {
	case tokenEOF:
		return "the end of the formula"
	case tokenNumber:
		return "the number " + tok.text
	case tokenString:
		return "a text value"
	case tokenField:
		return "the field reference {" + tok.text + "}"
	case tokenName:
		return "the name " + tok.text
	case tokenOperator:
		return "the operator " + tok.text
	case tokenLParen:
		return "an opening parenthesis"
	case tokenRParen:
		return "a closing parenthesis"
	case tokenComma:
		return "a comma"
	default:
		return "an unexpected token"
	}
}

// isComparison reports whether an operator compares.
func isComparison(op string) bool {
	switch op {
	case "=", "!=", "<>", "<", "<=", ">", ">=":
		return true
	default:
		return false
	}
}

// keysOf returns the operator names of a level, for acceptOperator.
func keysOf(ops map[string]string) []string {
	out := make([]string, 0, len(ops))
	for op := range ops {
		out = append(out, op)
	}
	return out
}
