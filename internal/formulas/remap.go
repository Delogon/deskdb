package formulas

import (
	"fmt"
	"github.com/google/uuid"
	"strings"
)

// RemapReferences rewrites field tokens while preserving literals and other text.
func RemapReferences(source string, ids map[uuid.UUID]uuid.UUID) (string, error) {
	tokens, problem := lex(source)
	if problem != nil {
		return "", fmt.Errorf("invalid formula: %s", problem.message)
	}
	var result strings.Builder
	offset := 0
	for _, token := range tokens {
		if token.kind != tokenField {
			continue
		}
		id, err := uuid.Parse(token.text)
		if err != nil {
			continue
		}
		mapped, ok := ids[id]
		if !ok {
			continue
		}
		result.WriteString(source[offset:token.start])
		result.WriteByte('{')
		result.WriteString(mapped.String())
		result.WriteByte('}')
		offset = token.end
	}
	if offset == 0 {
		return source, nil
	}
	result.WriteString(source[offset:])
	return result.String(), nil
}

// References lists what a formula's field references name, in the order they
// are written and with repeats: the text between the braces, which is a field
// id or, in a formula that was never prepared, a field name. It is how
// anything that reads a formula before it is compiled, as a template import
// does, learns which fields it needs, without trusting the field ids stored
// next to it. A formula that cannot be read is refused.
func References(source string) ([]string, error) {
	tokens, problem := lex(source)
	if problem != nil {
		return nil, fmt.Errorf("invalid formula: %s", problem.message)
	}
	var out []string
	for _, token := range tokens {
		if token.kind == tokenField {
			out = append(out, token.text)
		}
	}
	return out, nil
}
