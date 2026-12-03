package fieldtypes

import (
	"encoding/json"

	"github.com/google/uuid"
)

// FieldRef is how a computed field sees another field of its base while its
// options are prepared or revalidated.
type FieldRef struct {
	ID      uuid.UUID
	TableID uuid.UUID
	Name    string
	Type    ID
	// PhysicalName is the column the field stores its value in, empty for a
	// field that has none. A system field names the column every table has.
	PhysicalName string
	Options      json.RawMessage
}

// Preparer is implemented by a field type whose options name other fields
// and so must be checked against them when the field is created or changed.
//
// tables calls it after ValidateOptions, with the field itself and the other
// live fields of the base, and stores the options it returns. It is how the
// formula type compiles its source against the table and keeps
// Compiled.FieldIDs in its options, which is what Dependencies then reports.
// The fields cover every table of the base, so a lookup can name a field of
// the linked table; a formula keeps the ones whose TableID is self's. The
// error is a kernel error: Invalid refuses the field.
type Preparer interface {
	Prepare(options json.RawMessage, self FieldRef, fields []FieldRef) (json.RawMessage, error)
}

// Dependencies names what a computed field reads, by stable id.
type Dependencies struct {
	// Fields are the fields the value is computed from: the link field a
	// lookup or a rollup reads, the fields a formula references.
	Fields []uuid.UUID
	// Tables are the tables whose records the field reads: the target of a
	// link.
	Tables []uuid.UUID
}

// Dependent is implemented by a field type whose values derive from other
// fields or tables: link, lookup, rollup and formula. The dependency graph
// of a base is built from it (docs/DEPENDENCIES.md), and a change that would
// leave a dependent reading something else is refused.
type Dependent interface {
	// Dependencies lists the stable ids the field with the given validated
	// options reads. It must be deterministic and name only ids that
	// ValidateOptions accepted. The graph deduplicates them and drops a zero
	// id.
	Dependencies(options json.RawMessage) (Dependencies, error)
}

// Revalidator is a Dependent type that can say whether it still computes
// after a field it reads changed.
//
// By default a type change of anything a dependent reads invalidates it,
// and so does a new definition of a computed field it reads. A type that
// implements Revalidator is asked instead, once per direct reader, with its
// own options and FieldRef, the id of the field that changed and the live
// fields of the base with the change applied. A nil error must mean the
// dependent computes exactly as before, including its own result type,
// because nothing rechecks the fields that read it in turn.
type Revalidator interface {
	Revalidate(options json.RawMessage, self FieldRef, changed uuid.UUID, fields []FieldRef) error
}
