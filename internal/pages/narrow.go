package pages

import (
	"encoding/json"
	"reflect"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/views"
)

// A document may name a table or a field that is hidden from the person who
// opens the page, and compare a hidden field with a value. As with a saved
// view, that person gets the document without those parts: a block about a
// hidden table keeps its place and nothing else, and a filter loses its
// conditions on hidden fields. The data of a block never depends on this; it
// is read with the person's own rights.

// hiddenIDs are the ids a person may not see in a base.
type hiddenIDs struct {
	fields map[uuid.UUID]bool
	// sources are the hidden tables and the views of them.
	sources map[uuid.UUID]bool
}

func (h hiddenIDs) visible(id uuid.UUID) bool { return !h.fields[id] && !h.sources[id] }

// narrowDocument returns the document without what names a hidden id.
func narrowDocument(doc Document, hidden hiddenIDs) Document {
	blocks := make([]Block, len(doc.Blocks))
	for i, b := range doc.Blocks {
		b.Props = narrowProps(b.Type, b.Props, hidden)
		blocks[i] = b
	}
	doc.Blocks = blocks

	variables := make([]Variable, len(doc.Variables))
	for i, v := range doc.Variables {
		names := false
		WalkRefs(&v, func(r Ref) { names = names || !hidden.visible(*r.ID) })
		if names {
			v.TableID, v.FieldID, v.Default = nil, nil, nil
		}
		variables[i] = v
	}
	doc.Variables = variables
	return doc
}

// tellingTexts are the properties by kind of block that say what the block is
// about as a whole, and go when a part of it is hidden. A list keeps its title:
// it is about the table, which the person sees.
var tellingTexts = map[string][]string{
	"button": {"label", "confirm"},
	"metric": {"label", "compare"},
	"chart":  {"title"},
}

func narrowProps(blockType string, raw json.RawMessage, hidden hiddenIDs) json.RawMessage {
	empty := json.RawMessage("{}")
	var props map[string]any
	if err := kernel.Unmarshal(raw, &props); err != nil {
		return empty
	}
	// A block about a hidden table or view says nothing at all: its label may
	// name what it showed.
	for _, value := range props {
		if text, ok := value.(string); ok {
			if id, err := uuid.Parse(text); err == nil && hidden.sources[id] {
				return empty
			}
		}
	}
	narrowed := views.NarrowConfig(props, hidden.visible)
	// So may the label of a button or a number that sets, counts or adds up
	// something hidden.
	if kept, ok := narrowed.(map[string]any); ok && !reflect.DeepEqual(narrowed, any(props)) {
		for _, name := range tellingTexts[blockType] {
			delete(kept, name)
		}
	}
	out, err := json.Marshal(narrowed)
	if err != nil {
		return empty
	}
	return out
}
