// Package traverse answers graph questions over the links of a base: what is
// linked to a record, everything below it, the chain above it, and how two
// records are connected (M7-D05, contracts section 7).
//
// A walk runs over deskdb.links, one indexed query per level of the walk,
// with a set of the records already met (so a loop in the data ends the walk
// at the record it returns to). It is bounded four ways: a depth cap, a cap on
// the records returned, a cap on the links followed from one record, and a
// statement timeout. Permissions are the ones of every other read path: only
// link fields the caller may see are walked, a table the caller may not see
// ends the walk, and labels follow the personal data handling.
package traverse

import "github.com/google/uuid"

// The modes of a walk.
const (
	// ModeNeighbours lists the records within maxDepth links of the start, in
	// the direction asked (both by default).
	ModeNeighbours = "neighbours"
	// ModeSubtree lists everything below the start: along a hierarchy field
	// from parents to children, along another link field in the direction the
	// field points.
	ModeSubtree = "subtree"
	// ModeAncestors lists the chain above the start, the opposite of subtree.
	ModeAncestors = "ancestors"
	// ModePath finds one shortest connection between start and to.
	ModePath = "path"
)

// The directions of a walk, relative to the way a link field points (from the
// record that holds it to the records it names).
const (
	DirectionOut  = "out"
	DirectionIn   = "in"
	DirectionBoth = "both"
)

// Request is a question to ask of the links of a base.
type Request struct {
	Mode         string      `json:"mode" enum:"neighbours,subtree,ancestors,path" doc:"neighbours: records within maxDepth links. subtree: everything below the start. ancestors: the chain above it. path: one shortest connection from start to 'to'."`
	TableID      uuid.UUID   `json:"tableId" doc:"The table of the start records."`
	Start        []uuid.UUID `json:"start" minItems:"1" maxItems:"100" doc:"The records to start from, all of the table tableId. Mode path takes exactly one."`
	To           *uuid.UUID  `json:"to,omitempty" doc:"Mode path only: the record to find a connection to. It may be in any table of the base."`
	LinkFieldIDs []uuid.UUID `json:"linkFieldIds,omitempty" doc:"The link fields to walk. Default: every link field you may see; for subtree and ancestors, the hierarchy fields of the start table when it has any."`
	Direction    string      `json:"direction,omitempty" enum:"out,in,both" doc:"Which way to follow links: out (from the record that holds the field to the records it names), in (the opposite) or both. Default: both for neighbours and path; for subtree and ancestors, the direction that goes down or up the hierarchy."`
	MaxDepth     int         `json:"maxDepth,omitempty" doc:"How many links to follow, at most. Default: 2 for neighbours, the most allowed for the other modes. At most 6, and 12 when every walked field is a hierarchy."`
	Limit        int         `json:"limit,omitempty" doc:"The most records to return. Default 200, at most 2,000 over the API."`
}

// Node is one record the walk reached.
type Node struct {
	ID      uuid.UUID `json:"id"`
	TableID uuid.UUID `json:"tableId"`
	// Label is the record's primary value, or its id when the caller may not
	// see the primary value of the table.
	Label string `json:"label"`
	// Depth is how many links the record is from the start (for path: its
	// place on the path, the start being 0).
	Depth int `json:"depth"`
}

// Edge is one link between two reached records, as stored: From holds the
// link field, To is the record it names.
type Edge struct {
	From    uuid.UUID `json:"from"`
	To      uuid.UUID `json:"to"`
	FieldID uuid.UUID `json:"fieldId"`
}

// Result is the answer to a Request.
type Result struct {
	Nodes []Node `json:"nodes"`
	Edges []Edge `json:"edges"`
	// Truncated says that the answer is not everything the question reaches:
	// a cap cut it, or a table or field you may not see ends the walk. It does
	// not say which.
	Truncated bool `json:"truncated"`
	// Hint says what to narrow when Truncated is set.
	Hint string `json:"hint,omitempty"`
	// Path is the ordered records of a connection (mode path, found).
	Path []uuid.UUID `json:"path,omitempty"`
	// Found is set for mode path only.
	Found *bool `json:"found,omitempty"`
}

// Options are what the caller of the service decides beyond the request.
type Options struct {
	// MaxLimit is the most records the caller may ask for. Zero means the
	// setting traverse.max_nodes.
	MaxLimit int
}

const truncatedHint = "The answer is not complete. Lower maxDepth, name fewer link fields (linkFieldIds), " +
	"start from a record nearer to what you look for, or ask for a smaller limit."
