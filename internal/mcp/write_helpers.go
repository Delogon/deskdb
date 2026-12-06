package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
)

// Helpers of the write tools (M6-A07): turning what an agent writes (field
// names, option labels, record labels) into what the service layer takes,
// naming the record and field of every problem, and the disk guard's gate.

// maxWriteRecords is how many records one create or update call takes.
const maxWriteRecords = 100

// maxProblems bounds the problems one answer lists.
const maxProblems = 20

// readOnlyTokenMessage is what a token without the records capability hears
// when it calls a write tool.
const readOnlyTokenMessage = "This token is read-only. Its owner can allow adding and changing records in DeskDB under API tokens."

// ------------------------------------------------------------- disk guard

type gateKey struct{}

// WriteGate returns a middleware that makes the instance's read-only mode
// (the disk guard of M5-S08) known to the write tools. /mcp is not under
// /api, so the HTTP guard does not see it: a tool that writes calls
// checkWritable and refuses with the message the API gives. Register it with
// Server.Use where the server is built.
func WriteGate(gate httpx.WriteGate) Middleware {
	return func(next Handler) Handler {
		return func(ctx context.Context, c *Call) (Result, error) {
			return next(context.WithValue(ctx, gateKey{}, gate), c)
		}
	}
}

// checkWritable refuses a write while the instance is read-only.
func checkWritable(ctx context.Context) error {
	if g, _ := ctx.Value(gateKey{}).(httpx.WriteGate); g != nil && g.ReadOnly() {
		return UserError(httpx.ReadOnlyMessage)
	}
	return nil
}

// ------------------------------------------------------------- problems

// problems collects what is wrong with a call, up to maxProblems.
type problems struct {
	list []string
	more int
}

func (p *problems) add(format string, args ...any) {
	if len(p.list) >= maxProblems {
		p.more++
		return
	}
	p.list = append(p.list, fmt.Sprintf(format, args...))
}

func (p *problems) any() bool { return len(p.list) > 0 }

func (p *problems) all() []string {
	out := slices.Clone(p.list)
	if p.more > 0 {
		out = append(out, fmt.Sprintf("... and %d more.", p.more))
	}
	if out == nil {
		out = []string{}
	}
	return out
}

func (p *problems) asError(what string) error {
	return UserErrorf("%s Nothing was changed.\n- %s\nFix these and call again.", what, strings.Join(p.all(), "\n- "))
}

// at names a record of the call's list the way the agent wrote it.
func at(list string, i int) string { return fmt.Sprintf("%s[%d]", list, i) }

// ------------------------------------------------------------- fields

// settableFields lists the fields an agent may write: not computed, not
// filled in by the system, not attachments (files cannot be uploaded here),
// and not read-only for the token's owner by a rule.
func (e *Env) settable(t tables.Table, f tables.Field) (ok bool, why string) {
	if f.Type == fieldtypes.Attachment {
		return false, "holds files, and files cannot be added through MCP"
	}
	if typ, found := e.Tables.FieldType(f.Type); found && (typ.ReadOnly() || typ.IsSystem()) {
		return false, "is filled in automatically and cannot be set"
	}
	if !t.Access.FieldWritable(f.ID) {
		return false, "is read-only for this token's owner"
	}
	return true, ""
}

func (e *Env) settableNames(t tables.Table) string {
	var names []string
	for _, f := range t.Fields {
		if ok, _ := e.settable(t, f); ok {
			names = append(names, f.Name)
		}
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// converter turns the values of the records of one call into the service
// layer's form. It remembers the lookups it made.
type converter struct {
	env    *Env
	ctx    context.Context
	table  tables.Table
	list   string
	probs  *problems
	target map[uuid.UUID]*tables.Table
	labels map[string][]uuid.UUID
	hidden []tables.Field // hiddenPersonalFields, loaded when first needed
}

func (e *Env) newConverter(ctx context.Context, t tables.Table, list string, p *problems) *converter {
	return &converter{env: e, ctx: ctx, table: t, list: list, probs: p,
		target: map[uuid.UUID]*tables.Table{}, labels: map[string][]uuid.UUID{}}
}

// record converts one record's values, keyed by field name, to values keyed by
// field id. Problems are added to the collector; the result is then not to be
// used.
func (c *converter) record(i int, values map[string]any) map[string]any {
	out := make(map[string]any, len(values))
	// Visit the fields in the table's order so that the problems are stable.
	given := make(map[uuid.UUID]string, len(values))
	byField := make(map[uuid.UUID]any, len(values))
	var unknown []string
	for name := range values {
		f, ok := c.lookup(name)
		if !ok {
			unknown = append(unknown, name)
			continue
		}
		if prev, dup := given[f.ID]; dup {
			c.probs.add("%s: the field '%s' is given twice ('%s' and '%s').", at(c.list, i), f.Name, prev, name)
			continue
		}
		given[f.ID] = name
		byField[f.ID] = values[name]
	}
	slices.Sort(unknown)
	for _, name := range unknown {
		if personal, ok := c.personalField(name); ok {
			c.probs.add("%s: the field '%s' is personal data this connection may not see in clear, so it cannot set it either. Its owner can allow personal data for the connection in DeskDB.", at(c.list, i), personal)
			continue
		}
		c.probs.add("%s: unknown field '%s'. Fields you can set in this table: %s.", at(c.list, i), name, c.env.settableNames(c.table))
	}
	for _, f := range c.table.Fields {
		raw, ok := byField[f.ID]
		if !ok {
			continue
		}
		if okSet, why := c.env.settable(c.table, f); !okSet {
			c.probs.add("%s, field '%s': this field %s.", at(c.list, i), f.Name, why)
			continue
		}
		v, msg := c.value(f, raw)
		if msg == "" {
			msg = c.validate(f, v)
		}
		if msg != "" {
			c.probs.add("%s, field '%s': %s", at(c.list, i), f.Name, msg)
			continue
		}
		out[f.ID.String()] = v
	}
	return out
}

// personalField names a personal field the token does not get in clear and
// may know of: one it reads in a reduced form, or one its owner sees
// (hiddenPersonalFields). Writing it is refused by the records service too
// (review AS1); here the agent is told why instead of "unknown field".
func (c *converter) personalField(ref string) (string, bool) {
	if f, err := fieldByRef(c.table.WithReduced(), ref); err == nil && c.table.Access.PersonalOnlyHidden(f.ID) {
		return f.Name, true
	}
	if c.hidden == nil {
		c.hidden = c.env.hiddenPersonalFields(c.ctx, c.table)
		if c.hidden == nil {
			c.hidden = []tables.Field{}
		}
	}
	id, isID := parseID(ref)
	for _, f := range c.hidden {
		if (isID && f.ID == id) || (!isID && strings.EqualFold(f.Name, ref)) {
			return f.Name, true
		}
	}
	return "", false
}

// lookup finds a visible field by name (exact, then ignoring case) or id.
func (c *converter) lookup(ref string) (tables.Field, bool) {
	f, err := fieldByRef(c.table, ref)
	return f, err == nil
}

// validate runs the field type's own check on the converted value, so that the
// message can name the record and the field.
func (c *converter) validate(f tables.Field, v any) string {
	typ, ok := c.env.Tables.FieldType(f.Type)
	if !ok {
		return ""
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return "the value cannot be read as JSON."
	}
	if _, err := typ.ValidateValue(f.Options, raw); err != nil {
		if msg, ok := toolErrorText(err); ok {
			return msg + " (field type: " + string(f.Type) + ")"
		}
		return "the value is not valid for a field of type " + string(f.Type) + "."
	}
	return ""
}

// value converts one value; a non-empty message says what is wrong.
func (c *converter) value(f tables.Field, raw any) (any, string) {
	if raw == nil {
		return nil, ""
	}
	switch f.Type {
	case fieldtypes.SingleSelect:
		s, ok := raw.(string)
		if !ok {
			return nil, "give the option's name as text, for example \"" + firstOption(f) + "\". " + optionList(f)
		}
		id, msg := optionByLabel(f, s)
		if msg != "" {
			return nil, msg
		}
		return id, ""
	case fieldtypes.MultiSelect:
		items, ok := stringList(raw)
		if !ok {
			return nil, "give a list of option names. " + optionList(f)
		}
		ids := make([]string, 0, len(items))
		for _, s := range items {
			id, msg := optionByLabel(f, s)
			if msg != "" {
				return nil, msg
			}
			ids = append(ids, id)
		}
		return ids, ""
	case fieldtypes.Link:
		items, ok := stringList(raw)
		if !ok {
			return nil, "give the linked records' names or ids as text, or a list of them."
		}
		ids := make([]string, 0, len(items))
		for _, s := range items {
			id, msg := c.linkTarget(f, s)
			if msg != "" {
				return nil, msg
			}
			ids = append(ids, id.String())
		}
		return ids, ""
	}
	return raw, ""
}

// stringList accepts one string or a list of strings.
func stringList(raw any) ([]string, bool) {
	switch v := raw.(type) {
	case string:
		return []string{v}, true
	case []any:
		out := make([]string, 0, len(v))
		for _, x := range v {
			s, ok := x.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	}
	return nil, false
}

func selectOptionsOf(f tables.Field) []fieldtypes.SelectOption {
	var o struct {
		Options []fieldtypes.SelectOption `json:"options"`
	}
	_ = json.Unmarshal(f.Options, &o)
	return o.Options
}

func optionList(f tables.Field) string {
	opts := selectOptionsOf(f)
	names := make([]string, len(opts))
	for i, o := range opts {
		names[i] = o.Name
	}
	if len(names) == 0 {
		return "This field has no options yet."
	}
	return "Options: " + strings.Join(names, ", ") + "."
}

func firstOption(f tables.Field) string {
	if opts := selectOptionsOf(f); len(opts) > 0 {
		return opts[0].Name
	}
	return "Open"
}

// optionByLabel finds an option by its name, ignoring case, or by its id.
func optionByLabel(f tables.Field, label string) (string, string) {
	opts := selectOptionsOf(f)
	label = strings.TrimSpace(label)
	for _, o := range opts {
		if o.Name == label {
			return o.ID, ""
		}
	}
	for _, o := range opts {
		if strings.EqualFold(o.Name, label) {
			return o.ID, ""
		}
	}
	for _, o := range opts {
		if o.ID == label {
			return o.ID, ""
		}
	}
	return "", fmt.Sprintf("'%s' is not an option of this field. %s", label, optionList(f))
}

// linkTarget resolves one linked record: by id, or by the label of the linked
// record when exactly one record has it.
func (c *converter) linkTarget(f tables.Field, ref string) (uuid.UUID, string) {
	ref = strings.TrimSpace(ref)
	var opts api.LinkFieldOptions
	if err := json.Unmarshal(f.Options, &opts); err != nil || opts.TargetTableID == uuid.Nil {
		return uuid.Nil, "this link field has no target table."
	}
	if id, ok := parseID(ref); ok {
		return id, ""
	}
	t, ok := c.target[opts.TargetTableID]
	if !ok {
		got, err := c.env.Tables.Get(c.ctx, c.env.Actor, opts.TargetTableID, authz.ActionRead)
		if err != nil {
			c.target[opts.TargetTableID] = nil
			return uuid.Nil, "the table this field links to is not available to this token, so records cannot be named by label. Give record ids."
		}
		t = &got
		c.target[opts.TargetTableID] = t
	}
	if t == nil {
		return uuid.Nil, "the table this field links to is not available to this token, so records cannot be named by label. Give record ids."
	}
	var primary *tables.Field
	for i := range t.Fields {
		if t.Fields[i].IsPrimary {
			primary = &t.Fields[i]
			break
		}
	}
	if primary == nil {
		return uuid.Nil, "the linked table has no primary field to look a label up in. Give record ids."
	}
	key := opts.TargetTableID.String() + "\x00" + strings.ToLower(ref)
	ids, seen := c.labels[key]
	if !seen {
		var err error
		ids, err = c.findByLabel(*t, *primary, ref)
		if err != nil {
			return uuid.Nil, "the linked record '" + ref + "' could not be looked up: " + errorText(err)
		}
		c.labels[key] = ids
	}
	switch len(ids) {
	case 1:
		return ids[0], ""
	case 0:
		return uuid.Nil, fmt.Sprintf("no record of '%s' is called '%s'. Find its id with deskdb_query_records and give the id.", t.Name, ref)
	default:
		shown := make([]string, 0, 5)
		for _, id := range ids[:min(len(ids), 5)] {
			shown = append(shown, id.String())
		}
		return uuid.Nil, fmt.Sprintf("several records of '%s' are called '%s' (ids: %s). Give the id of the one you mean.", t.Name, ref, strings.Join(shown, ", "))
	}
}

// findByLabel returns the records whose primary value is the label: an exact
// match first, else one that differs only in case.
func (c *converter) findByLabel(t tables.Table, primary tables.Field, label string) ([]uuid.UUID, error) {
	pid := primary.ID
	page, err := c.env.Records.Query(c.ctx, c.env.Actor, t.ID, records.Query{
		FieldIDs: []uuid.UUID{pid}, Limit: 6,
		Filter: &api.Filter{Operator: "eq", FieldID: &pid, Value: label},
	})
	if err != nil {
		return nil, err
	}
	if len(page.Records) == 0 {
		page, err = c.env.Records.Query(c.ctx, c.env.Actor, t.ID, records.Query{
			FieldIDs: []uuid.UUID{pid}, Limit: 200,
			Filter: &api.Filter{Operator: "contains", FieldID: &pid, Value: label},
		})
		if err != nil {
			return nil, err
		}
		var keep []api.Record
		for _, r := range page.Records {
			if s, ok := r.Values[pid.String()].(string); ok && strings.EqualFold(strings.TrimSpace(s), label) {
				keep = append(keep, r)
			}
		}
		page.Records = keep
	}
	ids := make([]uuid.UUID, len(page.Records))
	for i, r := range page.Records {
		ids[i] = r.ID
	}
	return ids, nil
}

func errorText(err error) string {
	if msg, ok := toolErrorText(err); ok {
		return msg
	}
	return "the lookup failed"
}

// ------------------------------------------------------------- service errors

// problemError says whether err is a refusal of the request's content (as
// opposed to a failure of the server or a refusal of the whole call, such as
// the safety snapshot's).
func problemError(err error) bool {
	var (
		invalid   *kernel.InvalidError
		forbidden *kernel.ForbiddenError
		conflict  *kernel.ConflictError
		notFound  *kernel.NotFoundError
	)
	return errors.As(err, &invalid) || errors.As(err, &forbidden) || errors.As(err, &conflict) || errors.As(err, &notFound)
}

// explain turns a refusal of a batch into problems that name the record: it
// asks the service about each record on its own, as a dry run, and lists the
// ones it refuses. When no single record is at fault the original error goes
// to the agent unchanged (a safety snapshot that could not be taken, a limit).
func explain(err error, list string, n int, probe func(i int) error) (*problems, error) {
	if !problemError(err) {
		return nil, err
	}
	p := &problems{}
	for i := 0; i < n; i++ {
		perr := probe(i)
		if perr == nil {
			continue
		}
		if !problemError(perr) {
			return nil, perr
		}
		msg, _ := toolErrorText(perr)
		p.add("%s: %s", at(list, i), msg)
	}
	if !p.any() {
		return nil, err
	}
	return p, nil
}

// ------------------------------------------------------------- answers

type diffLine struct {
	Record string       `json:"record"`
	Label  string       `json:"label,omitempty"`
	Action string       `json:"action"`
	Table  string       `json:"table,omitempty"`
	Fields []fieldDelta `json:"fields"`
}

type fieldDelta struct {
	Field string `json:"field"`
	From  any    `json:"from"`
	To    any    `json:"to"`
}

func shown(v api.RecordHistoryValue) any {
	if len(v.Items) == 0 {
		return v.Value
	}
	labels := make([]string, len(v.Items))
	for i, it := range v.Items {
		labels[i] = it.Label
	}
	if _, many := v.Value.([]any); !many && len(labels) == 1 {
		return labels[0]
	}
	return labels
}

func diffLines(diffs []api.ChangeDiff) []diffLine {
	out := make([]diffLine, 0, len(diffs))
	for _, d := range diffs {
		l := diffLine{Record: d.RecordID.String(), Label: d.Label, Action: d.Action, Table: d.TableName, Fields: make([]fieldDelta, 0, len(d.Changes))}
		for _, ch := range d.Changes {
			l.Fields = append(l.Fields, fieldDelta{Field: ch.FieldName, From: shown(ch.Old), To: shown(ch.New)})
		}
		out = append(out, l)
	}
	return out
}

type dryRunAnswer struct {
	DryRun      bool       `json:"dryRun"`
	WouldChange int        `json:"wouldChange"`
	Sample      []diffLine `json:"sample"`
	Problems    []string   `json:"problems"`
	Note        string     `json:"note"`
}

const dryRunNote = "Nothing was written. Call again without dry_run to make the change."

func dryRunResult(r api.DryRunResult, probs []string) Result {
	if probs == nil {
		probs = []string{}
	}
	return Object(dryRunAnswer{DryRun: true, WouldChange: r.WouldChange, Sample: diffLines(r.Sample),
		Problems: append(probs, r.Problems...), Note: dryRunNote})
}

// undoLine is the one sentence that says how to take a change back.
func undoLine(changeID uuid.UUID) string {
	return "To take this back, call deskdb_undo with change_id " + changeID.String() + "."
}

type writeAnswer struct {
	ChangeID   string      `json:"changeId,omitempty"`
	Count      int         `json:"count"`
	CreatedIDs []uuid.UUID `json:"createdIds,omitempty"`
	UpdatedIDs []uuid.UUID `json:"updatedIds,omitempty"`
	Undo       string      `json:"undo,omitempty"`
	Warning    string      `json:"warning,omitempty"`
	Note       string      `json:"note,omitempty"`
}

// finishWrite builds the answer of a write from the change it made.
func finishWrite(change *history.Change, a writeAnswer) Result {
	a.Warning = change.Warning()
	if change.Written() {
		a.ChangeID = change.ID.String()
		a.Undo = undoLine(change.ID)
	}
	return Object(a)
}

// tooManyRecords is the refusal of a call with too many records.
func checkCount(list string, n int) error {
	switch {
	case n == 0:
		return UserErrorf("'%s' is empty. Give at least one record.", list)
	case n > maxWriteRecords:
		return UserErrorf("A call takes at most %d records and '%s' has %d. Split it into calls of up to %d records; nothing was changed.", maxWriteRecords, list, n, maxWriteRecords)
	}
	return nil
}
