package formulas

import (
	"strings"
	"unicode/utf8"
)

// tokenKind is the kind of a lexical token.
type tokenKind int

const (
	tokenEOF tokenKind = iota
	// tokenNumber is a decimal number, kept as written.
	tokenNumber
	// tokenString is a string literal, decoded.
	tokenString
	// tokenField is a reference to a field, without its braces.
	tokenField
	// tokenName is a function name or a keyword.
	tokenName
	// tokenOperator is one operator, such as "+" or "<=".
	tokenOperator
	tokenLParen
	tokenRParen
	tokenComma
)

// token is one lexical unit and the byte offsets it spans.
type token struct {
	kind tokenKind
	// text is the source text of a name or an operator, the digits of a
	// number, or the decoded value of a string or a field reference.
	text  string
	start int
	end   int
}

// lex splits a formula into tokens. It stops at the first problem, which
// describes the text it could not read.
func lex(source string) ([]token, *syntaxProblem) {
	tokens := make([]token, 0, 16)
	offset := 0
	for {
		offset = skipSpace(source, offset)
		if offset >= len(source) {
			tokens = append(tokens, token{kind: tokenEOF, start: len(source), end: len(source)})
			return tokens, nil
		}
		start := offset
		switch ch := source[offset]; {
		case ch >= '0' && ch <= '9':
			number, next := scanNumber(source, offset)
			if problem := checkNumber(source, start, next); problem != nil {
				return nil, problem
			}
			tokens = append(tokens, token{kind: tokenNumber, text: number, start: start, end: next})
			offset = next
		case ch == '"' || ch == '\'':
			value, next, problem := scanString(source, offset)
			if problem != nil {
				return nil, problem
			}
			tokens = append(tokens, token{kind: tokenString, text: value, start: start, end: next})
			offset = next
		case ch == '{':
			reference, next, problem := scanField(source, offset)
			if problem != nil {
				return nil, problem
			}
			tokens = append(tokens, token{kind: tokenField, text: reference, start: start, end: next})
			offset = next
		case isNameStart(ch):
			next := offset + 1
			for next < len(source) && isNamePart(source[next]) {
				next++
			}
			tokens = append(tokens, token{kind: tokenName, text: source[start:next], start: start, end: next})
			offset = next
		case ch == '(':
			tokens = append(tokens, token{kind: tokenLParen, text: "(", start: start, end: start + 1})
			offset = start + 1
		case ch == ')':
			tokens = append(tokens, token{kind: tokenRParen, text: ")", start: start, end: start + 1})
			offset = start + 1
		case ch == ',':
			tokens = append(tokens, token{kind: tokenComma, text: ",", start: start, end: start + 1})
			offset = start + 1
		case strings.IndexByte("+-*/%&<>=!", ch) >= 0:
			operator, next, problem := scanOperator(source, offset)
			if problem != nil {
				return nil, problem
			}
			tokens = append(tokens, token{kind: tokenOperator, text: operator, start: start, end: next})
			offset = next
		default:
			ch, _ := utf8.DecodeRuneInString(source[offset:])
			return nil, &syntaxProblem{
				start:   start,
				end:     start + utf8.RuneLen(ch),
				message: "The formula contains a character that has no meaning here: " + quoteRune(ch) + ".",
				hint:    "Names, numbers, text in double quotes, {field references} and operators are allowed.",
			}
		}
	}
}

// skipSpace moves past spaces, tabs and newlines. A newline is allowed so a
// long formula can be laid out over several lines.
func skipSpace(source string, offset int) int {
	for offset < len(source) {
		switch source[offset] {
		case ' ', '\t', '\n', '\r':
			offset++
		default:
			return offset
		}
	}
	return offset
}

// scanNumber reads a decimal number: digits, an optional fraction and an
// optional exponent. The text is kept as written, so no digit is lost.
func scanNumber(source string, offset int) (string, int) {
	i := offset
	for i < len(source) && source[i] >= '0' && source[i] <= '9' {
		i++
	}
	if i < len(source) && source[i] == '.' {
		i++
		for i < len(source) && source[i] >= '0' && source[i] <= '9' {
			i++
		}
	}
	if i < len(source) && (source[i] == 'e' || source[i] == 'E') {
		next := i + 1
		if next < len(source) && (source[next] == '+' || source[next] == '-') {
			next++
		}
		if next < len(source) && source[next] >= '0' && source[next] <= '9' {
			for next < len(source) && source[next] >= '0' && source[next] <= '9' {
				next++
			}
			i = next
		}
	}
	return source[offset:i], i
}

// checkNumber rejects a number that is malformed, such as "1." or "1.2.3". A
// digit or a point right after a number belongs to it, so the whole run is
// reported rather than the point on its own.
func checkNumber(source string, start, end int) *syntaxProblem {
	if isDecimalLiteral(source[start:end]) && (end >= len(source) || (source[end] != '.' && source[end] != 'e')) {
		return nil
	}
	for end < len(source) {
		ch := source[end]
		if (ch >= '0' && ch <= '9') || ch == '.' || ch == 'e' || ch == 'E' || ch == '+' || ch == '-' {
			end++
			continue
		}
		break
	}
	return &syntaxProblem{
		start:   start,
		end:     end,
		message: "The formula contains a number that is not written properly: " + source[start:end] + ".",
		hint:    "Write a number as 12, 12.5 or 1.5e3.",
	}
}

// isDecimalLiteral reports whether text is a decimal number PostgreSQL reads
// exactly.
func isDecimalLiteral(text string) bool {
	if text == "" {
		return false
	}
	i := 0
	digits := 0
	for i < len(text) && text[i] >= '0' && text[i] <= '9' {
		i++
		digits++
	}
	if digits == 0 {
		return false
	}
	if i < len(text) && text[i] == '.' {
		i++
		fraction := 0
		for i < len(text) && text[i] >= '0' && text[i] <= '9' {
			i++
			fraction++
		}
		if fraction == 0 {
			return false
		}
	}
	if i < len(text) && (text[i] == 'e' || text[i] == 'E') {
		i++
		if i < len(text) && (text[i] == '+' || text[i] == '-') {
			i++
		}
		exponent := 0
		for i < len(text) && text[i] >= '0' && text[i] <= '9' {
			i++
			exponent++
		}
		if exponent == 0 {
			return false
		}
	}
	return i == len(text)
}

// scanString reads a string literal in double or single quotes. The other
// quote may appear inside unescaped.
func scanString(source string, offset int) (string, int, *syntaxProblem) {
	quote := source[offset]
	var out strings.Builder
	i := offset + 1
	for i < len(source) {
		ch := source[i]
		switch ch {
		case quote:
			return out.String(), i + 1, nil
		case '\\':
			if i+1 >= len(source) {
				return "", 0, &syntaxProblem{
					start:   offset,
					end:     len(source),
					message: "A backslash at the end of a text value escapes nothing.",
					hint:    `Write \\ for a backslash.`,
				}
			}
			escaped := source[i+1]
			switch escaped {
			case '\\', '"', '\'':
				out.WriteByte(escaped)
			case 'n':
				out.WriteByte('\n')
			case 't':
				out.WriteByte('\t')
			case 'r':
				out.WriteByte('\r')
			default:
				r, _ := utf8.DecodeRuneInString(source[i+1:])
				return "", 0, &syntaxProblem{
					start:   i,
					end:     i + 1 + utf8.RuneLen(r),
					message: "The text value contains an unknown escape sequence: \\" + string(r) + ".",
					hint:    `Only \\, \", \', \n, \t and \r are escapes.`,
				}
			}
			i += 2
		default:
			_, size := utf8.DecodeRuneInString(source[i:])
			out.WriteString(source[i : i+size])
			i += size
		}
	}
	return "", 0, &syntaxProblem{
		start:   offset,
		end:     len(source),
		message: "The text value is not closed.",
		hint:    "Add the closing " + string(quote) + ".",
	}
}

// scanField reads a field reference between braces.
func scanField(source string, offset int) (string, int, *syntaxProblem) {
	end := strings.IndexByte(source[offset+1:], '}')
	if end < 0 {
		return "", 0, &syntaxProblem{
			start:   offset,
			end:     len(source),
			message: "The field reference is not closed.",
			hint:    "Add the closing }.",
		}
	}
	end += offset + 1
	reference := trimReference(source[offset+1 : end])
	if reference == "" {
		return "", 0, &syntaxProblem{
			start:   offset,
			end:     end + 1,
			message: "A field reference needs the name or the id of a field.",
			hint:    "Write {Price} or {0192f3c1-8f2e-7c31-9a4d-6c1d1f0b2a11}.",
		}
	}
	if strings.ContainsRune(reference, '{') {
		return "", 0, &syntaxProblem{
			start:   offset,
			end:     end + 1,
			message: "A field reference cannot contain a brace.",
			hint:    "Rename the field, or use a field that has no brace in its name.",
		}
	}
	return reference, end + 1, nil
}

// scanOperator reads one operator.
func scanOperator(source string, offset int) (string, int, *syntaxProblem) {
	rest := source[offset:]
	for _, op := range []string{"<=", ">=", "!=", "<>", "=="} {
		if strings.HasPrefix(rest, op) {
			if op == "==" {
				return "=", offset + 2, nil
			}
			return op, offset + 2, nil
		}
	}
	switch rest[0] {
	case '+', '-', '*', '/', '%', '&', '=', '<', '>':
		return rest[:1], offset + 1, nil
	}
	return "", 0, &syntaxProblem{
		start:   offset,
		end:     offset + 1,
		message: "The operator " + rest[:1] + " is incomplete.",
		hint:    "Write != to compare for inequality; ! has no other meaning.",
	}
}

// isNameStart reports whether ch may start a name.
func isNameStart(ch byte) bool {
	return ch == '_' || (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
}

// isNamePart reports whether ch may continue a name.
func isNamePart(ch byte) bool {
	return isNameStart(ch) || (ch >= '0' && ch <= '9')
}

// quoteRune renders a rune for a diagnostic.
func quoteRune(r rune) string {
	if r == utf8.RuneError {
		return "an invalid byte"
	}
	return "\"" + string(r) + "\""
}
