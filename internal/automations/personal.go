package automations

import (
	"context"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/auth"
)

// limitPersonal leaves the values of personal fields out of a run's trigger
// data unless the automation carries personal data and its owner may still see
// it (docs/PERMISSIONS.md, "Personal data"). The trigger data comes from the
// event and holds every value of the record, so this is where a run starts
// from only what it may keep. When something was left out the run says so,
// without a value.
func (s *Service) limitPersonal(ctx context.Context, a stored, owner auth.Actor, trigger map[string]any) {
	t := s.triggers[a.Trigger.Type]
	if t == nil {
		return
	}
	table, _ := t.Record(a.Trigger)
	if table == nil {
		return
	}
	vis, err := s.tables.Visibility(ctx, s.pool, owner.UserID, *table)
	if err == nil && a.IncludePersonalData && vis.SeesPersonal() {
		return
	}
	left := false
	for _, key := range []string{"record", "previous"} {
		rec, ok := trigger[key].(map[string]any)
		if !ok {
			continue
		}
		values, ok := rec["values"].(map[string]any)
		if !ok {
			continue
		}
		for field := range values {
			id, perr := uuid.Parse(field)
			if perr != nil {
				continue
			}
			if err != nil || vis.Personal(id) {
				delete(values, field)
				left = true
			}
		}
	}
	if left {
		trigger["personalDataLeftOut"] = true
	}
}
