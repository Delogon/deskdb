package automations

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
)

// Trigger is one type of trigger. A trigger fires in one of the ways below,
// which it declares by implementing WriteTrigger or ScheduleTrigger; a
// trigger that implements neither is fired by its own code through
// Service.Fire, as a received webhook would be.
type Trigger interface {
	// Validate checks the trigger's settings against the base as it is now,
	// and clears settings that do not apply to its type.
	Validate(ctx context.Context, env *Env, def *api.AutomationTrigger) error
	// Record returns the table of the record the trigger fires for, if it
	// fires for one. live means the record still exists when the run
	// starts: the run reads it then, as the owner, and checks the conditions
	// against it. Conditions need a live record.
	Record(def api.AutomationTrigger) (table *uuid.UUID, live bool)
}

// WriteTrigger fires on record writes. It is asked about every record written
// to the table that def.TableID names, inside the transaction of the write.
type WriteTrigger interface {
	Trigger
	// Fires returns the data of the run that a write to one record starts,
	// or false when the write does not fire the trigger. It must be quick:
	// it runs for every record of every write to the table.
	Fires(def api.AutomationTrigger, w records.Writes, r records.Write) (map[string]any, bool)
}

// ScheduleTrigger fires on a clock. The scheduler looks for due automations
// every minute.
type ScheduleTrigger interface {
	Trigger
	// Next returns the first time after after that the trigger fires.
	Next(def api.AutomationTrigger, after time.Time) (time.Time, error)
}

// RefChecker is implemented by a trigger whose data offers more than the
// references every trigger has (trigger.type, trigger.firedAt and, for a
// trigger with a record, trigger.record.id and trigger.record.values.<id>).
// path is the reference after "trigger". It returns false for a path it does
// not offer.
type RefChecker interface {
	CheckRef(ctx context.Context, env *Env, def api.AutomationTrigger, path []string) (bool, error)
}

// Action is one type of action: one step of a run.
type Action interface {
	// Validate checks the action's settings against the base as it is now.
	// index is the action's place in the list; it may refer to the output
	// of the steps before it only.
	Validate(ctx context.Context, env *Env, index int, def *api.AutomationAction) error
	// Run carries the action out as run.Owner. It returns what it was given,
	// after references were resolved, and what it produced; both are kept
	// in the run history, and the output is what later steps refer to as
	// steps.<index>.
	Run(ctx context.Context, run *Run, def api.AutomationAction) (input, output map[string]any, err error)
}

// StepRefChecker is implemented by an action whose output later steps may
// refer to. path is the reference after "steps.<index>".
type StepRefChecker interface {
	CheckStepRef(ctx context.Context, env *Env, def api.AutomationAction, path []string) (bool, error)
}

// ------------------------------------------------------------- validation

// Env is what validating an automation sees: the base, the person saving the
// automation (or, when a run starts, its owner), and the automation's own
// trigger and actions.
type Env struct {
	s           *Service
	Actor       auth.Actor
	BaseID      uuid.UUID
	WorkspaceID uuid.UUID
	Trigger     api.AutomationTrigger
	Actions     []api.AutomationAction
	tables      map[uuid.UUID]tables.Table
	// running is set when a run starts rather than when the automation is
	// saved: checks that reach outside the server, such as resolving a
	// URL's host, are left to the step itself then.
	running bool
	// includePersonal says whether the automation may read personal fields
	// (M6-A19); without it they are not in the tables it sees.
	includePersonal bool
}

// Table returns a live table of the base with the fields the actor's role
// may see there (granular permissions, docs/PERMISSIONS.md): an automation
// cannot name a table or field hidden from whoever saves or owns it.
func (e *Env) Table(ctx context.Context, id uuid.UUID) (tables.Table, error) {
	if t, ok := e.tables[id]; ok {
		return t, nil
	}
	t, err := e.s.tables.Get(ctx, e.Actor, id, authz.ActionRead)
	if kernel.AsNotFound(err) || (err == nil && t.BaseID != e.BaseID) {
		return tables.Table{}, kernel.Invalid("A table the automation names is not in this base.")
	}
	if err != nil {
		return tables.Table{}, err
	}
	if !e.includePersonal {
		t = t.WithoutPersonal()
	}
	e.tables[id] = t
	return t, nil
}

// Field returns a live field of a table of the base.
func (e *Env) Field(ctx context.Context, tableID, fieldID uuid.UUID) (tables.Table, tables.Field, error) {
	t, err := e.Table(ctx, tableID)
	if err != nil {
		return tables.Table{}, tables.Field{}, err
	}
	f, ok := t.Field(fieldID)
	if !ok {
		if t.ReadsPersonal(fieldID) {
			return tables.Table{}, tables.Field{}, kernel.Forbidden(
				"The automation reads personal data. Turn on \"include personal data\", which needs the permission to see it.")
		}
		return tables.Table{}, tables.Field{}, kernel.Invalid(fmt.Sprintf("The table \"%s\" has no field %s.", t.Name, fieldID))
	}
	return t, f, nil
}

// Form returns a shared form view of the base.
func (e *Env) Form(ctx context.Context, id uuid.UUID) (api.View, error) {
	v, err := e.s.views.Get(ctx, e.Actor, id)
	if kernel.AsNotFound(err) {
		return api.View{}, kernel.Invalid("The form the trigger names does not exist.")
	}
	if err != nil {
		return api.View{}, err
	}
	if v.Kind != "form" || v.Personal {
		return api.View{}, kernel.Invalid("The view the trigger names is not a shared form.")
	}
	if _, err := e.Table(ctx, v.TableID); err != nil {
		return api.View{}, err
	}
	return v, nil
}

// CheckWritable fails unless an action may set the field.
func (e *Env) CheckWritable(ctx context.Context, tableID, fieldID uuid.UUID) error {
	_, f, err := e.Field(ctx, tableID, fieldID)
	if err != nil {
		return err
	}
	typ, ok := e.s.tables.FieldType(f.Type)
	if !ok || typ.ReadOnly() {
		return kernel.Invalid(fmt.Sprintf("The field \"%s\" is filled in automatically and cannot be set.", f.Name))
	}
	return nil
}

// CheckValue checks a value of the action at index: its references must name
// data the run will have.
func (e *Env) CheckValue(ctx context.Context, index int, v api.AutomationValue) error {
	switch {
	case v.Ref != "" && v.Template != "":
		return kernel.Invalid("A value is either a reference or a template, not both.")
	case v.Ref != "":
		return e.CheckRef(ctx, index, v.Ref)
	case v.Template != "":
		refs, err := templateRefs(v.Template)
		if err != nil {
			return err
		}
		for _, ref := range refs {
			if err := e.CheckRef(ctx, index, ref); err != nil {
				return err
			}
		}
	}
	return nil
}

// CheckRef checks one reference made by the action at index.
func (e *Env) CheckRef(ctx context.Context, index int, ref string) error {
	path := strings.Split(ref, ".")
	ok, err := e.checkRef(ctx, index, path)
	if err != nil {
		return err
	}
	if !ok {
		return kernel.Invalid(fmt.Sprintf("The reference \"%s\" names nothing the run has.", ref))
	}
	return nil
}

func (e *Env) checkRef(ctx context.Context, index int, path []string) (bool, error) {
	switch path[0] {
	case "trigger":
		return e.checkTriggerRef(ctx, path[1:])
	case "steps":
		if len(path) < 3 {
			return false, nil
		}
		n, err := strconv.Atoi(path[1])
		if err != nil || n < 0 {
			return false, nil
		}
		if n >= index {
			return false, kernel.Invalid(fmt.Sprintf("Step %d can only refer to the steps before it.", index+1))
		}
		def := e.Actions[n]
		checker, ok := e.s.actions[def.Type].(StepRefChecker)
		if !ok {
			return false, nil
		}
		return checker.CheckStepRef(ctx, e, def, path[2:])
	}
	return false, nil
}

func (e *Env) checkTriggerRef(ctx context.Context, path []string) (bool, error) {
	if len(path) == 1 && (path[0] == "type" || path[0] == "firedAt" || path[0] == "firedOn") {
		return true, nil
	}
	t := e.s.triggers[e.Trigger.Type]
	if len(path) >= 2 && path[0] == "record" {
		if table, _ := t.Record(e.Trigger); table != nil {
			return e.checkRecordRef(ctx, *table, path[1:])
		}
	}
	if checker, ok := t.(RefChecker); ok {
		return checker.CheckRef(ctx, e, e.Trigger, path)
	}
	return false, nil
}

// checkRecordRef checks a reference into a record of a table: "id", or
// "values.<field id>".
func (e *Env) checkRecordRef(ctx context.Context, tableID uuid.UUID, path []string) (bool, error) {
	switch {
	case len(path) == 1 && (path[0] == "id" || path[0] == "createdAt" || path[0] == "updatedAt"):
		return true, nil
	case len(path) == 2 && path[0] == "values":
		fieldID, err := uuid.Parse(path[1])
		if err != nil {
			return false, nil
		}
		if _, _, err := e.Field(ctx, tableID, fieldID); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

// validate checks a whole automation against the base as it is now, as actor.
// It cleans the trigger's and actions' settings in place.
func (s *Service) validate(ctx context.Context, actor auth.Actor, a *stored, running bool) error {
	// An automation that carries personal data is for people who may see it.
	if a.IncludePersonalData && !running {
		m, err := s.authz.MembershipIn(ctx, actor.UserID, a.WorkspaceID, a.BaseID)
		if err != nil {
			return err
		}
		if !authz.SeesPersonal(ctx, m) {
			return kernel.Forbidden("You may not see personal data, so you cannot let this automation carry it.")
		}
	}
	env := &Env{
		s: s, Actor: actor, BaseID: a.BaseID, WorkspaceID: a.WorkspaceID,
		Actions: a.Actions, tables: map[uuid.UUID]tables.Table{}, running: running,
		includePersonal: a.IncludePersonalData,
	}
	t, ok := s.triggers[a.Trigger.Type]
	if !ok {
		return kernel.Invalid(fmt.Sprintf("There is no trigger of the type \"%s\".", a.Trigger.Type))
	}
	if err := t.Validate(ctx, env, &a.Trigger); err != nil {
		return err
	}
	if a.Trigger.Type != TriggerSchedule {
		a.Trigger.DueFieldID = nil
	}
	if a.Trigger.Type != TriggerWebhookReceived {
		a.Trigger.RequireSignature = false
	}
	if a.Trigger.Type != TriggerButtonPressed {
		a.Trigger.PageID, a.Trigger.BlockID = nil, ""
	}
	env.Trigger = a.Trigger
	if a.Conditions != nil {
		table, live := t.Record(a.Trigger)
		if table == nil || !live {
			return kernel.Invalid("Conditions need a trigger that fires for a record that still exists when the run starts.")
		}
		tbl, err := env.Table(ctx, *table)
		if err != nil {
			return err
		}
		if err := s.records.ValidateViewQuery(tbl, nil, a.Conditions); err != nil {
			return kernel.Invalid("The conditions do not fit the table: " + err.Error())
		}
	}
	if len(a.Actions) > MaxActions {
		return kernel.Invalid(fmt.Sprintf("An automation has at most %d actions.", MaxActions))
	}
	if a.LoopLimit < 0 || a.LoopLimit > MaxLoopLimit {
		return kernel.Invalid(fmt.Sprintf("The loop limit is between 0 and %d.", MaxLoopLimit))
	}
	for i := range a.Actions {
		act, ok := s.actions[a.Actions[i].Type]
		if !ok {
			return kernel.Invalid(fmt.Sprintf("There is no action of the type \"%s\".", a.Actions[i].Type))
		}
		if err := act.Validate(ctx, env, i, &a.Actions[i]); err != nil {
			return kernel.Invalid(fmt.Sprintf("Step %d: %s", i+1, err.Error()))
		}
	}
	return nil
}
