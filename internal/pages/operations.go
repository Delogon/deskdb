package pages

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
)

// MaxOperations bounds the operations of one update.
const MaxOperations = 200

// The kinds of Operation.
const (
	OpAdd          = "add"
	OpMove         = "move"
	OpRemove       = "remove"
	OpSet          = "set"
	OpSetVariables = "setVariables"
)

// Operation is one step of a change to a document. The steps run in order,
// and only what they lead to is checked, so blocks may trade places.
type Operation struct {
	Op        string          `json:"op" enum:"add,move,remove,set,setVariables" desc:"add puts block on the page. move gives blockId a new x, y, w or h. remove takes blockId away. set changes properties of blockId. setVariables replaces the page's variables."`
	Block     *Block          `json:"block,omitempty" desc:"For add. An empty id gets the next free one."`
	BlockID   string          `json:"blockId,omitempty" desc:"For move, remove and set."`
	X         *int            `json:"x,omitempty"`
	Y         *int            `json:"y,omitempty"`
	W         *int            `json:"w,omitempty"`
	H         *int            `json:"h,omitempty"`
	Props     json.RawMessage `json:"props,omitempty" desc:"For set: the properties to change. Others stay; null removes one."`
	Variables []Variable      `json:"variables,omitempty" desc:"For setVariables: all variables of the page."`
}

// Apply returns the document after the operations. A step that cannot run is a
// problem and is left out, so that one answer names everything.
func Apply(doc Document, ops []Operation) (Document, []Problem) {
	doc.Blocks = slices.Clone(doc.Blocks)
	var problems []Problem
	for i, op := range ops {
		bad := func(blockID, format string, args ...any) {
			problems = append(problems, Problem{BlockID: blockID, Path: fmt.Sprintf("operations[%d]", i), Code: CodeOperation,
				Message: fmt.Sprintf("Operation %d (%s): ", i+1, op.Op) + fmt.Sprintf(format, args...)})
		}
		switch op.Op {
		case OpAdd:
			if op.Block == nil {
				bad("", "it needs the block to add.")
				continue
			}
			b := *op.Block
			if b.ID == "" {
				b.ID = freeID(doc.Blocks)
			}
			doc.Blocks = append(doc.Blocks, b)
			continue
		case OpSetVariables:
			doc.Variables = op.Variables
			continue
		case OpMove, OpRemove, OpSet:
		default:
			bad("", "there is no such operation. Use add, move, remove, set or setVariables.")
			continue
		}
		at := slices.IndexFunc(doc.Blocks, func(b Block) bool { return b.ID == op.BlockID })
		if at < 0 {
			bad(op.BlockID, "the page has no block %q.", op.BlockID)
			continue
		}
		b := &doc.Blocks[at]
		switch op.Op {
		case OpRemove:
			doc.Blocks = slices.Delete(doc.Blocks, at, at+1)
		case OpMove:
			moved := false
			for _, m := range []struct {
				to   *int
				from *int
			}{{op.X, &b.X}, {op.Y, &b.Y}, {op.W, &b.W}, {op.H, &b.H}} {
				if m.to != nil {
					*m.from, moved = *m.to, true
				}
			}
			if !moved {
				bad(op.BlockID, "it needs x, y, w or h.")
			}
		case OpSet:
			props, err := mergeProps(b.Props, op.Props)
			if err != nil {
				bad(op.BlockID, "props must be an object with the properties to change.")
				continue
			}
			b.Props = props
		}
	}
	return doc, problems
}

// mergeProps puts the properties of change into props; null removes one.
func mergeProps(props, change json.RawMessage) (json.RawMessage, error) {
	var set map[string]json.RawMessage
	if err := json.Unmarshal(change, &set); err != nil || set == nil {
		return nil, fmt.Errorf("pages: not an object: %w", err)
	}
	merged := map[string]json.RawMessage{}
	if len(props) > 0 {
		if err := json.Unmarshal(props, &merged); err != nil || merged == nil {
			merged = map[string]json.RawMessage{}
		}
	}
	for name, value := range set {
		if bytes.Equal(value, []byte("null")) {
			delete(merged, name)
		} else {
			merged[name] = value
		}
	}
	return json.Marshal(merged)
}

// freeID is the next free id of the form b1.
func freeID(blocks []Block) string {
	next := 1
	for _, b := range blocks {
		if len(b.ID) > 1 && b.ID[0] == 'b' {
			if n, err := strconv.Atoi(b.ID[1:]); err == nil && n >= next && n < 1_000_000_000 {
				next = n + 1
			}
		}
	}
	return "b" + strconv.Itoa(next)
}

// normalize brings a document into the form it is stored in: every block has
// an id, blocks are in reading order, and the props are written the way their
// type writes them, so that an id has one spelling everywhere.
func normalize(doc Document) Document {
	doc.Blocks = append([]Block{}, doc.Blocks...)
	for i := range doc.Blocks {
		b := &doc.Blocks[i]
		if b.ID == "" {
			b.ID = freeID(doc.Blocks)
		}
		if len(b.Props) == 0 {
			b.Props = json.RawMessage("{}")
		}
		if t, ok := TypeOf(b.Type); ok && len(missing(t, b.Props)) == 0 {
			if props, err := t.Decode(b.Props); err == nil {
				if raw, err := json.Marshal(props); err == nil {
					b.Props = raw
				}
			}
		}
	}
	slices.SortStableFunc(doc.Blocks, func(a, b Block) int {
		if a.Y != b.Y {
			return a.Y - b.Y
		}
		return a.X - b.X
	})
	return doc
}
