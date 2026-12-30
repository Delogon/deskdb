package automations

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/workspaces"
)

// The built-in trigger types.
const (
	TriggerRecordCreated = "record.created"
	TriggerRecordUpdated = "record.updated"
	TriggerRecordDeleted = "record.deleted"
	TriggerSchedule      = "schedule"
	TriggerFormSubmitted = "form.submitted"
)

// The built-in action types.
const (
	ActionRecordCreate = "record.create"
	ActionRecordUpdate = "record.update"
	ActionRecordDelete = "record.delete"
)

func registerBuiltins(s *Service) {
	s.RegisterTrigger(TriggerRecordCreated, recordTrigger{kind: TriggerRecordCreated})
	s.RegisterTrigger(TriggerRecordUpdated, recordTrigger{kind: TriggerRecordUpdated})
	s.RegisterTrigger(TriggerRecordDeleted, recordTrigger{kind: TriggerRecordDeleted})
	s.RegisterTrigger(TriggerFormSubmitted, formTrigger{})
	s.RegisterTrigger(TriggerSchedule, scheduleTrigger{})
	s.RegisterTrigger(TriggerButtonPressed, buttonTrigger{})
	s.RegisterAction(ActionRecordCreate, recordAction{kind: ActionRecordCreate})
	s.RegisterAction(ActionRecordUpdate, recordAction{kind: ActionRecordUpdate})
	s.RegisterAction(ActionRecordDelete, recordAction{kind: ActionRecordDelete})
}

// firing is the data every trigger starts a run with. enqueue adds firedOn,
// the date in the time zone of the workspace.
func firing(kind string) map[string]any {
	return map[string]any{"type": kind, "firedAt": time.Now().UTC().Format(time.RFC3339Nano)}
}

// firedOn is today's date for each of the automations, in the time zone of
// their workspace: the day the people who read the date live in.
func firedOn(ctx context.Context, q db.Querier, automations []uuid.UUID) (map[uuid.UUID]string, error) {
	rows, err := q.Query(ctx, `
		SELECT a.id, to_char(clock_timestamp() AT TIME ZONE w.time_zone, 'YYYY-MM-DD')
		FROM deskdb.automations a JOIN deskdb.workspaces w ON w.id = a.workspace_id
		WHERE a.id = ANY($1)`, automations)
	if err != nil {
		return nil, fmt.Errorf("automations: read the date: %w", err)
	}
	out := make(map[uuid.UUID]string, len(automations))
	var id uuid.UUID
	var day string
	if _, err := pgx.ForEachRow(rows, []any{&id, &day}, func() error { out[id] = day; return nil }); err != nil {
		return nil, fmt.Errorf("automations: read the date: %w", err)
	}
	return out, nil
}

// ------------------------------------------------------------- records

// recordTrigger fires when a record of a table is created, updated or
// deleted. A record restored from the trash counts as created; linking and
// unlinking count as updates of the link field.
type recordTrigger struct{ kind string }

func (t recordTrigger) Validate(ctx context.Context, env *Env, def *api.AutomationTrigger) error {
	if def.TableID == nil {
		return kernel.Invalid("A record trigger needs a table.")
	}
	if _, err := env.Table(ctx, *def.TableID); err != nil {
		return err
	}
	def.ViewID, def.Schedule = nil, nil
	if t.kind != TriggerRecordUpdated {
		def.FieldIDs = nil
	}
	for _, id := range def.FieldIDs {
		if _, _, err := env.Field(ctx, *def.TableID, id); err != nil {
			return err
		}
	}
	return nil
}

func (t recordTrigger) Record(def api.AutomationTrigger) (*uuid.UUID, bool) {
	return def.TableID, t.kind != TriggerRecordDeleted
}

func (t recordTrigger) Fires(def api.AutomationTrigger, w records.Writes, r records.Write) (map[string]any, bool) {
	data := firing(t.kind)
	data["tableId"] = w.TableID.String()
	if w.ActorID != uuid.Nil {
		data["actor"] = map[string]any{"id": w.ActorID.String()}
	}
	switch t.kind {
	case TriggerRecordCreated:
		if r.Action != records.WriteCreate && r.Action != records.WriteRestore {
			return nil, false
		}
		data["record"] = map[string]any{"id": r.RecordID.String()}
	case TriggerRecordUpdated:
		if r.Action != records.WriteUpdate && r.Action != records.WriteLink && r.Action != records.WriteUnlink {
			return nil, false
		}
		changed := make([]string, 0, len(r.Changes))
		watched := len(def.FieldIDs) == 0
		for _, c := range r.Changes {
			changed = append(changed, c.FieldID.String())
			if slices.Contains(def.FieldIDs, c.FieldID) {
				watched = true
			}
		}
		if !watched {
			return nil, false
		}
		data["record"] = map[string]any{"id": r.RecordID.String()}
		data["changedFieldIds"] = changed
		data["previous"] = map[string]any{"values": values(r.Changes, true)}
	case TriggerRecordDeleted:
		if r.Action != records.WriteDelete {
			return nil, false
		}
		data["record"] = map[string]any{"id": r.RecordID.String(), "values": values(r.Changes, true)}
	}
	return data, true
}

// CheckRef offers trigger.tableId, and for updates trigger.changedFieldIds
// and trigger.previous.values.<field id>.
func (t recordTrigger) CheckRef(ctx context.Context, env *Env, def api.AutomationTrigger, path []string) (bool, error) {
	switch {
	case len(path) == 1 && path[0] == "tableId":
		return true, nil
	case len(path) == 2 && path[0] == "actor" && path[1] == "id":
		return true, nil
	case t.kind == TriggerRecordUpdated && len(path) == 1 && path[0] == "changedFieldIds":
		return true, nil
	case t.kind == TriggerRecordUpdated && len(path) == 3 && path[0] == "previous" && path[1] == "values":
		return env.checkRecordRef(ctx, *def.TableID, path[1:])
	}
	return false, nil
}

// values returns the old or new values of changes by field id, as plain JSON.
func values(changes []records.Change, old bool) map[string]any {
	out := make(map[string]any, len(changes))
	for _, c := range changes {
		raw := c.New
		if old {
			raw = c.Old
		}
		if raw == nil {
			continue
		}
		var v any
		if json.Unmarshal(raw, &v) == nil {
			out[c.FieldID.String()] = v
		}
	}
	return out
}

// ------------------------------------------------------------- forms

// formTrigger fires when a form is submitted, from inside the app or through
// its public link.
type formTrigger struct{}

func (formTrigger) Validate(ctx context.Context, env *Env, def *api.AutomationTrigger) error {
	if def.ViewID == nil {
		return kernel.Invalid("A form trigger needs a form.")
	}
	v, err := env.Form(ctx, *def.ViewID)
	if err != nil {
		return err
	}
	table := v.TableID
	def.TableID, def.FieldIDs, def.Schedule = &table, nil, nil
	return nil
}

func (formTrigger) Record(def api.AutomationTrigger) (*uuid.UUID, bool) { return def.TableID, true }

func (formTrigger) Fires(def api.AutomationTrigger, w records.Writes, r records.Write) (map[string]any, bool) {
	if r.Action != records.WriteCreate || w.FormID == nil || def.ViewID == nil || *w.FormID != *def.ViewID {
		return nil, false
	}
	data := firing(TriggerFormSubmitted)
	data["tableId"] = w.TableID.String()
	data["viewId"] = def.ViewID.String()
	data["record"] = map[string]any{"id": r.RecordID.String()}
	return data, true
}

func (formTrigger) CheckRef(_ context.Context, _ *Env, _ api.AutomationTrigger, path []string) (bool, error) {
	return len(path) == 1 && (path[0] == "tableId" || path[0] == "viewId"), nil
}

// ------------------------------------------------------------- schedules

// Bounds of an interval schedule, in minutes.
const (
	minInterval = 5
	maxInterval = 30 * 24 * 60
)

// scheduleTrigger fires on a cron expression read in a time zone, or every so
// many minutes.
type scheduleTrigger struct{}

func (scheduleTrigger) Validate(ctx context.Context, env *Env, def *api.AutomationTrigger) error {
	if def.Schedule == nil {
		return kernel.Invalid("A schedule trigger needs a schedule.")
	}
	def.FieldIDs, def.ViewID = nil, nil
	if err := validateDue(ctx, env, def); err != nil {
		return err
	}
	sc := def.Schedule
	sc.Cron = strings.TrimSpace(sc.Cron)
	sc.TimeZone = strings.TrimSpace(sc.TimeZone)
	switch {
	case sc.Cron != "" && sc.IntervalMinutes != 0:
		return kernel.Invalid("A schedule has a cron expression or an interval, not both.")
	case sc.Cron == "" && sc.IntervalMinutes == 0:
		return kernel.Invalid("A schedule needs a cron expression or an interval.")
	case sc.IntervalMinutes != 0 && (sc.IntervalMinutes < minInterval || sc.IntervalMinutes > maxInterval):
		return kernel.Invalid(fmt.Sprintf("An interval is between %d minutes and %d days.", minInterval, maxInterval/(24*60)))
	case strings.HasPrefix(sc.Cron, "@every"):
		return kernel.Invalid("Use an interval instead of @every.")
	}
	if sc.TimeZone == "" {
		sc.TimeZone = "UTC"
	}
	_, err := parseSchedule(*sc)
	return err
}

// Record is the due record of a schedule that runs once for each.
func (scheduleTrigger) Record(def api.AutomationTrigger) (*uuid.UUID, bool) {
	if def.DueFieldID == nil {
		return nil, false
	}
	return def.TableID, true
}

func (scheduleTrigger) Next(def api.AutomationTrigger, after time.Time) (time.Time, error) {
	if def.Schedule == nil {
		return time.Time{}, kernel.Invalid("A schedule trigger needs a schedule.")
	}
	sched, err := parseSchedule(*def.Schedule)
	if err != nil {
		return time.Time{}, err
	}
	return sched.Next(after), nil
}

func (scheduleTrigger) CheckRef(_ context.Context, _ *Env, def api.AutomationTrigger, path []string) (bool, error) {
	if def.DueFieldID != nil && len(path) == 2 && path[0] == "creator" && path[1] == "id" {
		return true, nil
	}
	return len(path) == 1 && path[0] == "scheduledAt", nil
}

// interval fires every so many minutes after the time it is asked about.
type interval time.Duration

func (i interval) Next(t time.Time) time.Time { return t.Add(time.Duration(i)) }

func parseSchedule(sc api.AutomationSchedule) (jobs.Schedule, error) {
	if sc.IntervalMinutes > 0 {
		return interval(time.Duration(sc.IntervalMinutes) * time.Minute), nil
	}
	zone := sc.TimeZone
	if zone == "" {
		zone = workspaces.DefaultTimeZone
	}
	loc, err := workspaces.Location(zone)
	if err != nil || strings.EqualFold(zone, "Local") {
		return nil, kernel.Invalid(fmt.Sprintf("\"%s\" is not a time zone.", zone))
	}
	sched, err := jobs.ParseScheduleIn(sc.Cron, loc)
	if err != nil {
		return nil, kernel.Invalid("The cron expression is not valid: " + err.Error())
	}
	return sched, nil
}
