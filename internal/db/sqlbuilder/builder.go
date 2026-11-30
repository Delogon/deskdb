// Package sqlbuilder assembles SQL from trusted fragments, quoted identifiers
// and parameter placeholders. It is the only place in the server that turns a
// name into SQL text, so three rules hold everywhere else:
//
//   - SQL fragments passed to SQL are constants written by us.
//   - Column and table names come from our own metadata and go through Ident.
//   - Every value goes through Param and is never formatted into the text.
package sqlbuilder

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Builder collects an SQL statement and its parameters.
type Builder struct {
	sql  strings.Builder
	args []any
}

// New returns an empty builder.
func New() *Builder { return &Builder{} }

// SQL appends a fragment of trusted SQL, exactly as given.
func (b *Builder) SQL(fragment string) *Builder {
	b.sql.WriteString(fragment)
	return b
}

// Ident appends a quoted identifier such as "first_name".
func (b *Builder) Ident(name string) *Builder {
	b.sql.WriteString(pgx.Identifier{name}.Sanitize())
	return b
}

// QualIdent appends a quoted, dotted identifier such as "b_abc"."contacts".
func (b *Builder) QualIdent(parts ...string) *Builder {
	b.sql.WriteString(pgx.Identifier(parts).Sanitize())
	return b
}

// Param appends a placeholder for a value and remembers the value.
func (b *Builder) Param(value any) *Builder {
	b.args = append(b.args, value)
	b.sql.WriteString(b.placeholder())
	return b
}

// Placeholder adds a parameter without writing it into the statement, and
// returns the text that refers to it, such as "$3". It is for composing a
// predicate out of parts before the parts are written.
func (b *Builder) Placeholder(value any) string {
	b.args = append(b.args, value)
	return b.placeholder()
}

func (b *Builder) placeholder() string {
	return "$" + strconv.Itoa(len(b.args))
}

// Params appends several placeholders, separated by commas.
func (b *Builder) Params(values ...any) *Builder {
	for i, v := range values {
		if i > 0 {
			b.sql.WriteString(", ")
		}
		b.Param(v)
	}
	return b
}

// Args adds parameters that an embedded expression refers to.
func (b *Builder) Args(values ...any) *Builder {
	b.args = append(b.args, values...)
	return b
}

// Len returns the number of parameters added so far.
func (b *Builder) Len() int { return len(b.args) }

// Build returns the statement text and its parameters.
func (b *Builder) Build() (string, []any) {
	return b.sql.String(), b.args
}

// Text returns the statement text of a statement that has no parameters, such
// as DDL. It panics when parameters were added, because a caller would then
// lose them.
func (b *Builder) Text() string {
	if len(b.args) > 0 {
		panic("sqlbuilder: Text called on a statement with parameters; use Build")
	}
	return b.sql.String()
}

// placeholderPattern matches a parameter reference in a statement.
var placeholderPattern = regexp.MustCompile(`\$(\d+)`)

// Shift renumbers the parameter references of an expression so it can be
// embedded in a statement that already has offset parameters. The expressions
// this is used on are built by this server and contain no string literals or
// comments, where a "$" would not be a parameter.
func Shift(expr string, offset int) string {
	if offset == 0 || !strings.Contains(expr, "$") {
		return expr
	}
	return placeholderPattern.ReplaceAllStringFunc(expr, func(ref string) string {
		n, err := strconv.Atoi(ref[1:])
		if err != nil {
			return ref
		}
		return "$" + strconv.Itoa(n+offset)
	})
}

// And joins predicates with AND, parenthesising each. An empty list yields a
// predicate that is always true.
func And(predicates []string) string {
	if len(predicates) == 0 {
		return "TRUE"
	}
	return "(" + strings.Join(predicates, ") AND (") + ")"
}

// Or joins predicates with OR, parenthesising each.
func Or(predicates []string) string {
	if len(predicates) == 0 {
		return "FALSE"
	}
	return "(" + strings.Join(predicates, ") OR (") + ")"
}
