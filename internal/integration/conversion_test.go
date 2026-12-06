package integration

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
)

func TestPreviewAndConfirmFieldConversion(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Conversions")
	table := createTable(admin, base.ID, "Samples")
	amount := addField(admin, table.ID, "Amount", "number", nil)
	numberText := addField(admin, table.ID, "Number text", "text", nil)
	dateText := addField(admin, table.ID, "Date text", "text", nil)
	choice := addField(admin, table.ID, "Stage", "singleSelect", map[string]any{
		"options": []map[string]string{{"name": "Open", "color": "#2457e6"}},
	})
	option := optionIDs(choice)["Open"]
	if !slices.Contains(choice.ConversionTargets, "multiSelect") {
		t.Fatalf("single-select did not advertise multi-select: %v", choice.ConversionTargets)
	}
	for id, value := range map[string]any{numberText.ID.String(): "unknown", choice.ID.String(): option} {
		admin.ok(http.MethodPatch, url("fields", id), map[string]any{"defaultValue": value}, nil)
	}

	records := addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{
			amount.ID.String():     json.RawMessage("9007199254740993"),
			numberText.ID.String(): " +00012.50 ",
			dateText.ID.String():   "2024-02-29",
			choice.ID.String():     option,
		}},
		{Values: map[string]any{
			numberText.ID.String(): "unknown",
			dateText.ID.String():   "2025-02-29",
		}},
		{Values: map[string]any{numberText.ID.String(): "0.001"}},
	})

	preview := func(field api.Field, target string, opts any) api.FieldConversionPreview {
		t.Helper()
		var result api.FieldConversionPreview
		admin.ok(http.MethodPost, url("fields", field.ID.String(), "conversion", "preview"),
			map[string]any{"type": target, "options": opts}, &result)
		return result
	}
	confirm := func(field api.Field, target string, opts any, token string) api.Field {
		t.Helper()
		var result api.Field
		admin.ok(http.MethodPost, url("fields", field.ID.String(), "conversion"),
			map[string]any{"type": target, "options": opts, "token": token}, &result)
		return result
	}
	wantCounts := func(p api.FieldConversionPreview, converted, empty, lost int64) {
		t.Helper()
		if p.ConvertedRows != converted || p.EmptyRows != empty || p.LossyRows != lost || p.Token == "" {
			t.Fatalf("preview = %+v, want %d converted, %d empty, %d lost", p, converted, empty, lost)
		}
	}

	decimal := map[string]any{"format": "decimal", "precision": 2}
	p := preview(numberText, "number", decimal)
	wantCounts(p, 1, 0, 2)
	if !p.DefaultCleared || len(p.Samples) != 3 || *p.Samples[0].After != "12.50" || p.Samples[1].After != nil {
		t.Fatalf("preview samples/default = %+v", p)
	}
	if got := s.columns(table.ID)[s.columnOf(numberText)].Type; got != "text" {
		t.Fatalf("preview changed the column to %s", got)
	}
	unchanged := query(admin, table.ID, api.RecordsQuery{}).Records
	if unchanged[0].Values[numberText.ID.String()] != " +00012.50 " {
		t.Fatalf("preview changed stored values: %v", unchanged[0])
	}
	updateRecords(admin, table.ID, api.RecordPatch{ID: records[1].ID, Values: map[string]any{numberText.ID.String(): "44"}})
	admin.send(http.MethodPost, url("fields", numberText.ID.String(), "conversion"),
		map[string]any{"type": "number", "options": decimal, "token": p.Token}).refused(http.StatusConflict, "Preview")
	p = preview(numberText, "number", decimal)
	wantCounts(p, 2, 0, 1)
	if got := confirm(numberText, "number", decimal, p.Token); got.Type != "number" || got.DefaultValue != nil {
		t.Fatalf("converted field = %+v", got)
	}

	p = preview(dateText, "date", nil)
	wantCounts(p, 1, 1, 1)
	confirm(dateText, "date", nil, p.Token)

	p = preview(amount, "text", nil)
	wantCounts(p, 1, 2, 0)
	if *p.Samples[0].After != "9007199254740993" {
		t.Fatalf("preview lost digits: %+v", p.Samples[0])
	}
	confirm(amount, "text", nil, p.Token)

	p = preview(choice, "multiSelect", nil)
	wantCounts(p, 3, 0, 0)
	converted := confirm(choice, "multiSelect", nil, p.Token)
	if !sameJSON(converted.Options, choice.Options) || !sameJSON(converted.DefaultValue, []string{option}) {
		t.Fatalf("select conversion changed its options or default: %+v", converted)
	}

	after := query(admin, table.ID, api.RecordsQuery{}).Records
	if after[0].Values[amount.ID.String()] != "9007199254740993" ||
		after[0].Values[dateText.ID.String()] != "2024-02-29" ||
		!sameJSON(after[0].Values[choice.ID.String()], []string{option}) ||
		!sameJSON(after[0].Values[numberText.ID.String()], 12.5) {
		t.Fatalf("converted row = %+v", after[0])
	}
	if after[1].Values[dateText.ID.String()] != nil || after[2].Values[numberText.ID.String()] != nil {
		t.Fatalf("values that cannot convert were not cleared: %+v", after)
	}
}

func TestConversionPreviewRespectsFieldConstraints(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Conversions")
	table := createTable(admin, base.ID, "Samples")
	field := addField(admin, table.ID, "Code", "text", nil)
	admin.ok(http.MethodPatch, url("fields", field.ID.String()), map[string]bool{"required": true, "unique": true}, nil)
	rows := addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{field.ID.String(): "1"}},
		{Values: map[string]any{field.ID.String(): "001"}},
		{Values: map[string]any{field.ID.String(): "unknown"}},
	})

	var p api.FieldConversionPreview
	preview := func() {
		admin.ok(http.MethodPost, url("fields", field.ID.String(), "conversion", "preview"), map[string]any{"type": "number"}, &p)
	}
	confirm := func() response {
		return admin.send(http.MethodPost, url("fields", field.ID.String(), "conversion"), map[string]any{"type": "number", "token": p.Token})
	}
	preview()
	if p.BlockedReason == "" || p.LossyRows != 1 {
		t.Fatalf("required conversion was not blocked: %+v", p)
	}
	confirm().refused(http.StatusConflict, "required")

	updateRecords(admin, table.ID, api.RecordPatch{ID: rows[2].ID, Values: map[string]any{field.ID.String(): "2"}})
	preview()
	if p.BlockedReason == "" || p.LossyRows != 0 {
		t.Fatalf("duplicate conversion was not blocked: %+v", p)
	}
	confirm().refused(http.StatusConflict, "unique")
	confirm().refused(http.StatusConflict, "unique")
	if got := fieldNamed(admin, getTable(admin, table.ID), "Code").Type; got != "text" {
		t.Fatalf("failed conversion left the field as %s", got)
	}
}
