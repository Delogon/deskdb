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
	// IncludePersonalData says whether the automation's data carries
	// personal fields: its runs, and the payloads of its actions. Off by
	// default; turning it on needs the permission to see personal data, and
	// the data holds them only while the owner has that permission.
	IncludePersonalData bool `json:"includePersonalData,omitempty"`
	// NextRunAt is when a schedule fires next.
	NextRunAt *time.Time `json:"nextRunAt,omitempty"`
	// Webhook is where a webhook.received trigger listens.
	Webhook   *AutomationWebhook `json:"webhook,omitempty"`
	CreatedAt time.Time          `json:"createdAt"`
	UpdatedAt time.Time          `json:"updatedAt"`
}

// AutomationTrigger says what starts a run. Which settings apply depends on
// the type.
type AutomationTrigger struct {
	Type string `json:"type" enum:"record.created,record.updated,record.deleted,schedule,form.submitted,webhook.received,button.pressed"`
	// TableID is the table whose records the record triggers watch, and for
	// button.pressed the table of the record the button passes, if any.
	TableID *uuid.UUID `json:"tableId,omitempty"`
	// FieldIDs limits record.updated to changes of these fields. Empty means
	// any field.
	FieldIDs []uuid.UUID `json:"fieldIds,omitempty" maxItems:"100"`
	// ViewID is the form view that form.submitted watches.
	ViewID   *uuid.UUID          `json:"viewId,omitempty"`
	Schedule *AutomationSchedule `json:"schedule,omitempty"`
	// DueFieldID makes a schedule fire once for each record of TableID whose
	// date in this field has passed and that meets the conditions.
	DueFieldID *uuid.UUID `json:"dueFieldId,omitempty"`
	// RequireSignature makes webhook.received accept only requests signed
	// with the automation's signing secret, the way deskdb's own webhooks
	// sign theirs (docs/WEBHOOKS.md).
	RequireSignature bool `json:"requireSignature,omitempty"`
	// PageID and BlockID limit button.pressed to one button. Without them any
	// button of the base that names the automation may run it.
	PageID  *uuid.UUID `json:"pageId,omitempty"`
	BlockID string     `json:"blockId,omitempty" maxLength:"16"`
}

// AutomationWebhook is the secret address of a webhook.received trigger.
// Anyone who knows the URL can start a run, so it is a password; POST
// /automations/{id}/webhook/rotate replaces it.
type AutomationWebhook struct {
	URL string `json:"url"`
	// SigningSecret signs requests when the trigger requires a signature.
	SigningSecret string `json:"signingSecret"`
	// MaxBodyBytes is the largest request body the URL accepts.
	MaxBodyBytes int64 `json:"maxBodyBytes"`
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
	Type    string     `json:"type" enum:"record.create,record.update,record.delete,email.send,url.call,user.notify"`
	TableID *uuid.UUID `json:"tableId,omitempty"`
	// RecordID names the record that record.update and record.delete change.
	RecordID *AutomationValue `json:"recordId,omitempty"`
	// Values are what record.create and record.update set, by field id.
	Values map[string]AutomationValue `json:"values,omitempty"`
	// To are the recipients of email.send and user.notify: each is a
	// member's user id, an e-mail address (email.send only), or a reference
	// to a field holding either, such as a collaborator or e-mail field.
	To []AutomationValue `json:"to,omitempty" maxItems:"50"`
	// Subject is the e-mail's subject or the notification's title.
	Subject *AutomationValue `json:"subject,omitempty"`
	// Body is the e-mail's text, the notification's message, or what
	// url.call sends.
	Body *AutomationValue `json:"body,omitempty"`
	// URL is what url.call calls: a template, such as
	// https://example.com/hooks/{{trigger.record.id}}.
	URL string `json:"url,omitempty" maxLength:"2000"`
	// Method is url.call's HTTP method. Default POST.
	Method  string             `json:"method,omitempty" enum:"GET,POST,PUT,PATCH,DELETE"`
	Headers []AutomationHeader `json:"headers,omitempty" maxItems:"20"`
}

// AutomationHeader is a header url.call sends. A secret header's value is
// stored encrypted and never shown again: it is answered with its secretId
// only, and sending the secretId back without a value keeps it.
type AutomationHeader struct {
	Name string `json:"name" minLength:"1" maxLength:"100"`
	// Value is a template; a secret value is sent as it is.
	Value    string `json:"value,omitempty" maxLength:"4000"`
	Secret   bool   `json:"secret,omitempty"`
	SecretID string `json:"secretId,omitempty" maxLength:"64" doc:"Set by the server for a stored secret value."`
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
	// IncludePersonalData lets the automation's data carry personal fields.
	IncludePersonalData bool `json:"includePersonalData,omitempty"`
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
	// IncludePersonalData lets the automation's data carry personal fields, or stops it.
	IncludePersonalData *bool `json:"includePersonalData,omitempty"`
}

// AutomationRun is one run of an automation.
type AutomationRun struct {
	ID           uuid.UUID `json:"id"`
	AutomationID uuid.UUID `json:"automationId"`
	Status       string    `json:"status" enum:"queued,running,succeeded,failed,skipped"`
	// Test marks a run started from the builder: it acted as whoever
	// started it and does not count towards failure alerts.
	Test bool `json:"test,omitempty"`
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

// AutomationTestInput starts a test run. For a trigger with a record, the
// run uses the given record, or the first record of the table. For
// webhook.received, body is the request body the run pretends to receive.
type AutomationTestInput struct {
	RecordID *uuid.UUID `json:"recordId,omitempty"`
	Body     any        `json:"body,omitempty"`
}

// AutomationRunsPage is a page of runs, newest first.
type AutomationRunsPage struct {
	Runs       []AutomationRun `json:"runs"`
	NextCursor string          `json:"nextCursor,omitempty"`
}
