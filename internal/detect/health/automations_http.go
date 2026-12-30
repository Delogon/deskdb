package health

// The dry run, accepting and undoing of a suggested automation. All of it
// needs the right to manage automations in the base, and a person: there is
// no MCP tool, and a request through /mcp is refused.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/detect"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/workspaces"
)

// previewRecords is how many records a dry run shows.
const previewRecords = 5

// SuggestedRecord is a record the automation would have run for.
type SuggestedRecord struct {
	ID    uuid.UUID `json:"id"`
	Label string    `json:"label" doc:"The record's primary value; empty when it has none or it is personal data."`
}

// SuggestedMember is a member a suggestion names.
type SuggestedMember struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// AutomationPreview is the dry run of a suggestion.
type AutomationPreview struct {
	Count      int               `json:"count" doc:"How often the automation would have run in the last 30 days."`
	Records    []SuggestedRecord `json:"records" nullable:"false" doc:"Up to five of the records, those the caller may read."`
	Recipients []SuggestedMember `json:"recipients" nullable:"false" doc:"Who would be notified, or the member the value names."`
}

// AutomationAccept names the automation to create.
type AutomationAccept struct {
	Name    string `json:"name" minLength:"1" maxLength:"200" doc:"The automation's name, in the accepter's language."`
	Subject string `json:"subject,omitempty" maxLength:"200" doc:"The title of a notification it sends. The name when empty."`
}

// AutomationAccepted says what accepting made.
type AutomationAccepted struct {
	AutomationID *uuid.UUID `json:"automationId,omitempty" doc:"The new automation, turned off and owned by the caller."`
	FieldID      *uuid.UUID `json:"fieldId,omitempty" doc:"The field that got a default value."`
}

type suggestion struct {
	f automationFound
	// t is the table as the system sees it, mine as the caller does.
	t, mine tables.Table
}

// find loads a suggestion for actor, or says it does not exist: also when a
// field it is about is hidden from them.
func (s *Automations) find(ctx context.Context, actor auth.Actor, baseID, tableID uuid.UUID, key string) (suggestion, error) {
	var out suggestion
	mine, err := s.d.Tables.Get(ctx, actor, tableID, authz.ActionRead)
	if err != nil {
		return out, err
	}
	if mine.BaseID != baseID {
		return out, kernel.NotFound("table")
	}
	if err := s.d.Authz.CheckIn(ctx, actor.UserID, mine.WorkspaceID, baseID, authz.ActionAutomationManage); err != nil {
		return out, err
	}
	var raw []byte
	err = s.d.Pool.QueryRow(ctx, `SELECT data FROM deskdb.automation_suggestions WHERE table_id = $1 AND key = $2`, tableID, key).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, kernel.NotFound("suggestion")
	}
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(raw, &out.f); err != nil {
		return out, err
	}
	for _, id := range out.f.fields() {
		if !mine.Access.FieldVisible(id) {
			return out, kernel.NotFound("suggestion")
		}
	}
	if out.t, err = s.d.Tables.Load(ctx, tableID); err != nil {
		return out, err
	}
	out.mine = mine
	return out, nil
}

// current refuses a suggestion that the table no longer fits.
func (s *Automations) current(ctx context.Context, c suggestion) error {
	existing, err := s.existing(ctx, c.t)
	if err != nil {
		return err
	}
	if _, ok := automationEvidence(c.t, c.f); !ok || automationCovered(existing, c.f) {
		return kernel.Conflict("This suggestion no longer applies.")
	}
	return nil
}

// Preview is the dry run of a suggestion, with the records the actor may read.
func (s *Automations) Preview(ctx context.Context, actor auth.Actor, baseID, tableID uuid.UUID, key string) (AutomationPreview, error) {
	out := AutomationPreview{Records: []SuggestedRecord{}, Recipients: []SuggestedMember{}}
	c, err := s.find(ctx, actor, baseID, tableID, key)
	if err != nil {
		return out, err
	}
	out.Count = c.f.Recent
	var primary *tables.Field
	for i := range c.mine.Fields {
		if f := c.mine.Fields[i]; f.IsPrimary && !isPersonal(c.t, f) {
			primary = &c.mine.Fields[i]
		}
	}
	for _, id := range c.f.Records {
		if len(out.Records) >= previewRecords {
			break
		}
		r, err := s.d.Records.Get(ctx, actor, tableID, id)
		if kernel.AsNotFound(err) {
			continue
		}
		if err != nil {
			return out, err
		}
		rec := SuggestedRecord{ID: id}
		if primary != nil {
			if v, ok := r.Values[primary.ID.String()].(string); ok {
				rec.Label = v
			} else if raw, ok := r.Values[primary.ID.String()].(json.RawMessage); ok {
				rec.Label = strings.Trim(string(raw), `"`)
			}
		}
		out.Records = append(out.Records, rec)
	}
	members := c.f.Recipients
	for _, raw := range []string{c.f.Value, c.f.TriggerValue} {
		if id, err := uuid.Parse(strings.Trim(raw, `"`)); err == nil {
			members = append(members, id)
		}
	}
	if len(members) > 0 {
		// Members of the workspace only: an id a select option happens to
		// look like names nobody.
		rows, err := s.d.Pool.Query(ctx, `SELECT u.id, u.name FROM deskdb.users u
			JOIN deskdb.memberships m ON m.user_id = u.id AND m.workspace_id = $2
			WHERE u.id = ANY($1) ORDER BY u.name, u.id`, members, c.t.WorkspaceID)
		if err != nil {
			return out, err
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[SuggestedMember])
		if err != nil {
			return out, err
		}
		out.Recipients = append(out.Recipients, list...)
	}
	return out, nil
}

// Accept creates the suggested automation, turned off and owned by actor, or
// sets the suggested default value (which needs the right to change the
// schema).
func (s *Automations) Accept(ctx context.Context, actor auth.Actor, baseID, tableID uuid.UUID, key string, in AutomationAccept) (AutomationAccepted, error) {
	var out AutomationAccepted
	if auth.ChannelFrom(ctx) == auth.ChannelMCP {
		return out, authz.Forbidden()
	}
	c, err := s.find(ctx, actor, baseID, tableID, key)
	if err != nil {
		return out, err
	}
	if err := s.current(ctx, c); err != nil {
		return out, err
	}
	if c.f.Pattern == detect.PatternDefault && c.f.Set == detect.SetValue {
		if _, err := s.d.Tables.UpdateField(ctx, actor, *c.f.Field, tables.FieldChanges{DefaultValue: json.RawMessage(c.f.Value)}); err != nil {
			return out, err
		}
		out.FieldID = c.f.Field
		return out, nil
	}
	draft, err := automationDraft(c, in, s.scheduleZone(ctx, c.t.WorkspaceID))
	if err != nil {
		return out, err
	}
	a, err := s.d.Automations.CreateDraft(ctx, actor, baseID, draft)
	if err != nil {
		return out, err
	}
	out.AutomationID = &a.ID
	return out, nil
}

// Undo takes the default value of an accepted suggestion off again, unless
// somebody has changed it since.
func (s *Automations) Undo(ctx context.Context, actor auth.Actor, baseID, tableID uuid.UUID, key string) error {
	if auth.ChannelFrom(ctx) == auth.ChannelMCP {
		return authz.Forbidden()
	}
	c, err := s.find(ctx, actor, baseID, tableID, key)
	if err != nil {
		return err
	}
	if c.f.Pattern != detect.PatternDefault || c.f.Set != detect.SetValue {
		return kernel.Invalid("This suggestion set no default value.")
	}
	field, ok := c.t.Field(*c.f.Field)
	if !ok || !sameJSON(field.DefaultValue, []byte(c.f.Value)) {
		return kernel.Conflict("The default value has changed since.")
	}
	_, err = s.d.Tables.UpdateField(ctx, actor, field.ID, tables.FieldChanges{ClearDefault: true})
	return err
}

func sameJSON(a, b []byte) bool {
	var x, y bytes.Buffer
	return json.Compact(&x, a) == nil && json.Compact(&y, b) == nil && bytes.Equal(x.Bytes(), y.Bytes())
}

// scheduleZone is the time zone of the workspace for a schedule. One that only
// PostgreSQL knows would be refused, so it gives the default zone.
func (s *Automations) scheduleZone(ctx context.Context, workspaceID uuid.UUID) string {
	zone := workspaces.Zone(ctx, s.d.Pool, workspaceID)
	if _, err := workspaces.Location(zone); err != nil {
		return workspaces.DefaultTimeZone
	}
	return zone
}

// automationDraft is the automation a suggestion proposes. zone is the time
// zone of its schedule.
func automationDraft(c suggestion, in AutomationAccept, zone string) (api.AutomationInput, error) {
	f, t := c.f, c.t
	out := api.AutomationInput{Name: in.Name}
	ref := func(path string) api.AutomationValue { return api.AutomationValue{Ref: path} }
	subject := in.Subject
	if subject == "" {
		subject = in.Name
	}
	// The notification names the record by its primary value, when that is
	// not personal data.
	body := ""
	for _, field := range t.Fields {
		if field.IsPrimary && !isPersonal(t, field) {
			body = "{{trigger.record.values." + field.ID.String() + "}}"
		}
	}
	notify := func(to ...api.AutomationValue) api.AutomationAction {
		a := api.AutomationAction{Type: "user.notify", To: to, Subject: &api.AutomationValue{Value: subject}}
		if body != "" {
			a.Body = &api.AutomationValue{Template: body}
		}
		return a
	}
	condition := func(field uuid.UUID, op fieldtypes.Operator, raw string) api.Filter {
		filter := api.Filter{Operator: string(op), FieldID: &field}
		if raw != "" {
			_ = json.Unmarshal([]byte(raw), &filter.Value)
		}
		return filter
	}
	update := func(v api.AutomationValue) []api.AutomationAction {
		rec := ref("trigger.record.id")
		return []api.AutomationAction{{
			Type: "record.update", TableID: &t.ID, RecordID: &rec,
			Values: map[string]api.AutomationValue{f.Field.String(): v},
		}}
	}
	var value api.AutomationValue
	switch f.Set {
	case detect.SetToday:
		value = ref("trigger.firedOn")
	case detect.SetNow:
		value = ref("trigger.firedAt")
	case detect.SetActor, detect.SetCreator:
		value = ref("trigger.actor.id")
	case detect.SetValue:
		if err := json.Unmarshal([]byte(f.Value), &value.Value); err != nil {
			return out, err
		}
	}
	switch f.Pattern {
	case detect.PatternFollowUp:
		out.Trigger = api.AutomationTrigger{Type: "record.updated", TableID: &t.ID, FieldIDs: []uuid.UUID{*f.TriggerField}}
		cond := condition(*f.TriggerField, fieldtypes.OpEq, f.TriggerValue)
		out.Conditions = &cond
		out.Actions = update(value)
	case detect.PatternDefault:
		out.Trigger = api.AutomationTrigger{Type: "record.created", TableID: &t.ID}
		cond := condition(*f.Field, fieldtypes.OpIsEmpty, "")
		out.Conditions = &cond
		out.Actions = update(value)
	case detect.PatternReminder:
		out.Trigger = api.AutomationTrigger{
			Type: "schedule", TableID: &t.ID, DueFieldID: f.DateField,
			Schedule: &api.AutomationSchedule{Cron: "0 8 * * *", TimeZone: zone},
		}
		var conds []api.Filter
		for _, id := range f.Done {
			raw, err := json.Marshal(id)
			if err != nil {
				return out, err
			}
			conds = append(conds, condition(*f.StatusField, fieldtypes.OpNeq, string(raw)))
		}
		to := ref("trigger.creator.id")
		if f.Assignee != nil {
			conds = append(conds, condition(*f.Assignee, fieldtypes.OpIsNotEmpty, ""))
			to = ref("trigger.record.values." + f.Assignee.String())
		}
		out.Conditions = &api.Filter{Operator: "and", Args: conds}
		out.Actions = []api.AutomationAction{notify(to)}
	case detect.PatternForm:
		out.Trigger = api.AutomationTrigger{Type: "form.submitted", ViewID: f.ViewID}
		var to []api.AutomationValue
		for _, id := range f.Recipients {
			to = append(to, api.AutomationValue{Value: id.String()})
		}
		out.Actions = []api.AutomationAction{notify(to...)}
	}
	return out, nil
}

// ---- REST -----------------------------------------------------------------

type suggestionInput struct {
	BaseID  uuid.UUID `path:"baseId"`
	TableID uuid.UUID `path:"tableId"`
	Key     string    `path:"key" maxLength:"32"`
}

type previewOutput struct{ Body AutomationPreview }

type acceptInput struct {
	BaseID  uuid.UUID `path:"baseId"`
	TableID uuid.UUID `path:"tableId"`
	Key     string    `path:"key" maxLength:"32"`
	Body    AutomationAccept
}

type acceptOutput struct{ Body AutomationAccepted }

// Register mounts the endpoints.
func (s *Automations) Register(srv *httpx.Server) {
	p := httpx.APIPrefix + "/bases/{baseId}/tables/{tableId}/automation-suggestions/{key}"

	preview := httpx.ProtectedOperation(http.MethodGet, p, "previewAutomationSuggestion",
		"Dry run of a suggested automation: what it would have done in the last 30 days")
	preview.Errors = append(preview.Errors, http.StatusNotFound)
	httpx.Register(srv, preview, auth.Protected(func(ctx context.Context, in *suggestionInput, actor auth.Actor) (*previewOutput, error) {
		out, err := s.Preview(ctx, actor, in.BaseID, in.TableID, in.Key)
		if err != nil {
			return nil, httpx.Err(err)
		}
		return &previewOutput{Body: out}, nil
	}))

	accept := httpx.ProtectedOperation(http.MethodPost, p+"/accept", "acceptAutomationSuggestion",
		"Create the suggested automation, turned off, or set the suggested default value")
	accept.Errors = append(accept.Errors, http.StatusNotFound, http.StatusConflict)
	httpx.Register(srv, accept, auth.Protected(func(ctx context.Context, in *acceptInput, actor auth.Actor) (*acceptOutput, error) {
		out, err := s.Accept(ctx, actor, in.BaseID, in.TableID, in.Key, in.Body)
		if err != nil {
			return nil, httpx.Err(err)
		}
		return &acceptOutput{Body: out}, nil
	}))

	undo := httpx.ProtectedOperation(http.MethodPost, p+"/undo", "undoAutomationSuggestion",
		"Take off the default value an accepted suggestion set")
	undo.DefaultStatus = http.StatusNoContent
	undo.Errors = append(undo.Errors, http.StatusNotFound, http.StatusConflict)
	httpx.Register(srv, undo, auth.Protected(func(ctx context.Context, in *suggestionInput, actor auth.Actor) (*httpx.NoContent, error) {
		if err := s.Undo(ctx, actor, in.BaseID, in.TableID, in.Key); err != nil {
			return nil, httpx.Err(err)
		}
		return &httpx.NoContent{}, nil
	}))
}
