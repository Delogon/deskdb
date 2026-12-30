package api

import "encoding/json"

// PageDataRequest asks for the data of a page's blocks.
type PageDataRequest struct {
	// Variables are the values of the page's variables by name.
	Variables map[string]json.RawMessage `json:"variables,omitempty" doc:"The values of the page's variables by name. null is an unset variable; one that is left out has its default."`
	Blocks    []string                   `json:"blocks,omitempty" maxItems:"40" doc:"The ids of the blocks to answer. Without it, all blocks that have data."`
	Cursors   map[string]string          `json:"cursors,omitempty" doc:"Continues lists: the next of the answer before, by block id."`
}
