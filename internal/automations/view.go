package automations

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/tables"
)

// What a member sees of automations follows what table and field rules let
// them see of the base (docs/PERMISSIONS.md). An automation acts as its
// owner, so its runs keep values the owner could read. A member the rules
// narrow in the base therefore does not see an automation that names a
// table or field hidden from them, and sees the other automations' runs
// without record values or step data.

// seeing is what one member's rules let them see of a base's automations.
// A nil *seeing narrows nothing.
type seeing struct {
	access *tables.Access
	hidden []string
}

// seeingFor resolves what the actor sees in the base. It returns nil when no
// rule narrows them there.
func (s *Service) seeingFor(ctx context.Context, actor auth.Actor, workspaceID, baseID uuid.UUID) (*seeing, error) {
	access, err := s.tables.AccessOf(ctx, s.pool, actor.UserID, workspaceID, baseID)
	if err != nil {
		return nil, err
	}
	if !access.Narrows() {
		return nil, nil
	}
	v := &seeing{access: access}
	for _, id := range access.HiddenTables() {
		v.hidden = append(v.hidden, id.String())
	}
	for _, id := range access.HiddenFields() {
		v.hidden = append(v.hidden, id.String())
	}
	return v, nil
}

// hides reports whether the automation names a table or field hidden from
// the member, anywhere in its trigger, conditions or actions.
func (v *seeing) hides(a api.Automation) bool {
	if v == nil || len(v.hidden) == 0 {
		return false
	}
	raw, err := json.Marshal(struct {
		T api.AutomationTrigger  `json:"t"`
		C *api.Filter            `json:"c"`
		A []api.AutomationAction `json:"a"`
	}{a.Trigger, a.Conditions, a.Actions})
	if err != nil {
		return true
	}
	text := strings.ToLower(string(raw))
	for _, id := range v.hidden {
		if strings.Contains(text, id) {
			return true
		}
	}
	return false
}

// run redacts a run for the member: record values of hidden fields are
// dropped, and the steps keep only their status, because their input and
// output may hold anything the owner could read.
func (v *seeing) run(r *api.AutomationRun) {
	if v == nil {
		return
	}
	for _, key := range []string{"record", "previous"} {
		rec, ok := r.Trigger[key].(map[string]any)
		if !ok {
			continue
		}
		if vals, ok := rec["values"].(map[string]any); ok {
			rec["values"] = v.access.Values(vals)
		}
	}
	for i := range r.Steps {
		r.Steps[i].Input, r.Steps[i].Output = nil, nil
	}
}
