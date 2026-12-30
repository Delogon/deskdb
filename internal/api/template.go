package api

import (
	"encoding/json"

	"github.com/google/uuid"
)

// TemplateVersion is the version of the template document the server reads
// and writes. A document of another version is refused, so a newer document
// is never read as if it meant what this version means.
const TemplateVersion = 1

// Template is a base as a portable document: its tables, fields, views, pages and,
// when the exporter chose so, its records. It describes what a base is made
// of and nothing about who uses it:
//
//   - Identifiers are the ones the source base had. An import gives
//     everything a fresh identifier and rewrites every reference, so a
//     document can be imported again and again, into any workspace.
//   - References name fields, tables and records by identifier: a link's
//     target table, the link and target of a lookup or rollup, the fields a
//     formula reads, and the fields a view shows, sorts, filters or groups by.
//   - Shared views only. A personal view belongs to one user, as do the
//     members a collaborator field names and the users who created or changed
//     a record, so none of them is in a document. A published form link is
//     a credential, and it stays behind too: an imported form is not
//     published.
//   - Sample data is optional. The exporter includes records only when
//     asked, which IncludesRecords says, and the importer stores them only
//     when asked. Files, members and computed values are never part of it.
type Template struct {
	Version int `json:"version"`
	// Name, Icon and Color are what the base showed. An import may override
	// them.
	Name  string `json:"name,omitempty" maxLength:"120"`
	Icon  string `json:"icon,omitempty" maxLength:"32"`
	Color string `json:"color,omitempty"`
	// IncludesRecords says whether the tables carry their records.
	IncludesRecords bool            `json:"includesRecords"`
	Tables          []TemplateTable `json:"tables"`
	// Pages are the pages everybody who may read the base sees; a draft
	// belongs to its creator and stays behind.
	Pages []TemplatePage `json:"pages,omitempty" maxItems:"200"`
}

// TemplatePage is one page of a template. Document names the tables, fields,
// views and pages of the template by the ids they have in it.
type TemplatePage struct {
	ID       uuid.UUID       `json:"id"`
	Name     string          `json:"name" maxLength:"120"`
	Icon     string          `json:"icon,omitempty" maxLength:"32"`
	Document json.RawMessage `json:"document"`
	// Roles limits who sees the page, as its access roles does. Without it
	// everybody who may read the base sees it.
	Roles []string `json:"roles,omitempty" enum:"editor,commenter,viewer" maxItems:"3" nullable:"false"`
}

// TemplateTable is one table of a template, with its fields, its shared
// views and, when included, its records.
type TemplateTable struct {
	ID      uuid.UUID        `json:"id"`
	Name    string           `json:"name" maxLength:"120"`
	Fields  []TemplateField  `json:"fields"`
	Views   []TemplateView   `json:"views"`
	Records []TemplateRecord `json:"records,omitempty"`
	// PersonalData marks the whole table as personal data.
	PersonalData bool `json:"personalData,omitempty"`
	// Storage makes the table a time series (M7-D07); its field ids are
	// those of the document.
	Storage *TableStorage `json:"storage,omitempty"`
}

// TemplateField is one field of a template table. Options and DefaultValue
// are the stored, validated form of the field type, with the references it
// names left as they are in the source.
type TemplateField struct {
	ID           uuid.UUID       `json:"id"`
	Name         string          `json:"name" maxLength:"120"`
	Type         string          `json:"type"`
	Options      json.RawMessage `json:"options,omitempty"`
	Description  string          `json:"description,omitempty" maxLength:"2000"`
	IsPrimary    bool            `json:"isPrimary,omitempty"`
	Required     bool            `json:"required,omitempty"`
	Unique       bool            `json:"unique,omitempty"`
	DefaultValue json.RawMessage `json:"defaultValue,omitempty"`
	// PersonalData marks the field as personal data; NotPersonal marks a
	// computed field that reads personal data as not personal itself.
	PersonalData bool `json:"personalData,omitempty"`
	NotPersonal  bool `json:"notPersonal,omitempty"`
}

// TemplateView is one shared view of a template table. Config is the stored
// configuration of the view.
type TemplateView struct {
	ID     uuid.UUID       `json:"id"`
	Name   string          `json:"name" maxLength:"120"`
	Kind   string          `json:"kind" enum:"grid,kanban,calendar,gallery,form,list,chart,tree,network"`
	Locked bool            `json:"locked,omitempty"`
	Config json.RawMessage `json:"config,omitempty"`
}

// TemplateRecord is one record of a template table: the values a user set,
// keyed by field id, kept as they were stored. A link names records of the
// target table by id.
type TemplateRecord struct {
	ID     uuid.UUID                  `json:"id"`
	Values map[string]json.RawMessage `json:"values"`
}

// ImportBaseRequest imports a template as a new base. The base takes the
// name, icon and colour of the request, and those of the template where the
// request has none.
type ImportBaseRequest struct {
	Template Template `json:"template"`
	Name     string   `json:"name,omitempty" maxLength:"120" doc:"Name of the new base. Defaults to the name in the template."`
	Icon     string   `json:"icon,omitempty" maxLength:"32" doc:"Icon of the new base. Defaults to the icon in the template."`
	Color    string   `json:"color,omitempty" doc:"Colour of the new base as #rrggbb. Defaults to the colour in the template."`
	// IncludeRecords stores the records the template carries. Without it the
	// new base has the same structure and no records, whatever the template
	// holds.
	IncludeRecords bool `json:"includeRecords,omitempty"`
}
