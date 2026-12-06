package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/tables"
)

// fieldChange renames a field or sets its description.
type fieldChange struct {
	Field       string  `json:"field" desc:"Name or id of the field."`
	NewName     string  `json:"new_name,omitempty" desc:"The field's new name."`
	Description *string `json:"description,omitempty" desc:"The new description; an empty text removes it."`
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
			"'change' takes a field and its new_name and/or description. The call is checked first and refused as a whole if " +
			"anything in it is not valid; the answer lists the new fields with their ids. " + schemaNote +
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
}

type changeFieldsAnswer struct {
	TableID uuid.UUID      `json:"tableId"`
	Table   string         `json:"table"`
	Renamed string         `json:"renamedFrom,omitempty"`
	Added   []createdField `json:"added,omitempty"`
	Changed []changedLine  `json:"changed,omitempty"`
	Note    string         `json:"note"`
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

	probs := &problems{}
	// The names the fields will have, to catch a clash before anything is written.
	final := map[string]string{}
	for _, f := range table.Fields {
		final[strings.ToLower(f.Name)] = f.Name
	}
	type change struct {
		field       tables.Field
		newName     *string
		description *string
	}
	var changes []change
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
		ch := change{field: f, description: c.Description}
		if name := strings.TrimSpace(c.NewName); name != "" {
			ch.newName = &name
		}
		if ch.newName == nil && c.Description == nil {
			probs.add("%s: give 'new_name' or 'description' for '%s'.", where, f.Name)
			continue
		}
		changes = append(changes, ch)
	}
	// Free the old names first, so that two fields may swap names.
	for _, ch := range changes {
		if ch.newName != nil {
			delete(final, strings.ToLower(ch.field.Name))
		}
	}
	for _, ch := range changes {
		if ch.newName == nil {
			continue
		}
		key := strings.ToLower(*ch.newName)
		if other, taken := final[key]; taken {
			probs.add("The name '%s' for field '%s' is already used by the field '%s'.", *ch.newName, ch.field.Name, other)
			continue
		}
		final[key] = *ch.newName
	}
	if rename != "" && !strings.EqualFold(rename, table.Name) {
		list, err := env.Tables.List(ctx, env.Actor, base.ID)
		if err != nil {
			return Result{}, err
		}
		for _, t := range list {
			if t.ID != table.ID && strings.EqualFold(t.Name, rename) {
				probs.add("The base already has a table called '%s'.", t.Name)
			}
		}
	}
	// New fields are checked against the names left after the renames.
	var kept []tables.Field
	for _, name := range final {
		kept = append(kept, tables.Field{Name: name})
	}
	var adds []tables.NewField
	if len(in.AddFields) > 0 {
		adds = env.newFields(ctx, base, kept, in.AddFields, table.Name, probs)
	}
	if probs.any() {
		return Result{}, probs.asError("The change is not valid.")
	}

	out := changeFieldsAnswer{TableID: table.ID, Table: table.Name, Note: schemaNote}
	failed := func(step string, err error) (Result, error) {
		msg, ok := toolErrorText(err)
		if !ok {
			return Result{}, err
		}
		done := "Nothing was changed."
		if out.Renamed != "" || len(out.Added) > 0 || len(out.Changed) > 0 {
			done = fmt.Sprintf("Already done before this: %s. deskdb_describe_base shows the table as it is now.", doneSummary(out))
		}
		return Result{}, UserErrorf("%s: %s %s", step, msg, done)
	}

	if rename != "" && rename != table.Name {
		t, err := env.Tables.Rename(ctx, env.Actor, table.ID, rename)
		if err != nil {
			return failed("Renaming the table", err)
		}
		out.Renamed, out.Table = table.Name, t.Name
	}
	for _, ch := range changes {
		upd := tables.FieldChanges{Name: ch.newName, Description: ch.description}
		f, err := env.Tables.UpdateField(ctx, env.Actor, ch.field.ID, upd)
		if err != nil {
			return failed(fmt.Sprintf("Changing the field '%s'", ch.field.Name), err)
		}
		line := changedLine{ID: f.ID, Name: f.Name, Description: ch.description}
		if ch.newName != nil {
			line.Was = ch.field.Name
		}
		out.Changed = append(out.Changed, line)
	}
	for i, nf := range adds {
		f, err := env.Tables.AddField(ctx, env.Actor, table.ID, nf)
		if err != nil {
			return failed(fmt.Sprintf("Adding the field '%s' (%s)", in.AddFields[i].Name, at("add_fields", i)), err)
		}
		out.Added = append(out.Added, createdField{ID: f.ID, Name: f.Name, Type: f.Type})
	}
	return Object(out), nil
}

func doneSummary(a changeFieldsAnswer) string {
	var parts []string
	if a.Renamed != "" {
		parts = append(parts, "the table was renamed")
	}
	if n := len(a.Changed); n > 0 {
		parts = append(parts, fmt.Sprintf("%d field(s) changed", n))
	}
	if n := len(a.Added); n > 0 {
		parts = append(parts, fmt.Sprintf("%d field(s) added", n))
	}
	return strings.Join(parts, ", ")
}
