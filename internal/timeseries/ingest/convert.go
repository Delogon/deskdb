package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
)

// TimeFormat says how the time of a reading is written; the request states
// it, it is never guessed.
type TimeFormat string

// The time formats.
const (
	TimeISO    TimeFormat = "iso8601"
	TimeUnix   TimeFormat = "unix"
	TimeUnixMs TimeFormat = "unix_ms"
)

// column is what a key of the body means for the table.
type column struct {
	// id is the field id the value is stored under (also for a field the
	// requester cannot see: the write then refuses it as for any write).
	id    string
	field tables.Field
	known bool // a field the requester sees
	time  bool
	ref   *refTarget
}

// refTarget is the table a reference field points at.
type refTarget struct {
	tableID uuid.UUID
}

// plan maps the keys of a body to the fields of the table.
type plan struct {
	t      tables.Table
	byName map[string]*column
	cache  map[string]*column
	unit   TimeFormat
	now    func() time.Time
}

func newPlan(t tables.Table, unit TimeFormat) *plan {
	p := &plan{t: t, byName: map[string]*column{}, cache: map[string]*column{}, unit: unit, now: time.Now}
	lower := map[string][]*column{}
	for _, f := range t.Fields {
		c := &column{id: f.ID.String(), field: f, known: true, time: t.IsTimeField(f.ID)}
		if f.Type == fieldtypes.Reference {
			if target, ok := fieldtypes.ReferenceTarget(f.Options); ok {
				c.ref = &refTarget{tableID: target}
			}
		}
		p.byName[f.Name] = c
		p.cache[f.ID.String()] = c
		lower[strings.ToLower(f.Name)] = append(lower[strings.ToLower(f.Name)], c)
	}
	for name, cols := range lower {
		if _, taken := p.byName[name]; !taken && len(cols) == 1 {
			p.byName[name] = cols[0]
		}
	}
	return p
}

// column finds the column of a key: a field name, or a field id. It returns
// nil for a key that names nothing the requester may write.
func (p *plan) column(key string) *column {
	if c, ok := p.cache[key]; ok {
		return c
	}
	k := strings.TrimSpace(key)
	c := p.byName[k]
	if c == nil {
		if c = p.byName[strings.ToLower(k)]; c == nil {
			if id, err := uuid.Parse(k); err == nil {
				// Not a field the requester sees: the write refuses it the
				// way it refuses any such value (a personal field is 403).
				c = &column{id: id.String()}
			}
		}
	}
	p.cache[key] = c
	return c
}

// labels resolves the labels of reference fields, once per batch.
type labels struct {
	actor    auth.Actor
	tables   *tables.Service
	records  *records.Service
	resolved map[string]refAnswer
}

type refAnswer struct {
	id  uuid.UUID
	err string
}

// maxLabels bounds the different labels one batch may resolve.
const maxLabels = 2000

func (l *labels) resolve(ctx context.Context, target uuid.UUID, label string) (uuid.UUID, string) {
	key := target.String() + "\x00" + label
	if a, ok := l.resolved[key]; ok {
		return a.id, a.err
	}
	// The cap comes before the lookup, so a batch of endless new labels
	// costs no query once it is reached.
	if len(l.resolved) >= maxLabels {
		return uuid.Nil, fmt.Sprintf("The batch names more than %d different labels; send the ids of the records instead.", maxLabels)
	}
	a := l.lookup(ctx, target, label)
	l.resolved[key] = a
	return a.id, a.err
}

func (l *labels) lookup(ctx context.Context, target uuid.UUID, label string) refAnswer {
	t, err := l.tables.Get(ctx, l.actor, target, authz.ActionRead)
	if err != nil {
		return refAnswer{err: "The field points at a table you cannot read, so a label cannot be resolved. Send the id of the record."}
	}
	var primary *tables.Field
	for i := range t.Fields {
		if t.Fields[i].IsPrimary {
			primary = &t.Fields[i]
		}
	}
	if primary == nil {
		return refAnswer{err: "The table the field points at has no label you can read. Send the id of the record."}
	}
	pid := primary.ID
	page, err := l.records.Query(ctx, l.actor, target, records.Query{
		FieldIDs: []uuid.UUID{pid}, Limit: 2,
		Filter: &api.Filter{Operator: "eq", FieldID: &pid, Value: label},
	})
	if err != nil {
		return refAnswer{err: "The label \"" + label + "\" could not be looked up. Send the id of the record."}
	}
	// The filter may be case-insensitive: keep the exact matches when it
	// found more than one.
	hits := page.Records
	switch len(hits) {
	case 0:
		return refAnswer{err: "No record is labelled \"" + label + "\"."}
	case 1:
		return refAnswer{id: hits[0].ID}
	}
	var exact []api.Record
	for _, r := range hits {
		if s, ok := r.Values[pid.String()].(string); ok && strings.TrimSpace(s) == label {
			exact = append(exact, r)
		}
	}
	if len(exact) == 1 {
		return refAnswer{id: exact[0].ID}
	}
	return refAnswer{err: "More than one record is labelled \"" + label + "\". Send the id of the record."}
}

var null = json.RawMessage("null")

// value turns what the body holds for a column into the JSON value of the
// field. It returns a problem as text.
func (p *plan) value(ctx context.Context, lb *labels, c *column, raw json.RawMessage, text string, csv bool) (json.RawMessage, string) {
	switch {
	case c.time:
		return p.timeValue(raw, text, csv)
	case c.ref != nil:
		s, ok := textOf(raw, text, csv)
		if !ok {
			return nil, "A reference is the id or the label of a record."
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return null, ""
		}
		if id, err := uuid.Parse(s); err == nil {
			return quote(id.String()), ""
		}
		id, why := lb.resolve(ctx, c.ref.tableID, s)
		if why != "" {
			return nil, why
		}
		return quote(id.String()), ""
	case !csv:
		return raw, ""
	case !c.known:
		return quote(text), ""
	}
	return csvValue(c.field.Type, text), ""
}

func textOf(raw json.RawMessage, text string, csv bool) (string, bool) {
	if csv {
		return text, true
	}
	if isNull(raw) {
		return "", true
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

func isNull(raw json.RawMessage) bool { return len(raw) == 0 || string(raw) == "null" }

func quote(s string) json.RawMessage {
	b, _ := json.Marshal(s)
	return b
}

// csvValue is the JSON value of the text of a CSV cell for a field type.
func csvValue(typ fieldtypes.ID, text string) json.RawMessage {
	s := strings.TrimSpace(text)
	if s == "" {
		return null
	}
	switch typ {
	case fieldtypes.Number, fieldtypes.Rating:
		if _, err := strconv.ParseFloat(s, 64); err == nil && !strings.ContainsAny(s, "xXpP_") && !strings.HasPrefix(s, "+") {
			return json.RawMessage(s)
		}
	case fieldtypes.Checkbox:
		switch strings.ToLower(s) {
		case "true", "yes", "1", "x":
			return json.RawMessage("true")
		case "false", "no", "0":
			return json.RawMessage("false")
		}
	case fieldtypes.MultiSelect:
		if strings.HasPrefix(s, "[") {
			return json.RawMessage(s)
		}
		parts := strings.Split(s, ";")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		b, _ := json.Marshal(parts)
		return b
	}
	return quote(text)
}

// timeValue gives the time of a reading as the ISO 8601 text the field takes.
func (p *plan) timeValue(raw json.RawMessage, text string, csv bool) (json.RawMessage, string) {
	if !csv && isNull(raw) {
		return null, ""
	}
	if p.unit == TimeISO || p.unit == "" {
		if csv {
			if strings.TrimSpace(text) == "" {
				return null, ""
			}
			return quote(strings.TrimSpace(text)), ""
		}
		return raw, ""
	}
	s := strings.TrimSpace(text)
	if !csv {
		s = strings.Trim(strings.TrimSpace(string(raw)), `"`)
	}
	if s == "" {
		return null, ""
	}
	t, ok := parseUnix(s, p.unit == TimeUnixMs)
	if !ok {
		unit := "seconds"
		if p.unit == TimeUnixMs {
			unit = "milliseconds"
		}
		return nil, "The time is not a number of Unix " + unit + "."
	}
	return quote(t.Format(time.RFC3339Nano)), ""
}

// parseUnix reads a Unix time in seconds or milliseconds, with or without a
// fraction, exactly (no floating point).
func parseUnix(s string, ms bool) (time.Time, bool) {
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" || len(whole) > 15 || len(frac) > 9 {
		return time.Time{}, false
	}
	n, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	var fn int64
	if frac != "" {
		if fn, err = strconv.ParseInt(frac, 10, 64); err != nil || fn < 0 {
			return time.Time{}, false
		}
		for i := len(frac); i < 9; i++ {
			fn *= 10
		}
	}
	if neg {
		return time.Time{}, false
	}
	if ms {
		// fn is a fraction of a millisecond, in nanoseconds of it.
		return time.Unix(0, n*int64(time.Millisecond)+fn/1000).UTC(), true
	}
	return time.Unix(n, fn).UTC(), true
}
