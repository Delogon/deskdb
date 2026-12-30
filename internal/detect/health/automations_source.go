package health

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/automations"
	"github.com/Delogon/deskdb/internal/detect"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
)

// FindingAutomation begins the kind of a suggested automation; the key of the
// pattern follows, so that dismissing one leaves the others.
const FindingAutomation = "automation.candidate."

type automationSource struct{ s *Automations }

func (*automationSource) Kind() string { return "automation" }

// Stored names the tables with suggestions: they are in a table of their own,
// so the count of open suggestions reads them as they are.
func (a *automationSource) Stored(ctx context.Context, ids []uuid.UUID) ([]uuid.UUID, error) {
	rows, err := a.s.d.Pool.Query(ctx, `SELECT DISTINCT table_id FROM deskdb.automation_suggestions WHERE table_id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// Apply has nothing to do: a suggestion is reviewed and accepted through its
// own endpoint, which says what was created.
func (*automationSource) Apply(context.Context, auth.Actor, tablehealth.Finding) error {
	return kernel.Invalid("This finding has nothing to apply.")
}

func (a *automationSource) Findings(ctx context.Context, snap tablehealth.Snapshot) []tablehealth.Finding {
	rows, err := a.s.d.Pool.Query(ctx, `SELECT key, data FROM deskdb.automation_suggestions WHERE table_id = $1 ORDER BY pattern, key`, snap.Table.ID)
	if err != nil {
		return nil
	}
	type stored struct {
		key string
		f   automationFound
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (stored, error) {
		var out stored
		var raw []byte
		if err := r.Scan(&out.key, &raw); err != nil {
			return out, err
		}
		return out, json.Unmarshal(raw, &out.f)
	})
	if err != nil || len(list) == 0 {
		return nil
	}
	existing, err := a.s.existing(ctx, snap.Table)
	if err != nil {
		a.s.d.Log.Warn("automation suggestions: existing automations", "err", err)
		return nil
	}
	var out []tablehealth.Finding
	for _, c := range list {
		ev, ok := automationEvidence(snap.Table, c.f)
		if !ok || automationCovered(existing, c.f) {
			continue
		}
		out = append(out, tablehealth.Finding{
			Kind: FindingAutomation + c.key, Severity: tablehealth.Advice, FieldIDs: c.f.fields(), Evidence: ev,
			Needs: authz.ActionAutomationManage,
		})
	}
	return out
}

type automationExisting struct {
	trigger api.AutomationTrigger
	actions []api.AutomationAction
}

// existing are the automations of a table.
func (s *Automations) existing(ctx context.Context, t tables.Table) ([]automationExisting, error) {
	rows, err := s.d.Pool.Query(ctx, `SELECT trigger, actions FROM deskdb.automations WHERE base_id = $1 AND trigger->>'tableId' = $2`,
		t.BaseID, t.ID.String())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (automationExisting, error) {
		var out automationExisting
		var trigger, actions []byte
		if err := r.Scan(&trigger, &actions); err != nil {
			return out, err
		}
		if err := json.Unmarshal(trigger, &out.trigger); err != nil {
			return out, err
		}
		return out, json.Unmarshal(actions, &out.actions)
	})
}

// automationCovered reports whether an automation, on or off, already does
// what a suggestion proposes: an accepted one is not suggested again.
func automationCovered(existing []automationExisting, f automationFound) bool {
	sets := func(a automationExisting) bool {
		return f.Field != nil && slices.ContainsFunc(a.actions, func(x api.AutomationAction) bool {
			_, ok := x.Values[f.Field.String()]
			return ok
		})
	}
	return slices.ContainsFunc(existing, func(a automationExisting) bool {
		switch f.Pattern {
		case detect.PatternFollowUp:
			return a.trigger.Type == automations.TriggerRecordUpdated && f.TriggerField != nil &&
				slices.Contains(a.trigger.FieldIDs, *f.TriggerField) && sets(a)
		case detect.PatternDefault:
			return a.trigger.Type == automations.TriggerRecordCreated && sets(a)
		case detect.PatternReminder:
			return a.trigger.DueFieldID != nil && f.DateField != nil && *a.trigger.DueFieldID == *f.DateField
		case detect.PatternForm:
			return a.trigger.Type == automations.TriggerFormSubmitted && f.ViewID != nil &&
				a.trigger.ViewID != nil && *a.trigger.ViewID == *f.ViewID
		}
		return false
	})
}

// automationOption is the name of the select option a canonical value names.
func automationOption(f tables.Field, raw string) (string, bool) {
	opts, err := fieldtypes.SelectOptionsOf(f.Options)
	if err != nil {
		return "", false
	}
	id := strings.Trim(raw, `"`)
	for _, o := range opts {
		if o.ID == id {
			return o.Name, true
		}
	}
	return "", false
}

// automationEvidence turns a stored suggestion into numbers and names of
// fields and options, or reports that the table no longer fits it (a field or
// option is gone, a field is now personal data, a default is set).
func automationEvidence(t tables.Table, f automationFound) (map[string]any, bool) {
	if t.PersonalData {
		return nil, false
	}
	fields := map[uuid.UUID]tables.Field{}
	for _, id := range f.fields() {
		field, ok := t.Field(id)
		if !ok || isPersonal(t, field) {
			return nil, false
		}
		fields[id] = field
	}
	ev := map[string]any{"pattern": f.Pattern, "cases": f.Cases, "total": f.Total, "days": automationsDays, "recent": f.Recent}
	// value describes a canonical value of a field without showing one that
	// is not a name of the table's own shape.
	value := func(field tables.Field, raw string) (string, string, bool) {
		switch field.Type {
		case fieldtypes.SingleSelect:
			name, ok := automationOption(field, raw)
			return "option", name, ok
		case fieldtypes.Checkbox:
			if raw == "true" {
				return "checked", "", true
			}
			return "unchecked", "", true
		case fieldtypes.Collaborator:
			return "member", "", true
		}
		return "", "", false
	}
	if f.Field != nil {
		field := fields[*f.Field]
		ev["field"] = field.Name
		if f.Set == detect.SetValue {
			set, name, ok := value(field, f.Value)
			if !ok {
				return nil, false
			}
			ev["set"], ev["value"] = set, name
		} else {
			ev["set"] = f.Set
		}
	}
	if f.TriggerField != nil {
		field := fields[*f.TriggerField]
		set, name, ok := value(field, f.TriggerValue)
		if !ok {
			return nil, false
		}
		ev["triggerField"], ev["triggerSet"], ev["triggerValue"] = field.Name, set, name
	}
	if f.Pattern == detect.PatternDefault {
		// A fixed value becomes the field's default; the rest an automation.
		if len(fields[*f.Field].DefaultValue) > 0 {
			return nil, false
		}
		ev["asDefault"] = f.Set == detect.SetValue
	}
	if f.DateField != nil {
		ev["dateField"], ev["statusField"] = fields[*f.DateField].Name, fields[*f.StatusField].Name
		if f.Assignee != nil {
			ev["assigneeField"] = fields[*f.Assignee].Name
		}
	}
	if f.Recipients != nil {
		ev["people"] = len(f.Recipients)
	}
	return ev, true
}
