package api

import (
	"encoding/json"
	"maps"
	"reflect"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
)

// PageDataRequest asks for the data of a page's blocks.
type PageDataRequest struct {
	// Variables are the values of the page's variables by name.
	Variables map[string]json.RawMessage `json:"variables,omitempty" doc:"The values of the page's variables by name. null is an unset variable; one that is left out has its default."`
	Blocks    []string                   `json:"blocks,omitempty" maxItems:"40" doc:"The ids of the blocks to answer. Without it, all blocks that have data."`
	Cursors   map[string]string          `json:"cursors,omitempty" doc:"Continues lists: the next of the answer before, by block id."`
}

// PageData is the data of a page's blocks for the person who asks.
type PageData struct {
	Blocks map[string]PageBlockData `json:"blocks" doc:"The answers by block id. Blocks without data of their own, and ids the page does not have, are absent."`
	// IgnoredVariables are the variables whose value was not used.
	IgnoredVariables []string `json:"ignoredVariables,omitempty" doc:"The variables whose given value was not used: it does not fit the variable, or names a record or option that you cannot choose. They count as unset."`
}

// PageBlockData is the answer of one block. What OK brings depends on the
// kind of block and stands next to ok in the JSON.
type PageBlockData struct {
	OK bool
	// Code says why there is no data.
	Code string
	// Message explains the code invalid to people who may edit the page.
	Message string
	// Dropped tells people who may edit the page what the data leaves out.
	Dropped []PageDroppedPart
	Data    map[string]json.RawMessage
}

// PageDroppedPart is a part of a block that cannot be used any more.
type PageDroppedPart struct {
	Part    string    `json:"part" enum:"filter,sort,fields"`
	FieldID uuid.UUID `json:"fieldId"`
}

// MarshalJSON writes the data of the block next to the common properties,
// which it cannot replace.
func (d PageBlockData) MarshalJSON() ([]byte, error) {
	out := make(map[string]any, len(d.Data)+2)
	for key, value := range maps.All(d.Data) {
		out[key] = value
	}
	for _, key := range []string{"code", "message", "dropped"} {
		delete(out, key)
	}
	out["ok"] = d.OK
	if d.Code != "" {
		out["code"] = d.Code
	}
	if d.Message != "" {
		out["message"] = d.Message
	}
	if len(d.Dropped) > 0 {
		out["dropped"] = d.Dropped
	}
	return json.Marshal(out)
}

// Schema describes the JSON for the API description.
func (PageBlockData) Schema(r huma.Registry) *huma.Schema {
	return &huma.Schema{
		Type: huma.TypeObject, AdditionalProperties: true, Required: []string{"ok"},
		Description: "The answer of one block. With ok, the data of the block stands next to it; what it is depends on the kind of block.",
		Properties: map[string]*huma.Schema{
			"ok": {Type: huma.TypeBoolean},
			"code": {Type: huma.TypeString, Enum: []any{"not_available", "timeout", "invalid", "error"},
				Description: "Why there is no data. not_available: you may not see it, or it is gone. timeout: it took too long. invalid: the block does not fit its table."},
			"message": {Type: huma.TypeString, Description: "What is wrong with an invalid block, for people who may edit the page."},
			"dropped": {Type: huma.TypeArray, Items: r.Schema(reflect.TypeFor[PageDroppedPart](), true, "PageDroppedPart"),
				Description: "Parts of the block that its data leaves out because their field is gone or can no longer be used there, for people who may edit the page."},
		},
	}
}
