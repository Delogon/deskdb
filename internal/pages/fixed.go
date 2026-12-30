package pages

// Fixed values: what a block writes as it stands in its props, such as the
// option a button sets. Their type is not known from the Go struct, so a block
// that has them lists them (Def.Values), and templates give them their new ids
// or take them out here.

import (
	"encoding/json"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

// FixedValue is one value of a block's props, for a field or for a variable.
type FixedValue struct {
	// TableID and FieldID name the field the value is for.
	TableID, FieldID uuid.UUID
	// Variable names the page variable the value is for, when it is not for
	// a field.
	Variable string
	// Value is the value in the props. Change it through the pointer.
	Value *any
}

// CheckVariableValue checks a fixed value that is to be written to a variable.
// It returns what a value of the variable looks like when this one is not one.
func CheckVariableValue(v Variable, schema *Schema, value any) (form string, ok bool) {
	raw, err := json.Marshal(value)
	if err != nil {
		return variableForms[v.Type], false
	}
	v.Default = raw
	var field tables.Field
	if v.Type == VarSelect && v.TableID != nil && v.FieldID != nil {
		field, _ = schema.Tables[*v.TableID].Field(*v.FieldID)
	}
	switch code, _ := checkDefault(v, field); code {
	case "":
		return "", true
	case CodeVarDefault:
		return "the id of an option of the field \"" + field.Name + "\"", false
	}
	return variableForms[v.Type], false
}

// gone stands for a person or a record that a copy does not have. It is no
// value of any field, so the page says that the value has to be chosen again,
// and the block never writes it.
var gone = uuid.Nil.String()

// eachFixed calls fn for every fixed value in the document's blocks that is
// not a variable. The document must be a copy of its own.
func eachFixed(props any, t Type, fn func(FixedValue)) {
	if t.values == nil {
		return
	}
	t.values(props, func(v FixedValue) {
		if _, isVar := VarName(*v.Value); !isVar && *v.Value != nil {
			fn(v)
		}
	})
}

// withoutFixedPeople takes the chosen people out of the fixed values: a
// template names no member of the workspace.
func withoutFixedPeople(doc Document, schema *Schema, props any, t Type) {
	eachFixed(props, t, func(v FixedValue) {
		person := false
		if v.Variable != "" {
			for _, variable := range doc.Variables {
				person = person || (variable.Name == v.Variable && variable.Type == VarPerson)
			}
		} else if field, ok := schema.Tables[v.TableID].Field(v.FieldID); ok {
			person = field.Type == fieldtypes.Collaborator
		}
		if person {
			*v.Value = gone
		}
	})
}

// remapFixed gives the records that fixed values name their new ids. It is
// called before the ids in the props change. Option ids are the same in a
// copy. A record that the import does not bring is gone.
func remapFixed(doc Document, schema *Schema, ids tables.PageIDs, props any, t Type) {
	record := func(value any) any {
		text, _ := value.(string)
		if id, err := uuid.Parse(text); err == nil {
			for _, records := range ids.Records {
				if fresh, ok := records[id]; ok {
					return fresh.String()
				}
			}
		}
		return gone
	}
	eachFixed(props, t, func(v FixedValue) {
		if v.Variable != "" {
			for _, variable := range doc.Variables {
				if variable.Name == v.Variable && variable.Type == VarRecord {
					*v.Value = record(*v.Value)
				}
			}
			return
		}
		field, ok := schema.Tables[ids.Tables[v.TableID]].Field(ids.Fields[v.FieldID])
		if !ok || (field.Type != fieldtypes.Link && field.Type != fieldtypes.Reference) {
			return
		}
		if list, isList := (*v.Value).([]any); isList {
			out := make([]any, len(list))
			for i := range list {
				out[i] = record(list[i])
			}
			*v.Value = out
			return
		}
		*v.Value = record(*v.Value)
	})
}
