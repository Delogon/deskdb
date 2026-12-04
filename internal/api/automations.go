package api

import (
	"time"

	"github.com/google/uuid"
)

// Automation runs actions when its trigger fires and its conditions hold.
// docs/AUTOMATIONS.md describes triggers, actions and references.
type Automation struct {
	ID      uuid.UUID `json:"id"`
	BaseID  uuid.UUID `json:"baseId"`
	Name    string    `json:"name"`
	Enabled bool      `json:"enabled"`
	// OwnerID is the member whose permissions the automation runs with: the
	// last person who set it up or turned it on. It is absent when that
	// account was deleted; the automation then cannot run.
	OwnerID    *uuid.UUID         `json:"ownerId,omitempty"`
	Trigger    AutomationTrigger  `json:"trigger"`
	Conditions *Filter            `json:"conditions,omitempty" doc:"A filter, as saved views use, that the trigger's record must match."`
	Actions    []AutomationAction `json:"actions"`
	LoopLimit  int                `json:"loopLimit" doc:"How often the automation's own writes may fire it again in one chain of runs."`
	// NextRunAt is when a schedule fires next.
	NextRunAt *time.Time `json:"nextRunAt,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
}

// AutomationTrigger says what starts a run. Which settings apply depends on
// the type.
type AutomationTrigger struct {
	Type string `json:"type" enum:"record.created,record.updated,record.deleted,schedule,form.submitted"`
	// TableID is the table whose records the record triggers watch.
	TableID *uuid.UUID `json:"tableId,omitempty"`
	// FieldIDs limits record.updated to changes of these fields. Empty means
	// any field.
	FieldIDs []uuid.UUID `json:"fieldIds,omitempty" maxItems:"100"`
	// ViewID is the form view that form.submitted watches.
	ViewID   *uuid.UUID          `json:"viewId,omitempty"`
	Schedule *AutomationSchedule `json:"schedule,omitempty"`
}

// AutomationSchedule says when a schedule trigger fires: on a cron
// expression read in a time zone, or every so many minutes.
type AutomationSchedule struct {
	Cron            string `json:"cron,omitempty" maxLength:"100" doc:"Five fields: minute hour day-of-month month day-of-week."`
	IntervalMinutes int    `json:"intervalMinutes,omitempty" minimum:"0" maximum:"43200"`
	TimeZone        string `json:"timeZone,omitempty" maxLength:"64" doc:"An IANA time zone such as Europe/Berlin. Defaults to UTC."`
}

// AutomationAction is one step of a run. Which settings apply depends on the
// type.
type AutomationAction struct {
	Type    string     `json:"type" enum:"record.create,record.update,record.delete"`
	TableID *uuid.UUID `json:"tableId,omitempty"`
	// RecordID names the record that record.update and record.delete change.
	RecordID *AutomationValue `json:"recordId,omitempty"`
	// Values are what record.create and record.update set, by field id.
	Values map[string]AutomationValue `json:"values,omitempty"`
}

// AutomationValue is a fixed value, a reference to data of the run, or a
// text template with references in double braces. A reference is a path such
// as trigger.record.id, trigger.record.values.<fieldId> or
// steps.0.record.id. Without ref or template, value is used as it is.
type AutomationValue struct {
	Value    any    `json:"value,omitempty"`
	Ref      string `json:"ref,omitempty" maxLength:"200"`
	Template string `json:"template,omitempty" maxLength:"10000"`
}

// AutomationInput creates an automation.
type AutomationInput struct {
	Name       string             `json:"name" minLength:"1" maxLength:"200"`
	Enabled    bool               `json:"enabled,omitempty"`
	Trigger    AutomationTrigger  `json:"trigger"`
	Conditions *Filter            `json:"conditions,omitempty"`
	Actions    []AutomationAction `json:"actions,omitempty" maxItems:"25"`
	LoopLimit  int                `json:"loopLimit,omitempty" minimum:"0" maximum:"5"`
}

// AutomationPatch changes an automation. Only what is given changes;
// conditions of {"operator":"and","args":[]} remove the conditions.
type AutomationPatch struct {
	Name       *string             `json:"name,omitempty" minLength:"1" maxLength:"200"`
	Enabled    *bool               `json:"enabled,omitempty"`
	Trigger    *AutomationTrigger  `json:"trigger,omitempty"`
	Conditions *Filter             `json:"conditions,omitempty"`
	Actions    *[]AutomationAction `json:"actions,omitempty" maxItems:"25"`
	LoopLimit  *int                `json:"loopLimit,omitempty" minimum:"0" maximum:"5"`
}

// AutomationRun is one run of an automation.
type AutomationRun struct {
	ID           uuid.UUID `json:"id"`
	AutomationID uuid.UUID `json:"automationId"`
	Status       string    `json:"status" enum:"queued,running,succeeded,failed,skipped"`
	// Trigger is the data the trigger fired with, as references see it.
	Trigger map[string]any      `json:"trigger"`
	Steps   []AutomationRunStep `json:"steps"`
	// Error says why the run failed or was skipped.
	Error      string     `json:"error,omitempty"`
	Depth      int        `json:"depth" doc:"How many runs, one starting the next, led to this one."`
	CreatedAt  time.Time  `json:"createdAt"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	DurationMs *int64     `json:"durationMs,omitempty"`
}

// AutomationRunStep is what one action of a run did.
type AutomationRunStep struct {
	Index      int    `json:"index"`
	Type       string `json:"type"`
	Status     string `json:"status" enum:"succeeded,failed"`
	Input      any    `json:"input,omitempty"`
	Output     any    `json:"output,omitempty"`
	Error      string `json:"error,omitempty"`
	DurationMs int64  `json:"durationMs"`
}

// AutomationRunsPage is a page of runs, newest first.
type AutomationRunsPage struct {
	Runs       []AutomationRun `json:"runs"`
	NextCursor string          `json:"nextCursor,omitempty"`
}
