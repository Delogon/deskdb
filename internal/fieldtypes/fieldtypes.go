// Package fieldtypes is the registry of field types. Each type knows its SQL
// column, how its values look in JSON, how they are validated, compared and
// sorted, and which filter operators it supports.
//
// A new field type is a new Type in the registry. Nothing else in the server
// has to change: tables create the column, records store and query values, and
// the grid renders them, all through this interface.
package fieldtypes

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
)

// ID is the stable name of a field type, as stored in metadata and sent to
// clients.
type ID string

// The field types of the first version.
const (
	Text             ID = "text"
	LongText         ID = "longText"
	Number           ID = "number"
	Checkbox         ID = "checkbox"
	SingleSelect     ID = "singleSelect"
	MultiSelect      ID = "multiSelect"
	Date             ID = "date"
	DateTime         ID = "dateTime"
	URL              ID = "url"
	Email            ID = "email"
	Phone            ID = "phone"
	Rating           ID = "rating"
	Collaborator     ID = "collaborator"
	Attachment       ID = "attachment"
	Link             ID = "link"
	Formula          ID = "formula"
	Lookup           ID = "lookup"
	Rollup           ID = "rollup"
	AutoNumber       ID = "autoNumber"
	CreatedTime      ID = "createdTime"
	LastModifiedTime ID = "lastModifiedTime"
	CreatedBy        ID = "createdBy"
	LastModifiedBy   ID = "lastModifiedBy"
)

// Operator is one comparison in a filter.
type Operator string

// The filter operators. A type supports a subset of these.
const (
	OpEq          Operator = "eq"
	OpNeq         Operator = "neq"
	OpContains    Operator = "contains"
	OpNotContains Operator = "notContains"
	OpIsEmpty     Operator = "isEmpty"
	OpIsNotEmpty  Operator = "isNotEmpty"
	OpGt          Operator = "gt"
	OpGte         Operator = "gte"
	OpLt          Operator = "lt"
	OpLte         Operator = "lte"
)

// SQL comparison symbols of the ordering operators.
var orderSymbols = map[Operator]string{
	OpEq: "=", OpNeq: "<>", OpGt: ">", OpGte: ">=", OpLt: "<", OpLte: "<=",
}

// Type is the behaviour of one field type. Values travel as raw JSON so that
// each type decides how strictly to parse its own: a number, for instance,
// never passes through a float and loses digits.
type Type interface {
	// ID is the stable name of the type.
	ID() ID

	// IsSystem reports a field that is backed by a column every table already
	// has, such as created_at. It owns no column of its own.
	IsSystem() bool

	// Virtual reports a field whose value does not live in a column of the
	// record's own row. A system field reads a column every table already
	// has; a link field keeps its values in the links table.
	Virtual() bool

	// ColumnDefinition is the SQL of the field's column, used by CREATE TABLE
	// and ADD COLUMN. It is empty for a system field. A column that refuses
	// NULL must have a default, because a record is stored without it when
	// the record does not set the field.
	ColumnDefinition(options json.RawMessage) string

	// ValidateOptions checks the options of a new or changed field and
	// returns them in normal form.
	ValidateOptions(raw json.RawMessage) (json.RawMessage, error)

	// Operators lists the filter operators the type supports.
	Operators() []Operator

	// Sortable reports whether rows can be ordered by the field.
	Sortable() bool

	// ReadOnly reports a field whose values a client cannot set through a
	// record write.
	ReadOnly() bool

	// SetByUpload reports a read-only field whose values a client still
	// changes, through an upload of its own (attachments). Such a field is
	// not read-only to a client: the API's readOnly is ReadOnly() and not
	// SetByUpload().
	SetByUpload() bool

	// ValidateValue checks a value sent by a client and returns it in
	// canonical form: "null" for an empty value.
	ValidateValue(options json.RawMessage, value json.RawMessage) (json.RawMessage, error)

	// Param turns a canonical value into what the database driver sends. An
	// empty value becomes NULL, or whatever the column holds instead when it
	// refuses NULL.
	Param(options json.RawMessage, value json.RawMessage) (any, error)

	// Decode turns a value read from the database into canonical JSON.
	Decode(options json.RawMessage, value any) (json.RawMessage, error)

	// SortExpression is the SQL expression that orders and compares rows.
	// col is the quoted column name. The params, if any, must be added to the
	// statement before the expression is used.
	SortExpression(options json.RawMessage, col string) (expr string, params []any)

	// SortParam turns a cursor value (in canonical JSON as Decode produces it)
	// into the database parameter compared against SortExpression. It accepts
	// values of read-only fields, which ValidateValue refuses on writes, and
	// converts values whose SortExpression transforms them (such as select
	// option positions).
	SortParam(options json.RawMessage, value json.RawMessage) (any, error)

	// Filter writes the SQL predicate of one comparison to b.
	Filter(b *sqlbuilder.Builder, options json.RawMessage, col string, op Operator, value json.RawMessage) error
}

// defaultSortParam validates and converts a value for types whose
// SortExpression is the column itself and whose values can be written.
func defaultSortParam(t Type, options, value json.RawMessage) (any, error) {
	canonical, err := t.ValidateValue(options, value)
	if err != nil {
		return nil, err
	}
	return t.Param(options, canonical)
}

// nullJSON is the canonical empty value.
var nullJSON = json.RawMessage(`null`)

// IsNull reports whether a raw JSON value is absent or null.
func IsNull(raw json.RawMessage) bool {
	return len(raw) == 0 || string(raw) == "null"
}

// ParseOperator converts the operator name a client sent.
func ParseOperator(name string) (Operator, error) {
	switch op := Operator(name); op {
	case OpEq, OpNeq, OpContains, OpNotContains, OpIsEmpty, OpIsNotEmpty, OpGt, OpGte, OpLt, OpLte:
		return op, nil
	}
	if op, ok := parseGraphOperator(name); ok { // M7-D05: link_graph.go
		return op, nil
	}
	return "", kernel.Invalid(fmt.Sprintf("Unknown filter operator %q.", name))
}

// Registry holds the known field types.
type Registry struct {
	types map[ID]Type
	order []ID
}

// NewRegistry returns a registry with every built-in field type.
func NewRegistry() *Registry {
	r := &Registry{types: map[ID]Type{}}
	for _, t := range []Type{
		textType{newBase(Text, true), textKindPlain},
		textType{newBase(LongText, true), textKindLong},
		textType{newBase(Email, true), textKindEmail},
		textType{newBase(URL, true), textKindURL},
		newPhoneType(),
		newNumberType(),
		newRatingType(),
		newCheckboxType(),
		newSingleSelectType(),
		newMultiSelectType(),
		newDateType(),
		newDateTimeType(),
		newCollaboratorType(),
		newAttachmentType(),
		newLinkType(),
		newFormulaType(),
		newLookupType(),
		newRollupType(),
		newAutoNumberType(),
		newSystemTimeType(CreatedTime),
		newSystemTimeType(LastModifiedTime),
		newSystemUserType(CreatedBy),
		newSystemUserType(LastModifiedBy),
		newReferenceType(), // M7-D07
	} {
		r.Register(t)
	}
	return r
}

// builtin is the registry of the built-in types, for code that answers a
// question about a type without a registry at hand (Builtin).
var builtin = NewRegistry()

// Builtin returns the built-in type with the id. A type registered later on
// some registry (a test's own type) is not among them.
func Builtin(id ID) (Type, bool) { return builtin.Get(id) }

// Register adds a type. Registering an ID twice panics, because it would make
// stored fields ambiguous. It is called at start, never from a request.
func (r *Registry) Register(t Type) {
	if _, dup := r.types[t.ID()]; dup {
		panic("fieldtypes: type registered twice: " + t.ID())
	}
	r.types[t.ID()] = t
	r.order = append(r.order, t.ID())
}

// Get returns the type with the given ID.
func (r *Registry) Get(id ID) (Type, bool) {
	t, ok := r.types[id]
	return t, ok
}

// All returns every type, in a stable order.
func (r *Registry) All() []Type {
	out := make([]Type, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, r.types[id])
	}
	return out
}

// CanChange reports whether a field may switch from one type to another
// without losing a single value. Every other change is refused: it will be
// offered as a conversion with a preview in a later milestone.
func CanChange(from, to ID) bool {
	return from == to || (isFreeText(from) && isFreeText(to))
}

// isFreeText reports the types that store their value as plain text and put no
// extra condition on it beyond one the new type also checks.
func isFreeText(id ID) bool {
	return id == Text || id == LongText || id == Email || id == URL
}

// base supplies the behaviour most types share.
type base struct {
	id        ID
	sortable  bool
	operators []Operator
}

func newBase(id ID, sortable bool) base {
	return base{id: id, sortable: sortable, operators: []Operator{OpEq, OpNeq, OpIsEmpty, OpIsNotEmpty}}
}

func (t base) ID() ID         { return t.id }
func (t base) IsSystem() bool { return false }
func (t base) Virtual() bool  { return false }
func (t base) ValidateOptions(json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}
func (t base) Operators() []Operator { return t.operators }
func (t base) Sortable() bool        { return t.sortable }
func (t base) ReadOnly() bool        { return false }
func (t base) SetByUpload() bool     { return false }
func (t base) SortExpression(_ json.RawMessage, col string) (string, []any) {
	return col, nil
}

// decodeOptions unmarshals options, treating an absent value as empty.
func decodeOptions(raw json.RawMessage, into any) error {
	if IsNull(raw) {
		return nil
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return kernel.Invalid("The field options are not valid.")
	}
	return nil
}

// rawString reads a JSON string. The second result is false for any other value.
func rawString(raw json.RawMessage) (string, bool) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

func invalid(format string, args ...any) error {
	return kernel.Invalid(fmt.Sprintf(format, args...))
}

// stripNUL removes the one byte PostgreSQL cannot store in text.
func stripNUL(s string) string {
	if !strings.ContainsRune(s, 0) {
		return s
	}
	return strings.ReplaceAll(s, "\x00", "")
}

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
