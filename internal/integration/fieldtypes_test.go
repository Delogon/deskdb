package integration

// M8-P18: field type suggestions and the conversions that accept them.

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

const fieldTypeKind = "field.type_candidate"

func fieldTypeFindings(fs []tablehealth.FindingView) map[uuid.UUID]tablehealth.FindingView {
	out := map[uuid.UUID]tablehealth.FindingView{}
	for _, f := range fs {
		if f.Kind == fieldTypeKind {
			out[f.Fields[0].ID] = f
		}
	}
	return out
}

// acceptFieldType does what the field menu does: preview the suggested type,
// then confirm it.
func acceptFieldType(c *client, f tablehealth.FindingView) (api.FieldConversionPreview, api.Field) {
	c.t.Helper()
	body := map[string]any{"type": f.Evidence["type"], "options": f.Evidence["options"]}
	var p api.FieldConversionPreview
	c.ok(http.MethodPost, url("fields", f.Fields[0].ID.String(), "conversion", "preview"), body, &p)
	if p.BlockedReason != "" {
		c.t.Fatalf("blocked: %s", p.BlockedReason)
	}
	body["token"] = p.Token
	var got api.Field
	c.ok(http.MethodPost, url("fields", f.Fields[0].ID.String(), "conversion"), body, &got)
	return p, got
}

func TestFieldTypeSuggestionsAreOfferedAndAccepted(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	admin.ok(http.MethodPut, apiPrefix+"/workspaces/"+ws.ID.String()+"/time-zone",
		api.WorkspaceTimeZone{TimeZone: "Europe/Berlin"}, nil)
	base := createBase(admin, ws.ID, "Types")
	table := createTable(admin, base.ID, "Contracts")
	field := func(name string) api.Field { return addField(admin, table.ID, name, "text", nil) }
	state, tags, active, day, moment, amount, ambiguous, notes, mail :=
		field("State"), field("Tags"), field("Active"), field("Day"), field("Moment"),
		field("Amount"), field("Ambiguous"), field("Remarks"), field("Mail")
	main := primary(admin, table)

	const n = 24
	var inputs []api.RecordInput
	for i := range n {
		values := map[string]any{
			main.ID.String():      fmt.Sprintf("Contract %d", i),
			state.ID.String():     []string{"Offen", "Erledigt", "offen"}[i%3],
			tags.ID.String():      []string{"Kunde, Partner", "Partner", "Kunde"}[i%3],
			day.ID.String():       fmt.Sprintf("%02d.03.2026", i+1),
			moment.ID.String():    fmt.Sprintf("%02d.07.2026 12:00", i+1),
			amount.ID.String():    fmt.Sprintf("1.%03d,50", i),
			ambiguous.ID.String(): "01/02/2026",
			notes.ID.String():     fmt.Sprintf("Call number %d, then write", i),
			mail.ID.String():      fmt.Sprintf("p%d@example.org", i),
		}
		if i%2 == 0 {
			values[active.ID.String()] = "x"
		}
		inputs = append(inputs, api.RecordInput{Values: values})
	}
	addRecordsWith(admin, table.ID, inputs)

	found := fieldTypeFindings(findingsOf(admin, base.ID, table.ID))
	want := map[uuid.UUID]string{
		state.ID: "singleSelect", tags.ID: "multiSelect", active.ID: "checkbox", day.ID: "date",
		moment.ID: "dateTime", amount.ID: "number", mail.ID: "email",
	}
	if len(found) != len(want) {
		t.Fatalf("findings = %+v, want %d", found, len(want))
	}
	for id, typ := range want {
		f, ok := found[id]
		if !ok || f.Evidence["type"] != typ || f.Action != nil {
			t.Fatalf("finding for %s = %+v, want %s", id, f, typ)
		}
		if text := fmt.Sprint(f.Evidence); strings.Contains(text, "Offen") || strings.Contains(text, "Kunde") || strings.Contains(text, "example.org") {
			t.Fatalf("the evidence holds a value: %s", text)
		}
	}
	if found[state.ID].Evidence["values"] != float64(2) {
		t.Fatalf("state = %+v", found[state.ID].Evidence)
	}
	// Applying through table health is refused: a type change is previewed.
	admin.send(http.MethodPost, url("bases", base.ID.String(), "tables", table.ID.String(), "health", "actions"),
		map[string]any{"kind": fieldTypeKind, "fieldIds": []string{state.ID.String()}}).refused(http.StatusUnprocessableEntity, "nothing to apply")

	// A value added since the suggestion shows up in the preview as lost.
	addRecordsWith(admin, table.ID, []api.RecordInput{{Values: map[string]any{day.ID.String(): "next week"}}})
	for id, typ := range want {
		p, got := acceptFieldType(admin, found[id])
		for _, sample := range p.Samples {
			if (typ == "singleSelect" || typ == "multiSelect") && (sample.After == nil || *sample.After == "") {
				t.Fatalf("%s: the preview shows no option name: %+v", typ, sample)
			}
		}
		lost := int64(0)
		if id == day.ID {
			lost = 1
		}
		if p.LossyRows != lost || got.Type != typ {
			t.Fatalf("%s: preview %+v, field %+v", typ, p, got)
		}
	}

	table = getTable(admin, table.ID)
	names := func(name string) []string {
		var out []string
		for option := range optionIDs(fieldNamed(admin, table, name)) {
			out = append(out, option)
		}
		slices.Sort(out)
		return out
	}
	if got := names("State"); !slices.Equal(got, []string{"Erledigt", "Offen"}) && !slices.Equal(got, []string{"Erledigt", "offen"}) {
		t.Fatalf("state options = %v", got)
	}
	if got := names("Tags"); !slices.Equal(got, []string{"Kunde", "Partner"}) {
		t.Fatalf("tag options = %v", got)
	}
	var first map[string]any
	for _, r := range query(admin, table.ID, api.RecordsQuery{}).Records {
		if r.Values[main.ID.String()] == "Contract 0" {
			first = r.Values
		}
	}
	if first[day.ID.String()] != "2026-03-01" || first[moment.ID.String()] != "2026-07-01T10:00:00Z" ||
		first[active.ID.String()] != true || fmt.Sprint(first[amount.ID.String()]) != "1000.5" {
		t.Fatalf("converted values = %v", first)
	}
	if ids, ok := first[tags.ID.String()].([]any); !ok || len(ids) != 2 {
		t.Fatalf("tags = %v", first[tags.ID.String()])
	}
	if left := fieldTypeFindings(findingsOf(admin, base.ID, table.ID)); len(left) != 0 {
		t.Fatalf("converted fields are still suggested: %+v", left)
	}
}

// Above the threshold the conversion runs in the background: the options and
// the way the values are read survive in the job.
func TestFieldTypeConversionInTheBackground(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.BackfillThreshold = 100 })
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Types")
	table := createTable(admin, base.ID, "Rows")
	state := addField(admin, table.ID, "State", "text", nil)
	day := addField(admin, table.ID, "Day", "text", nil)
	active := addField(admin, table.ID, "Active", "text", nil)
	const n = 300
	var inputs []api.RecordInput
	for i := range n {
		values := map[string]any{
			state.ID.String(): []string{"a", "b"}[i%2],
			day.ID.String():   fmt.Sprintf("%02d.03.2026", i%28+1),
		}
		switch i % 3 {
		case 0:
			values[active.ID.String()] = "ja"
		case 1:
			values[active.ID.String()] = "nein"
		}
		inputs = append(inputs, api.RecordInput{Values: values})
	}
	addRecordsWith(admin, table.ID, inputs)

	found := fieldTypeFindings(findingsOf(admin, base.ID, table.ID))
	b := bigSetup{s: s, admin: admin, ws: ws, table: getTable(admin, table.ID), rows: n}
	for _, f := range []api.Field{state, day, active} {
		p, _ := acceptFieldType(admin, found[f.ID])
		if !p.Background || p.LossyRows != 0 {
			t.Fatalf("preview = %+v", p)
		}
		b.wait(f, "done")
	}
	got := getTable(admin, table.ID)
	for name, want := range map[string]string{"State": "singleSelect", "Day": "date", "Active": "checkbox"} {
		if f := fieldNamed(admin, got, name); f.Type != want {
			t.Fatalf("%s is %s, want %s", name, f.Type, want)
		}
	}
	options := optionIDs(fieldNamed(admin, got, "State"))
	for _, r := range query(admin, table.ID, api.RecordsQuery{}).Records {
		if id := r.Values[state.ID.String()]; id != options["a"] && id != options["b"] {
			t.Fatalf("state = %v, options %v", id, options)
		}
		if v, _ := r.Values[day.ID.String()].(string); !strings.HasPrefix(v, "2026-03-") {
			t.Fatalf("day = %v", r.Values[day.ID.String()])
		}
	}
}
