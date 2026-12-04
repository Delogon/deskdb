package automations

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
)

// maxMappedValues bounds the values one action sets.
const maxMappedValues = 200

// recordAction creates, updates or deletes one record of a table of the
// base, as the automation's owner.
type recordAction struct{ kind string }

func (a recordAction) Validate(ctx context.Context, env *Env, index int, def *api.AutomationAction) error {
	clearOutside(def)
	if def.TableID == nil {
		return kernel.Invalid("The action needs a table.")
	}
	t, err := env.Table(ctx, *def.TableID)
	if err != nil {
		return err
	}
	switch a.kind {
	case ActionRecordCreate:
		def.RecordID = nil
	default:
		if def.RecordID == nil || (def.RecordID.Ref == "" && def.RecordID.Template == "" && def.RecordID.Value == nil) {
			return kernel.Invalid("The action needs the record it changes, such as {\"ref\": \"trigger.record.id\"}.")
		}
		if err := env.CheckValue(ctx, index, *def.RecordID); err != nil {
			return err
		}
		if def.RecordID.Ref == "" && def.RecordID.Template == "" {
			if s, ok := def.RecordID.Value.(string); !ok || uuid.Validate(s) != nil {
				return kernel.Invalid("The record id is not a record id.")
			}
		}
	}
	switch a.kind {
	case ActionRecordDelete:
		def.Values = nil
		return nil
	case ActionRecordUpdate:
		if len(def.Values) == 0 {
			return kernel.Invalid("The action sets no values.")
		}
	}
	if len(def.Values) > maxMappedValues {
		return kernel.Invalid(fmt.Sprintf("An action sets at most %d values.", maxMappedValues))
	}
	fixed := map[string]any{}
	for key, v := range def.Values {
		fieldID, err := uuid.Parse(key)
		if err != nil {
			return kernel.Invalid("A value is keyed by something that is not a field id.")
		}
		if err := env.CheckWritable(ctx, t.ID, fieldID); err != nil {
			return err
		}
		if err := env.CheckValue(ctx, index, v); err != nil {
			return err
		}
		if v.Ref == "" && v.Template == "" {
			fixed[key] = v.Value
		}
	}
	// Fixed values are checked now as a write would check them; references
	// and templates are checked when the run writes them.
	if len(fixed) > 0 {
		if err := env.s.records.CheckValues(t, fixed); err != nil {
			return err
		}
	}
	return nil
}

// CheckStepRef offers steps.<n>.record.id and steps.<n>.record.values.<id>
// after a create or an update, and steps.<n>.recordId after a delete.
func (a recordAction) CheckStepRef(ctx context.Context, env *Env, def api.AutomationAction, path []string) (bool, error) {
	if def.TableID == nil {
		return false, nil
	}
	if a.kind == ActionRecordDelete {
		return len(path) == 1 && path[0] == "recordId", nil
	}
	if len(path) >= 2 && path[0] == "record" {
		return env.checkRecordRef(ctx, *def.TableID, path[1:])
	}
	return false, nil
}

func (a recordAction) Run(ctx context.Context, run *Run, def api.AutomationAction) (map[string]any, map[string]any, error) {
	tableID := *def.TableID
	input := map[string]any{"tableId": tableID.String()}
	var recordID uuid.UUID
	if def.RecordID != nil {
		raw := run.Resolve(*def.RecordID)
		input["recordId"] = raw
		s, _ := raw.(string)
		id, err := uuid.Parse(s)
		if err != nil {
			return input, nil, kernel.Invalid("The record id is not a record id.")
		}
		recordID = id
	}
	values := make(map[string]any, len(def.Values))
	for key, v := range def.Values {
		values[key] = run.Resolve(v)
	}
	if a.kind != ActionRecordDelete {
		input["values"] = values
	}

	switch a.kind {
	case ActionRecordCreate:
		created, err := run.s.records.Create(ctx, run.Owner, tableID, []api.RecordInput{{Values: values}})
		if err != nil {
			return input, nil, err
		}
		return input, map[string]any{"record": created[0]}, nil
	case ActionRecordUpdate:
		updated, err := run.s.records.Update(ctx, run.Owner, tableID, []api.RecordPatch{{ID: recordID, Values: values}})
		if err != nil {
			return input, nil, err
		}
		return input, map[string]any{"record": updated[0]}, nil
	default:
		if _, err := run.s.records.Delete(ctx, run.Owner, tableID, []uuid.UUID{recordID}); err != nil {
			return input, nil, err
		}
		return input, map[string]any{"recordId": recordID.String()}, nil
	}
}
