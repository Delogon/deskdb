package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

// fieldChange renames a field or sets its description.
type fieldChange struct {
	Field       string  `json:"field" desc:"Name or id of the field."`
	NewName     string  `json:"new_name,omitempty" desc:"The field's new name."`
	Description *string `json:"description,omitempty" desc:"The new description; an empty text removes it."`
	// Hierarchy marks a link field of this table to itself as the parent
	// field of a tree (M7-D18).
	Hierarchy *bool `json:"hierarchy,omitempty" desc:"true marks this link field, which must link the table to itself, as a hierarchy: it holds the parent of a record, one at most, never a loop. Refused when a record already has several links or the links form a loop. Removing a hierarchy is for the app."`
}

type changeFieldsInput struct {
	Base        string        `json:"base,omitempty" desc:"Name or id of the base. May be left out when the table is given by id or its name is unique."`
	Table       string        `json:"table" desc:"Name or id of the table."`
	RenameTable string        `json:"rename_table,omitempty" desc:"A new name for the table."`
	AddFields   []fieldSpec   `json:"add_fields,omitempty" desc:"Fields to add at the end of the table, at most 100. Same properties as in deskdb_create_table; a new field is never the primary field."`
	Change      []fieldChange `json:"change,omitempty" desc:"Fields to rename or describe, at most 100."`
}

func changeFieldsTool() Tool {
	return NewTool(Spec{
		Name:  "deskdb_change_fields",
		Title: "Add, rename or describe fields",
		Description: "Adds fields to an existing table, renames fields or the table itself, and sets field descriptions, in one call. " +
			"Everything it does is additive or cosmetic: values already stored stay as they are, and nothing is removed. " +
			"'add_fields' takes the same field properties as deskdb_create_table (name, type, choices, link_to and so on); " +
			"'change' takes a field and its new_name and/or description, or hierarchy true to mark a link field of the table to itself as its tree (parent) field. The call is checked first and applied in one step: it is refused as a whole if " +
			"anything in it is not valid, and is never half done; the answer lists the new fields with their ids. " + schemaNote +
			" Run deskdb_describe_base first to see the table's current fields.",
		Group:  GroupSchema,
		Denied: schemaDeniedMessage,
	}, changeFields)
}

type changedLine struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Was         string    `json:"was,omitempty"`
	Description *string   `json:"description,omitempty"`
	Hierarchy   bool      `json:"hierarchy,omitempty"`
}

type changeFieldsAnswer struct {
	TableID uuid.UUID      `json:"tableId"`
	Table   string         `json:"table"`
	Renamed string         `json:"renamedFrom,omitempty"`
	Added   []createdField `json:"added,omitempty"`
	Changed []changedLine  `json:"changed,omitempty"`
	Note    string         `json:"note"`
}

// pendingChange is one entry of 'change' with its field found.
type pendingChange struct {
	field       tables.Field
	newName     *string
	description *string
	hierarchy   bool
}

func changeFields(ctx context.Context, env *Env, in changeFieldsInput) (Result, error) {
	if err := needTable(in.Table); err != nil {
		return Result{}, err
	}
	rename := strings.TrimSpace(in.RenameTable)
	if rename == "" && len(in.AddFields) == 0 && len(in.Change) == 0 {
		return Result{}, UserError("Nothing to do: give 'add_fields', 'change' or 'rename_table'. To change a field's type or to remove one, use the DeskDB app.")
	}
	if len(in.AddFields) > maxNewFields || len(in.Change) > maxNewFields {
		return Result{}, UserErrorf("A call takes at most %d fields to add and %d to change. Split it into several calls.", maxNewFields, maxNewFields)
	}
	if err := checkWritable(ctx); err != nil {
		return Result{}, err
	}
	base, table, err := env.findTableAnywhere(ctx, in.Base, in.Table)
	if err != nil {
		return Result{}, err
	}

	// Names become ids here; the tables service checks the names and applies
	// the whole call in one transaction (P4).
	probs := &problems{}
	var changes []pendingChange
	seen := map[uuid.UUID]int{}
	for i, c := range in.Change {
		where := at("change", i)
		f, err := fieldByRef(table, c.Field)
		if err != nil {
			msg, _ := toolErrorText(err)
			probs.add("%s: %s", where, msg)
			continue
		}
		if prev, dup := seen[f.ID]; dup {
			probs.add("%s: the field '%s' is already in %s. Give each field once.", where, f.Name, at("change", prev))
			continue
		}
		seen[f.ID] = i
		ch := pendingChange{field: f, description: c.Description}
		if c.Hierarchy != nil { // M7-D18
			if !*c.Hierarchy {
				probs.add("%s: %s", where, hierarchyOff)
				continue
			}
			ch.hierarchy = true
		}
		if name := strings.TrimSpace(c.NewName); name != "" {
			ch.newName = &name
		}
		if ch.newName == nil && c.Description == nil && !ch.hierarchy {
			probs.add("%s: give 'new_name', 'description' or 'hierarchy' for '%s'.", where, f.Name)
			continue
		}
		changes = append(changes, ch)
	}
	var adds []tables.NewField
	if len(in.AddFields) > 0 {
		adds = env.newFields(ctx, base, nil, in.AddFields, table.Name, probs)
	}
	if probs.any() {
		return Result{}, probs.asError("The change is not valid.")
	}

	sc := tables.SchemaChange{Adds: adds}
	if rename != "" {
		sc.Rename = &rename
	}
	// sent[i] is the change behind sc.Changes[i]. A field that is already a
	// hierarchy and has nothing else to change is not sent.
	var sent []pendingChange
	for _, ch := range changes {
		upd := tables.FieldChanges{Name: ch.newName, Description: ch.description}
		if ch.hierarchy { // M7-D18
			options, err := hierarchyOptions(table, ch.field)
			if err != nil {
				msg, _ := toolErrorText(err)
				return Result{}, UserErrorf("Marking the field '%s' as a hierarchy: %s Nothing was changed.", ch.field.Name, msg)
			}
			upd.Options = options
		}
		if upd.Name == nil && upd.Description == nil && upd.Options == nil {
			continue
		}
		sc.Changes = append(sc.Changes, tables.FieldUpdate{FieldID: ch.field.ID, FieldChanges: upd})
		sent = append(sent, ch)
	}

	res, err := env.Tables.ChangeSchema(ctx, env.Actor, table.ID, sc)
	if err != nil {
		return Result{}, changeRefused(err, in, sent)
	}
	out := changeFieldsAnswer{TableID: table.ID, Table: res.Table.Name, Note: schemaNote}
	if res.Table.Name != table.Name {
		out.Renamed = table.Name
	}
	byID := map[uuid.UUID]string{}
	for _, f := range res.Changed {
		byID[f.ID] = f.Name
	}
	for _, ch := range changes {
		name, ok := byID[ch.field.ID]
		if !ok {
			name = ch.field.Name
		}
		line := changedLine{ID: ch.field.ID, Name: name, Description: ch.description, Hierarchy: ch.hierarchy}
		if ch.newName != nil {
			line.Was = ch.field.Name
		}
		out.Changed = append(out.Changed, line)
	}
	for _, f := range res.Added {
		out.Added = append(out.Added, createdField{ID: f.ID, Name: f.Name, Type: f.Type})
	}
	return Object(out), nil
}

// changeRefused words a refusal of the tables service the way agents read
// it: every name clash as a problem, or the part of the call that was
// refused. The call is one transaction, so nothing was changed.
func changeRefused(err error, in changeFieldsInput, sent []pendingChange) error {
	var clash *tables.SchemaClashError
	if errors.As(err, &clash) {
		probs := &problems{}
		for _, c := range clash.Clashes {
			switch {
			case c.Part == tables.SchemaPartRename:
				probs.add("The base already has a table called '%s'.", c.TakenBy)
			case c.Part == tables.SchemaPartAdd && c.TakenByAdd >= 0:
				probs.add("%s: the name '%s' is already used by %s.", at("fields", c.Index), in.AddFields[c.Index].Name, at("fields", c.TakenByAdd))
			case c.Part == tables.SchemaPartAdd:
				probs.add("%s: the table already has a field called '%s'.", at("fields", c.Index), in.AddFields[c.Index].Name)
			default:
				probs.add("The name '%s' for field '%s' is already used by the field '%s'.", c.Name, sent[c.Index].field.Name, c.TakenBy)
			}
		}
		return probs.asError("The change is not valid.")
	}
	var step *tables.SchemaStepError
	if !errors.As(err, &step) {
		if msg, ok := toolErrorText(err); ok {
			return UserErrorf("%s Nothing was changed.", msg)
		}
		return err
	}
	msg, ok := toolErrorText(step.Err)
	if !ok {
		return err
	}
	what := "Renaming the table"
	switch step.Part {
	case tables.SchemaPartChange:
		ch := sent[step.Index]
		what = fmt.Sprintf("Changing the field '%s'", ch.field.Name)
		if ch.hierarchy && ch.newName == nil && ch.description == nil {
			what = fmt.Sprintf("Marking the field '%s' as a hierarchy", ch.field.Name)
		}
	case tables.SchemaPartAdd:
		what = fmt.Sprintf("Adding the field '%s' (%s)", in.AddFields[step.Index].Name, at("add_fields", step.Index))
	}
	return UserErrorf("%s: %s Nothing was changed.", what, msg)
}

// hierarchyOptions are the options of a link field of the table to itself
// with the hierarchy mark, or nil when it has it already. Only turning it on
// is additive; the service checks that the links that exist hold one parent
// each and form no loop.
func hierarchyOptions(t tables.Table, f tables.Field) (json.RawMessage, error) {
	if f.Type != fieldtypes.Link {
		return nil, UserErrorf("'%s' is a %s field: only a link field of the table to itself can be a hierarchy. "+
			"Add one with deskdb_change_fields: type link, link_to this table, hierarchy true.", f.Name, f.Type)
	}
	if fieldtypes.IsHierarchy(f.Options) {
		return nil, nil
	}
	var o map[string]any
	if err := json.Unmarshal(f.Options, &o); err != nil {
		return nil, UserErrorf("The link field '%s' has options that cannot be read.", f.Name)
	}
	if target, _ := o["targetTableId"].(string); target != t.ID.String() {
		return nil, UserErrorf("A hierarchy links a table to itself, but '%s' links to another table. "+
			"Add a new link field with link_to '%s' and hierarchy true instead.", f.Name, t.Name)
	}
	o["hierarchy"] = true
	raw, err := json.Marshal(o)
	if err != nil {
		return nil, err
	}
	return raw, nil
}
