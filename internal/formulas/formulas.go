// Package formulas parses the formula of a formula field, checks its types and
// compiles it to one PostgreSQL expression.
//
// The package is self-contained: it has no dependency beyond the standard
// library, the SQL builder and kernel errors, and it touches no table, no
// migration and no request. A caller supplies the fields a formula may
// reference; the compiler turns those references into quoted columns and
// reports every field the formula depends on, so dependency tracking and cycle
// detection stay with the caller that owns the metadata.
//
// Three rules keep the generated SQL safe, the same three the rest of the
// server follows:
//
//   - Function and operator names come from the allow-list in this package,
//     never from the source text the user typed.
//   - Every literal becomes a parameter. Nothing the user wrote is formatted
//     into the statement.
//   - A column name comes from the caller's field registry, is quoted with
//     sqlbuilder.Ident and is checked to be a plain identifier.
//
// A compiled formula is one expression with $1..$n placeholders. AppendExpr
// puts it into a statement that already has parameters and renumbers the
// placeholders, so the same compiled result serves a prepared query and, if
// needed, a schema change such as CREATE VIEW or ADD COLUMN ... GENERATED.
//
// The supported functions, and the null, date and evaluation-error semantics
// they follow, are documented in docs/formulas.md.
package formulas

import (
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

// Limits on one formula. They bound the work a request can cause and keep the
// recursive passes well inside the stack.
const (
	// MaxSourceRunes is the longest formula accepted.
	MaxSourceRunes = 4000
	// MaxDepth is the deepest nesting of parentheses and calls accepted.
	MaxDepth = 64
	// MaxArguments bounds the arguments of one call.
	MaxArguments = 32
)

// The types of the language.
//
// Number, Text, Boolean, Date and DateTime are the types a stored field can
// have. Blank is the type of BLANK(): it stands for an empty value, fits
// anywhere and is NULL in SQL. Untyped is the type of a string literal before
// the surrounding expression decides what it is; it never leaves Compile.
type Type int

const (
	// Invalid reports that no type could be determined, because of an error.
	Invalid Type = iota
	// Untyped is a string literal whose type the parent decides.
	Untyped
	// Blank is an empty value.
	Blank
	// Text is text.
	Text
	// Number is an exact decimal number.
	Number
	// Boolean is true or false.
	Boolean
	// Date is a calendar day without a time and without a time zone.
	Date
	// DateTime is an instant, stored with its time zone.
	DateTime
)

// String returns the name of the type as it appears in diagnostics and in the
// documentation.
func (t Type) String() string {
	switch t {
	case Untyped:
		return "text literal"
	case Blank:
		return "blank"
	case Text:
		return "text"
	case Number:
		return "number"
	case Boolean:
		return "boolean"
	case Date:
		return "date"
	case DateTime:
		return "date and time"
	default:
		return "invalid"
	}
}

// describe returns the type as the object of a sentence, such as "a number".
func (t Type) describe() string {
	switch t {
	case Untyped:
		return "a text literal"
	case Blank:
		return "a blank value"
	case Number:
		return "a number"
	default:
		return "a " + t.String()
	}
}

// SQLName is the PostgreSQL type the values of this type are stored and
// computed in. It is empty for a type that has no values of its own.
func (t Type) SQLName() string {
	switch t {
	case Text, Untyped:
		return "text"
	case Number:
		return "numeric"
	case Boolean:
		return "boolean"
	case Date:
		return "date"
	case DateTime:
		return "timestamptz"
	default:
		return ""
	}
}

// Field is one table field a formula may reference.
//
// Column is the physical column name in the table, without quotes: the
// compiler quotes it. A field backed by a column every table already has, such
// as a created-time field, names that column (created_at) and needs nothing
// else.
type Field struct {
	// ID is the stable identifier of the field. It is the identity that
	// dependencies, cycles and permission checks use; a rename never touches
	// it.
	ID uuid.UUID
	// Name is the label of the field, as the user sees it.
	Name string
	// Kind is the type of the field's values: Text, Number, Boolean, Date or
	// DateTime. Any other value makes the field unusable in a formula, and
	// the compiler reports it.
	Kind Type
	// Column is the physical column name, unquoted.
	Column string
	// FailureColumn is the unquoted name of what names the evaluation error
	// of the field's value for a row, in the terms of Compile: a text that is
	// NULL when the value did not fail. It is empty for a field that cannot
	// fail on data. A formula that references a field with a failure column
	// fails where that field does, and its own failure expression names the
	// column where it means the referenced field's failure; the caller puts
	// the referenced formula's expressions in place of both columns.
	FailureColumn string
}

// FieldResolver looks up the field a reference names.
//
// The reference is the text between braces, trimmed: "{Price}" resolves
// "Price". The server decides what a reference may be; accepting both the
// label and the field's ID (so "{0192f3c1-...}" keeps working across a rename)
// is recommended. A resolver must be deterministic: the same reference must
// always name the same field, because the compiler reports one column per
// reference it sees.
type FieldResolver interface {
	// ResolveField returns the field a reference names, or false when the
	// table has no such field.
	ResolveField(reference string) (Field, bool)
}

// ResolverFunc adapts a function to the FieldResolver interface.
type ResolverFunc func(reference string) (Field, bool)

// ResolveField implements FieldResolver.
func (f ResolverFunc) ResolveField(reference string) (Field, bool) { return f(reference) }

// Reference is one field a formula names, as it was written.
type Reference struct {
	// ID is the stable identifier of the field.
	ID uuid.UUID
	// Name is the label of the field.
	Name string
	// Text is the reference as written between the braces.
	Text string
	// Start and End are where the reference, braces included, sits in the
	// source.
	Start Position
	End   Position
}

// Compiled is a formula that passed the parser, the type checker and the SQL
// compiler.
type Compiled struct {
	// Source is the formula as it was given.
	Source string
	// Type is the type of the result.
	Type Type
	// Expr is one PostgreSQL expression with $1..$n placeholders. It is not
	// parenthesised as a whole, so use AppendExpr when embedding it in a
	// larger expression.
	Expr string
	// Failure is one PostgreSQL expression of type text that names the
	// evaluation error the formula hit for a row, as "divisionByZero", and is
	// NULL when it hit none. It shares Expr's placeholders and adds none. It
	// is NoFailure for a formula that cannot fail on data. The value of a row
	// whose failure is not NULL is NULL, but so is the value of a genuine
	// blank: the failure is what tells them apart. A caller that shows a
	// value shows a failure only when the value is NULL, which is also what
	// a filter, a sort, a group, a summary and an export see: a blank.
	Failure string
	// Args holds the value of each placeholder, in order. Numbers travel as
	// the exact decimal text the user wrote, never as a float.
	Args []any
	// FieldIDs lists the fields the formula references, once each, in the
	// order they first appear. It is what dependency tracking and cycle
	// detection need.
	FieldIDs []uuid.UUID
	// References lists every reference with its position, which an editor
	// needs to underline a field and a rename needs to find.
	References []Reference
}

// NoFailure is the failure expression of a formula that cannot fail on data.
const NoFailure = "CAST(NULL AS text)"

// The evaluation errors a formula can hit on data, by code. Every guard in the
// compiler names one of them.
const (
	// FailureDivisionByZero is a division or a remainder by zero.
	FailureDivisionByZero = "divisionByZero"
	// FailureNegativeSquareRoot is the square root of a negative number.
	FailureNegativeSquareRoot = "negativeSquareRoot"
	// FailureInvalidPower is a POWER PostgreSQL cannot represent.
	FailureInvalidPower = "invalidPower"
)

// FailureMessage is the sentence for an evaluation error's code.
func FailureMessage(code string) string {
	switch code {
	case FailureDivisionByZero:
		return "Division by zero."
	case FailureNegativeSquareRoot:
		return "The square root of a negative number."
	case FailureInvalidPower:
		return "POWER has no representable result for these values."
	default:
		return "The formula could not be computed."
	}
}

// SQLType is the PostgreSQL type of the result, for a caller that creates a
// column or a view from the formula.
func (c *Compiled) SQLType() string { return c.Type.SQLName() }

// AppendExpr writes the expression into b, adds its parameters and returns the
// expression text with its placeholders renumbered, so the result can be
// embedded in a statement that already carries parameters.
//
// The returned text is parenthesised, so it can be dropped into any expression
// position without changing how the statement groups.
func (c *Compiled) AppendExpr(b *sqlbuilder.Builder) string {
	offset := b.Len()
	b.Args(c.Args...)
	return "(" + sqlbuilder.Shift(c.Expr, offset) + ")"
}

// AppendFailure writes the failure expression into b, renumbered like
// AppendExpr does. Call it after AppendExpr put the parameters of the same
// compiled formula into b: the failure shares them and adds none.
func (c *Compiled) AppendFailure(b *sqlbuilder.Builder) string {
	if c.Failure == NoFailure {
		return NoFailure
	}
	return "(" + sqlbuilder.Shift(c.Failure, b.Len()-len(c.Args)) + ")"
}

// Position is a place in the source of a formula. An offset is a byte offset;
// a line and a column are counted from one, and a column counts runes.
type Position struct {
	Offset int
	Line   int
	Column int
}

// Diagnostic is one problem with a formula, pointing at the part of the source
// that caused it.
type Diagnostic struct {
	// Code is a stable machine-readable name for the kind of problem:
	// "syntax", "unknown-function", "arity", "type", "unknown-field",
	// "invalid-value", "unsupported" or "limit".
	Code string
	// Message is one sentence for the user, without a position, because the
	// position is in Start and End.
	Message string
	// Hint is a suggestion for fixing it, or empty.
	Hint string
	// Start and End delimit the offending text. End equals Start for an
	// error at a point.
	Start Position
	End   Position
}

// String renders the diagnostic as "line 2, column 5: message".
func (d Diagnostic) String() string {
	return fmt.Sprintf("line %d, column %d: %s", d.Start.Line, d.Start.Column, d.Message)
}

// Error reports one or more diagnostics about a formula. It is the only error
// Compile returns for a formula that does not compile.
type Error struct {
	// Diagnostics are in source order.
	Diagnostics []Diagnostic
}

// Error implements error.
func (e *Error) Error() string {
	if len(e.Diagnostics) == 0 {
		return "the formula is not valid"
	}
	if len(e.Diagnostics) == 1 {
		return "formula " + e.Diagnostics[0].String()
	}
	return fmt.Sprintf("formula %s (and %d more problems)", e.Diagnostics[0].String(), len(e.Diagnostics)-1)
}

// Messages returns the message of every diagnostic with its position in front,
// so a plain-text caller can show them in a list.
func (e *Error) Messages() []string {
	out := make([]string, 0, len(e.Diagnostics))
	for _, d := range e.Diagnostics {
		out = append(out, d.String())
	}
	return out
}

// Codes returns the code of each diagnostic, which is what an API detail list
// is built from.
func (e *Error) Codes() []string {
	out := make([]string, 0, len(e.Diagnostics))
	for _, d := range e.Diagnostics {
		out = append(out, d.Code)
	}
	return out
}

// Compile parses a formula, checks its types and compiles it to one PostgreSQL
// expression.
//
// A nil resolver is allowed: a formula without field references compiles, and
// any reference is reported as an unknown field.
//
// The returned error is an *Error with every problem the checker found, in
// source order. Compile never panics on bad input and never returns a partial
// compiled formula.
func Compile(source string, resolver FieldResolver) (*Compiled, error) {
	return CompileWith(source, resolver, Options{})
}

// Options tune how a formula becomes SQL, without changing what it means.
type Options struct {
	// TextCollation, when set, is the name of the collation that the ordering
	// comparisons of text (<, <=, >, >=) use, so that "Zebra" > "Ärger" is
	// decided by the reader's language and not by the database's default.
	// Equality never uses it. The name must come from pg_collation; it is
	// written as a quoted identifier.
	TextCollation string
}

// CompileWith is Compile with options.
func CompileWith(source string, resolver FieldResolver, opts Options) (*Compiled, error) {
	src := newSource(source)
	if n := len([]rune(source)); n > MaxSourceRunes {
		end := src.position(len(source))
		return nil, &Error{Diagnostics: []Diagnostic{{
			Code:    "limit",
			Message: fmt.Sprintf("The formula is longer than %d characters.", MaxSourceRunes),
			Hint:    "Split it into several formula fields and combine them.",
			Start:   end,
			End:     end,
		}}}
	}

	tokens, problem := lex(source)
	if problem != nil {
		return nil, &Error{Diagnostics: []Diagnostic{src.diagnostic("syntax", *problem)}}
	}
	root, problem := parse(tokens)
	if problem != nil {
		return nil, &Error{Diagnostics: []Diagnostic{src.diagnostic("syntax", *problem)}}
	}

	c := &checker{src: src, resolver: resolver, b: sqlbuilder.New(), failures: map[node]string{}, collation: opts.TextCollation}
	expr, typ := c.expr(root, Invalid)
	if len(c.diagnostics) > 0 {
		sort.SliceStable(c.diagnostics, func(i, j int) bool {
			return c.diagnostics[i].Start.Offset < c.diagnostics[j].Start.Offset
		})
		return nil, &Error{Diagnostics: c.diagnostics}
	}
	// A formula that is only a string literal is text.
	if typ == Untyped {
		typ = Text
	}
	if typ == Invalid || typ == Blank {
		// BLANK() on its own is a blank value; it has no type of its own to
		// store, so it is offered as text.
		typ = Text
	}

	_, args := c.b.Build()
	return &Compiled{
		Source:     source,
		Type:       typ,
		Expr:       expr,
		Failure:    c.failed(root),
		Args:       args,
		FieldIDs:   c.fieldIDs(),
		References: c.references,
	}, nil
}

// Functions returns the names of the supported functions in alphabetical
// order. The list is what an editor offers and what docs/formulas.md must
// document.
func Functions() []string {
	out := make([]string, 0, len(functions))
	for name := range functions {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// source turns byte offsets into positions.
type source struct {
	text string
	// lineStarts holds the offset where each line begins.
	lineStarts []int
}

func newSource(text string) *source {
	starts := []int{0}
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return &source{text: text, lineStarts: starts}
}

// position converts a byte offset to a line and a column.
func (s *source) position(offset int) Position {
	if offset < 0 {
		offset = 0
	}
	if offset > len(s.text) {
		offset = len(s.text)
	}
	line := sort.SearchInts(s.lineStarts, offset+1)
	if line > len(s.lineStarts) {
		line = len(s.lineStarts)
	}
	start := s.lineStarts[line-1]
	column := 1 + len([]rune(s.text[start:offset]))
	return Position{Offset: offset, Line: line, Column: column}
}

// diagnostic turns a problem that spans offsets into a diagnostic.
func (s *source) diagnostic(code string, p syntaxProblem) Diagnostic {
	return Diagnostic{
		Code:    code,
		Message: p.message,
		Hint:    p.hint,
		Start:   s.position(p.start),
		End:     s.position(p.end),
	}
}

// syntaxProblem is a lexical or syntactic problem at a span of the source.
type syntaxProblem struct {
	start   int
	end     int
	message string
	hint    string
}

// trimReference removes the surrounding spaces of a field reference.
func trimReference(text string) string { return strings.TrimSpace(text) }
