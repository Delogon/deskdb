package pages

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/toolschema"
)

// Schema is what a document is checked against: the live tables of the page's
// base, and which views, automations and pages exist in it. It has every
// table, whoever asks; what a person may see is decided when data is read.
type Schema struct {
	BaseID uuid.UUID
	Tables map[uuid.UUID]tables.Table
	// Views maps a shared view to its table.
	Views       map[uuid.UUID]uuid.UUID
	Automations map[uuid.UUID]bool
	Pages       map[uuid.UUID]bool
	// CheckQuery compiles a filter or an order the way a view does and says
	// what is wrong with it. Nil: they are not checked.
	CheckQuery func(t tables.Table, sorts []api.Sort, filter *api.Filter) error
}

// Check is what a block's Validate gets. The ids in tagged properties,
// filters and orders are checked before it runs, so it looks only at what is
// special to the block. It runs also when one of those ids is not good: Field
// then says so, and a block need not report it again.
type Check struct {
	Schema    *Schema
	Block     Block
	Variables map[string]Variable // the built-in ones included
	problems  []Problem
}

// Add reports a problem with a property. path is relative to props.
func (c *Check) Add(path, code, format string, args ...any) {
	if path != "" {
		path = "props." + path
	}
	c.problems = append(c.problems, Problem{
		BlockID: c.Block.ID, Path: path, Code: code,
		Message: fmt.Sprintf("Block %s (%s): ", c.Block.ID, c.Block.Type) + fmt.Sprintf(format, args...),
	})
}

// Field returns a field of a table of the base.
func (c *Check) Field(tableID, fieldID uuid.UUID) (tables.Field, bool) {
	t, ok := c.Schema.Tables[tableID]
	if !ok {
		return tables.Field{}, false
	}
	return t.Field(fieldID)
}

// Type is a kind of block, as the registry holds it.
type Type struct {
	Name string
	// Summary is one line on what the block is for, for people and agents.
	Summary string
	// Example is the props of a small, realistic block.
	Example any
	// Schema is the JSON Schema of the props.
	Schema map[string]any

	newProps func() any
	validate func(*Check, any)
	data     func(context.Context, DataRequest, any) (any, error)
}

// HasData reports whether the page data endpoint resolves the block.
func (t Type) HasData() bool { return t.data != nil }

// Def defines a kind of block whose props are a P.
type Def[P any] struct {
	Name, Summary string
	Example       P
	// Validate looks at what the tags of P cannot say. Nil: nothing more.
	Validate func(*Check, P)
	// Data resolves the block for the person who looks. Nil: the block has no
	// data of its own.
	Data func(context.Context, DataRequest, P) (any, error)
}

var registry = map[string]Type{}

// Define registers a kind of block. Call it from an init function.
func Define[P any](d Def[P]) {
	if _, dup := registry[d.Name]; dup {
		panic("pages: block " + d.Name + " is defined twice")
	}
	var zero P
	t := Type{
		Name: d.Name, Summary: d.Summary, Example: d.Example, Schema: toolschema.Of(zero),
		newProps: func() any { return new(P) },
	}
	if d.Validate != nil {
		t.validate = func(c *Check, p any) { d.Validate(c, *p.(*P)) }
	}
	if d.Data != nil {
		t.data = func(ctx context.Context, r DataRequest, p any) (any, error) { return d.Data(ctx, r, *p.(*P)) }
	}
	registry[d.Name] = t
}

// Types lists every kind of block by name.
func Types() []Type {
	out := make([]Type, 0, len(registry))
	for _, t := range registry {
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b Type) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// TypeOf returns a kind of block.
func TypeOf(name string) (Type, bool) {
	t, ok := registry[name]
	return t, ok
}

// Decode reads a block's props into the type's struct (a pointer to it). A
// property the block does not have is an error, so that a typing mistake is
// not dropped in silence.
func (t Type) Decode(raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	p := t.newProps()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	dec.UseNumber() // a number in a filter stays as it was written
	if err := dec.Decode(p); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected text after the properties")
	}
	return p, nil
}

// ErrNotAvailable is what a block's Data returns when the person may not see
// what the block shows, or when it is gone. Both look the same on purpose.
var ErrNotAvailable = errors.New("pages: not available")

// DataRequest is what a block's Data gets. Everything it reads must go
// through services that apply the rights of Viewer.
type DataRequest struct {
	Viewer Viewer
	Block  Block
	// Vars are the values of the page's variables, checked against their
	// types, the built-in ones included. An unset variable is absent.
	Vars Values
	// Cursor continues a list.
	Cursor string
	// Services reads records and views. The page data endpoint sets it.
	Services DataServices
}
