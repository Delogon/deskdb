// Package pages holds the pages of a base: documents made of blocks that show
// and change records with the rights of whoever looks at them.
//
// A page is data, never code. This file has the document, block.go the block
// interface and the registry, refs.go what a document refers to. The blocks
// themselves are in internal/pages/blocks, one file each.
//
// Two rules hold everywhere. A page grants nothing: every block reads and
// writes through the services that views use, as the person who looks. And a
// document names tables, fields, views, automations and pages by id only, in
// properties tagged `ref`, so that checking, copying, naming and picking them
// work the same for every block.
package pages

import (
	"encoding/json"
	"regexp"

	"github.com/google/uuid"
)

// The limits of a document.
const (
	DocumentVersion = 1
	GridColumns     = 12
	MaxBlocks       = 40
	MaxVariables    = 20
	MaxHeight       = 40
	MaxRow          = 1000
	// MaxDocumentBytes bounds a document as JSON.
	MaxDocumentBytes = 64 << 10
)

// Document is what a page shows.
type Document struct {
	Version   int        `json:"version" desc:"Always 1."`
	Variables []Variable `json:"variables,omitempty" desc:"Values that blocks set and other blocks use, such as a chosen status."`
	Blocks    []Block    `json:"blocks" nullable:"false" desc:"The blocks, at most 40."`
}

// The types of a page variable.
const (
	VarText      = "text"
	VarNumber    = "number"
	VarCheckbox  = "checkbox"
	VarDate      = "date"
	VarDateRange = "dateRange"
	VarSelect    = "select"
	VarPerson    = "person"
	VarRecord    = "record"
)

// Variable is a named value of one visit to a page. Unset, a filter condition
// that uses it matches everything.
type Variable struct {
	Name    string          `json:"name" desc:"A short name: a letter, then letters, digits or _. me, today and now are taken."`
	Type    string          `json:"type" enum:"text,number,checkbox,date,dateRange,select,person,record"`
	FieldID *uuid.UUID      `json:"fieldId,omitempty" ref:"field" of:"tableId" desc:"The select field whose options it takes. Needs tableId."`
	TableID *uuid.UUID      `json:"tableId,omitempty" ref:"table" desc:"The table of a record variable, or of fieldId."`
	Default json.RawMessage `json:"default,omitempty" of:"fieldId" desc:"The value when the page opens, in the form of its type: text, a number, true or false, a date such as 2026-01-31, a dateRange such as {\"from\": \"2026-01-01\", \"to\": \"2026-01-31\"}, option ids, or the id of a member or record. A person may also be \"me\", whoever looks."`
}

// The variables every page has.
const (
	VarMe    = "me"    // the user id of whoever looks
	VarToday = "today" // the date in the workspace's time zone
	VarNow   = "now"
)

// BuiltinVariables maps the variables every page has to their types.
var BuiltinVariables = map[string]string{VarMe: VarPerson, VarToday: VarDate, VarNow: VarDate}

// Block is one block on the grid: 12 columns wide, rows of 48 px.
type Block struct {
	ID    string          `json:"id" desc:"Unique in the page: a letter, then up to 15 letters or digits, such as b1."`
	Type  string          `json:"type" desc:"The kind of block."`
	X     int             `json:"x" min:"0" max:"11"`
	Y     int             `json:"y" min:"0" max:"1000"`
	W     int             `json:"w" min:"1" max:"12"`
	H     int             `json:"h" min:"1" max:"40"`
	Props json.RawMessage `json:"props" desc:"The properties of this kind of block."`
}

var (
	blockIDPattern  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{0,15}$`)
	variablePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,31}$`)
)

// overlaps reports whether two blocks share a cell.
func overlaps(a, b Block) bool {
	return a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H
}

// Problem is one thing that is wrong with a document. Message is a whole
// sentence that names the block and says what would fix it; the API, the MCP
// tools and the editor all show it. Code is stable.
type Problem struct {
	BlockID string `json:"blockId,omitempty"`
	// Path is the property, such as "props.fieldIds[2]" or "x".
	Path    string `json:"path,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// The codes of a Problem.
const (
	CodeVersion          = "version"
	CodeTooLarge         = "too_large"
	CodeTooManyBlocks    = "too_many_blocks"
	CodeTooManyVariables = "too_many_variables"
	CodeBlockID          = "block_id"
	CodeUnknownBlock     = "unknown_block"
	CodeProps            = "props"
	CodeGrid             = "grid"
	CodeOverlap          = "overlap"
	CodeVarName          = "var_name"
	CodeVarType          = "var_type"
	CodeVarDefault       = "var_default"
	CodeVarUndefined     = "var_undefined"
	CodeUnknownTable     = "unknown_table"
	CodeUnknownField     = "unknown_field"
	CodeUnknownView      = "unknown_view"
	CodeUnknownAuto      = "unknown_automation"
	CodeUnknownPage      = "unknown_page"
	CodeFieldType        = "field_type"
	CodeBadValue         = "bad_value"
	CodeFieldRequired    = "field_required"
	CodeFilter           = "filter"
	CodeOperation        = "operation"
	CodeInvalid          = "invalid"
)
