package views

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// The fields these tests configure.
var (
	formViewID    = uuid.MustParse("00000000-0000-7000-8000-0000000000f1")
	formTableID   = uuid.MustParse("00000000-0000-7000-8000-0000000000f2")
	titleFieldID  = uuid.MustParse("00000000-0000-7000-8000-0000000000f3")
	notesFieldID  = uuid.MustParse("00000000-0000-7000-8000-0000000000f4")
	priceFieldID  = uuid.MustParse("00000000-0000-7000-8000-0000000000f5")
	statusFieldID = uuid.MustParse("00000000-0000-7000-8000-0000000000f6")
	urgentFieldID = uuid.MustParse("00000000-0000-7000-8000-0000000000f7")
	filesFieldID  = uuid.MustParse("00000000-0000-7000-8000-0000000000f8")
	createdField  = uuid.MustParse("00000000-0000-7000-8000-0000000000f9")
)

const (
	bugOption     = "aaaaaaaaaa"
	featureOption = "bbbbbbbbbb"
)

func formService(t *testing.T) *Service {
	t.Helper()
	return &Service{tables: tables.New(nil, authz.New(nil), fieldtypes.NewRegistry(), tables.Options{})}
}

// formTable is a table with every kind of field a form can use, and one field
// that the table requires without a default.
func formTable(t *testing.T) tables.Table {
	t.Helper()
	selects, err := json.Marshal(map[string]any{"options": []map[string]string{
		{"id": bugOption, "name": "Bug"}, {"id": featureOption, "name": "Feature"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	number, err := json.Marshal(map[string]any{"format": "decimal", "precision": 2})
	if err != nil {
		t.Fatal(err)
	}
	return tables.Table{
		ID: formTableID, WorkspaceID: uuid.New(),
		Fields: []tables.Field{
			{ID: titleFieldID, TableID: formTableID, Name: "Title", Type: fieldtypes.Text, Ordinal: 0, IsPrimary: true, Required: true},
			{ID: notesFieldID, TableID: formTableID, Name: "Notes", Description: "Anything worth knowing", Type: fieldtypes.LongText, Ordinal: 1},
			{ID: priceFieldID, TableID: formTableID, Name: "Price", Type: fieldtypes.Number, Options: number, Ordinal: 2},
			{ID: statusFieldID, TableID: formTableID, Name: "Status", Type: fieldtypes.SingleSelect, Options: selects, Ordinal: 3},
			{ID: urgentFieldID, TableID: formTableID, Name: "Urgent", Type: fieldtypes.Checkbox, Ordinal: 4},
			{ID: filesFieldID, TableID: formTableID, Name: "Files", Type: fieldtypes.Attachment, Ordinal: 5},
			{ID: createdField, TableID: formTableID, Name: "Created", Type: fieldtypes.CreatedTime, Ordinal: 6},
		},
	}
}

// formConfigJSON marshals the form part of a view configuration.
func formConfigJSON(t *testing.T, cfg map[string]any) json.RawMessage {
	t.Helper()
	config, err := json.Marshal(map[string]any{"form": cfg})
	if err != nil {
		t.Fatal(err)
	}
	return config
}

func field(id uuid.UUID, extra ...map[string]any) map[string]any {
	out := map[string]any{"fieldId": id.String()}
	for _, values := range extra {
		for key, value := range values {
			out[key] = value
		}
	}
	return out
}

func condition(fieldID uuid.UUID, operator string, value ...string) map[string]any {
	out := map[string]any{"fieldId": fieldID.String(), "operator": operator}
	if len(value) > 0 {
		out["value"] = value[0]
	}
	return out
}

func TestFormContractKeepsSavedFormsWorking(t *testing.T) {
	svc := formService(t)
	table := formTable(t)
	// A form saved by the first form editor: fields with a label, help and
	// required flag, and nothing else.
	config := formConfigJSON(t, map[string]any{"fields": []any{
		field(titleFieldID, map[string]any{"label": "Summary", "help": "One line", "required": true}),
		field(notesFieldID),
	}})
	contract, err := svc.BuildFormContract(formViewID, "Intake", table, config)
	if err != nil {
		t.Fatalf("build contract: %v", err)
	}
	if !contract.Configured {
		t.Fatal("a saved form is configured")
	}
	if len(contract.Fields) != 2 {
		t.Fatalf("fields = %+v", contract.Fields)
	}
	if got := contract.Fields[0]; got.Label != "Summary" || got.Help != "One line" || !got.Required {
		t.Fatalf("saved label, help and required flag were lost: %+v", got)
	}
	if got := contract.Fields[1].Help; got != "Anything worth knowing" {
		t.Fatalf("help falls back to the field description, got %q", got)
	}
	// Fields the editor never configured keep their defaults, and the table's
	// read-only fields stay out of the form.
	for _, field := range contract.Fields {
		if field.FieldID == createdField {
			t.Fatal("a read-only field belongs on no form")
		}
	}
}

func TestFormContractShowsFieldsInSavedOrder(t *testing.T) {
	svc := formService(t)
	table := formTable(t)
	config := formConfigJSON(t, map[string]any{"fields": []any{
		field(statusFieldID), field(titleFieldID), field(notesFieldID),
	}})
	contract, err := svc.BuildFormContract(formViewID, "Intake", table, config)
	if err != nil {
		t.Fatalf("build contract: %v", err)
	}
	want := []uuid.UUID{statusFieldID, titleFieldID, notesFieldID}
	if len(contract.Fields) != len(want) {
		t.Fatalf("fields = %+v", contract.Fields)
	}
	for i, id := range want {
		if contract.Fields[i].FieldID != id {
			t.Fatalf("field %d = %s, want %s", i, contract.Fields[i].FieldID, id)
		}
	}
}

func TestFormContractAddsRequiredFieldsAndDropsMissingOnes(t *testing.T) {
	svc := formService(t)
	table := formTable(t)
	gone := uuid.New()
	// A saved configuration that names a field the table no longer has, and
	// that leaves out the required Title field.
	config := formConfigJSON(t, map[string]any{"fields": []any{field(gone), field(notesFieldID)}})
	contract, err := svc.BuildFormContract(formViewID, "Intake", table, config)
	if err != nil {
		t.Fatalf("build contract: %v", err)
	}
	if len(contract.Fields) != 2 {
		t.Fatalf("fields = %+v", contract.Fields)
	}
	if contract.Fields[0].FieldID != notesFieldID {
		t.Fatalf("the deleted field stayed in the form: %+v", contract.Fields)
	}
	if got := contract.Fields[1]; got.FieldID != titleFieldID || !got.Required {
		t.Fatalf("the required field is missing or not required: %+v", got)
	}
}

func TestFormContractCascadesVisibility(t *testing.T) {
	svc := formService(t)
	table := formTable(t)
	config := formConfigJSON(t, map[string]any{"fields": []any{
		field(titleFieldID),
		field(urgentFieldID),
		field(notesFieldID, map[string]any{"conditions": []any{
			condition(urgentFieldID, conditionIs, "true"),
		}}),
		field(priceFieldID, map[string]any{"conditions": []any{
			condition(notesFieldID, conditionIsNotEmpty),
		}}),
	}})
	contract, err := svc.BuildFormContract(formViewID, "Intake", table, config)
	if err != nil {
		t.Fatalf("build contract: %v", err)
	}
	values := func(urgent, notes bool) map[string]any {
		out := map[string]any{titleFieldID.String(): "Launch"}
		if urgent {
			out[urgentFieldID.String()] = true
		}
		if notes {
			out[notesFieldID.String()] = "Details"
		}
		if notes {
			out[priceFieldID.String()] = "10"
		}
		return out
	}
	if visible := contract.Visible(values(false, false)); visible[notesFieldID] || visible[priceFieldID] {
		t.Fatalf("conditions did not hide fields: %+v", visible)
	}
	// The checkbox shows the notes, and a filled-in note shows the price.
	if visible := contract.Visible(values(true, false)); !visible[notesFieldID] || visible[priceFieldID] {
		t.Fatalf("a satisfied condition did not show its field: %+v", visible)
	}
	if visible := contract.Visible(values(true, true)); !visible[notesFieldID] || !visible[priceFieldID] {
		t.Fatalf("a satisfied condition hid a field: %+v", visible)
	}
	// A value for a field that the form hides must not reveal another field:
	// the respondent cannot see the field that decides.
	hidden := map[string]any{
		titleFieldID.String(): "Launch",
		notesFieldID.String(): "Details",
		priceFieldID.String(): "10",
	}
	if visible := contract.Visible(hidden); visible[notesFieldID] || visible[priceFieldID] {
		t.Fatalf("a hidden field revealed another one: %+v", visible)
	}
}

func TestFormContractDropsConditionsThatCannotBeDecided(t *testing.T) {
	svc := formService(t)
	table := formTable(t)
	gone := uuid.New()
	config := formConfigJSON(t, map[string]any{"fields": []any{
		field(titleFieldID),
		field(notesFieldID, map[string]any{"conditions": []any{
			condition(gone, conditionIs, "x"),                   // the field is gone
			condition(filesFieldID, conditionIsNotEmpty),        // files cannot decide
			condition(createdField, conditionIsNotEmpty),        // a read-only field cannot
			condition(notesFieldID, conditionIsNotEmpty),        // a field cannot decide for itself
			condition(urgentFieldID, "sometimes"),               // no such operator
			condition(statusFieldID, conditionIs, "cccccccccc"), // no such option
			condition(statusFieldID, conditionIs, bugOption),    // kept
			condition(statusFieldID, conditionIs, bugOption),    // a duplicate
		}}),
		field(urgentFieldID),
		field(statusFieldID),
		field(priceFieldID, map[string]any{"conditions": []any{
			condition(titleFieldID, conditionIsEmpty),
		}}),
	}})
	contract, err := svc.BuildFormContract(formViewID, "Intake", table, config)
	if err != nil {
		t.Fatalf("build contract: %v", err)
	}
	byID := make(map[uuid.UUID]FormFieldContract, len(contract.Fields))
	for _, field := range contract.Fields {
		byID[field.FieldID] = field
	}
	notes := byID[notesFieldID]
	if len(notes.Conditions) != 1 || notes.Conditions[0].FieldID != statusFieldID {
		t.Fatalf("undecidable conditions survived: %+v", notes.Conditions)
	}
	// A condition on a read-only field is not a field of the contract, but a
	// condition on a field the form shows stays decidable.
	if got := len(byID[priceFieldID].Conditions); got != 1 {
		t.Fatalf("a decidable condition was dropped: %+v", byID[priceFieldID])
	}
}

func TestFormContractBreaksConditionCycles(t *testing.T) {
	svc := formService(t)
	table := formTable(t)
	// A configuration edited by hand: two fields that hide each other.
	config := formConfigJSON(t, map[string]any{"fields": []any{
		field(titleFieldID),
		field(notesFieldID, map[string]any{"conditions": []any{
			condition(priceFieldID, conditionIsNotEmpty),
		}}),
		field(priceFieldID, map[string]any{"conditions": []any{
			condition(notesFieldID, conditionIsNotEmpty),
		}}),
	}})
	contract, err := svc.BuildFormContract(formViewID, "Intake", table, config)
	if err != nil {
		t.Fatalf("build contract: %v", err)
	}
	// At least one side of the loop loses its condition, and no field depends
	// on its own visibility afterwards.
	for i, field := range contract.Fields {
		if len(field.Conditions) == 0 {
			continue
		}
		if formFieldLoops(contract.Fields, i, map[int]bool{}) {
			t.Fatalf("a looping condition survived: %+v", field)
		}
	}
	// The fields the form shows without a value are still visible, so the
	// form renders and submits in spite of the edited configuration.
	if visible := contract.Visible(map[string]any{titleFieldID.String(): "Launch"}); !visible[notesFieldID] {
		t.Fatalf("breaking the loop hid the fields: %+v", visible)
	}
}

func TestFormContractForcesRequiredFieldsShownAndUnconditional(t *testing.T) {
	svc := formService(t)
	table := formTable(t)
	// A configuration edited by hand, or saved before the table made Title
	// required: the required field carries a decidable condition anyway.
	config := formConfigJSON(t, map[string]any{"fields": []any{
		field(titleFieldID, map[string]any{"conditions": []any{
			condition(notesFieldID, conditionIsNotEmpty),
		}}),
		field(notesFieldID),
	}})
	contract, err := svc.BuildFormContract(formViewID, "Intake", table, config)
	if err != nil {
		t.Fatalf("build contract: %v", err)
	}
	byID := make(map[uuid.UUID]FormFieldContract, len(contract.Fields))
	for _, field := range contract.Fields {
		byID[field.FieldID] = field
	}
	if got := byID[titleFieldID]; got.Hidden || len(got.Conditions) != 0 || !got.Required {
		t.Fatalf("a required field with no default must be shown and unconditional: %+v", got)
	}
	// The required field is shown whatever the notes hold, and a submission
	// without it is refused by the form, not by the table.
	if visible := contract.Visible(map[string]any{notesFieldID.String(): ""}); !visible[titleFieldID] {
		t.Fatalf("a condition hid a required field: %+v", visible)
	}
	_, err = contract.AcceptValues(map[string]any{notesFieldID.String(): "Details"})
	if err == nil || !strings.Contains(err.Error(), "Enter a value for Title") {
		t.Fatalf("a required field without a value was not demanded by the form: %v", err)
	}
	// A field the table requires with a default keeps its condition: the
	// record takes the default when the condition hides it.
	defaults, err := json.Marshal("Open")
	if err != nil {
		t.Fatal(err)
	}
	for i := range table.Fields {
		if table.Fields[i].ID == notesFieldID {
			table.Fields[i].Required, table.Fields[i].DefaultValue = true, defaults
		}
	}
	config = formConfigJSON(t, map[string]any{"fields": []any{
		field(titleFieldID),
		field(urgentFieldID),
		field(notesFieldID, map[string]any{"conditions": []any{
			condition(urgentFieldID, conditionIs, "true"),
		}}),
	}})
	contract, err = svc.BuildFormContract(formViewID, "Intake", table, config)
	if err != nil {
		t.Fatalf("build contract: %v", err)
	}
	if visible := contract.Visible(map[string]any{titleFieldID.String(): "Launch"}); visible[notesFieldID] {
		t.Fatalf("a field with a default is not conditional: %+v", visible)
	}
	if visible := contract.Visible(map[string]any{
		titleFieldID.String(): "Launch", urgentFieldID.String(): true,
	}); !visible[notesFieldID] {
		t.Fatalf("a satisfied condition hid a field with a default: %+v", visible)
	}
}

func TestAcceptValuesKeysAcceptedValuesByFieldID(t *testing.T) {
	svc := formService(t)
	table := formTable(t)
	config := formConfigJSON(t, map[string]any{"fields": []any{
		field(titleFieldID, map[string]any{"label": "Summary", "required": true}),
	}})
	contract, err := svc.BuildFormContract(formViewID, "Intake", table, config)
	if err != nil {
		t.Fatalf("build contract: %v", err)
	}
	// A client may spell an id in another accepted form, such as upper case.
	// The value must still count for the field it names.
	accepted, err := contract.AcceptValues(map[string]any{
		strings.ToUpper(titleFieldID.String()): "Launch",
	})
	if err != nil {
		t.Fatalf("a value keyed by an upper-case id was refused: %v", err)
	}
	if accepted[titleFieldID.String()] != "Launch" || len(accepted) != 1 {
		t.Fatalf("accepted = %+v, want the value under its field id", accepted)
	}
}

func TestAcceptValuesDropsHiddenValues(t *testing.T) {
	svc := formService(t)
	table := formTable(t)
	config := formConfigJSON(t, map[string]any{"fields": []any{
		field(titleFieldID),
		field(urgentFieldID),
		field(notesFieldID, map[string]any{"required": true, "conditions": []any{
			condition(urgentFieldID, conditionIs, "true"),
		}}),
	}})
	contract, err := svc.BuildFormContract(formViewID, "Intake", table, config)
	if err != nil {
		t.Fatalf("build contract: %v", err)
	}
	// A conditional field that is hidden may be blank even though it is
	// required, and a value submitted for it is dropped.
	values := map[string]any{
		titleFieldID.String(): "Launch",
		notesFieldID.String(): "Nobody saw this",
	}
	accepted, err := contract.AcceptValues(values)
	if err != nil {
		t.Fatalf("hidden required field: %v", err)
	}
	if _, ok := accepted[notesFieldID.String()]; ok {
		t.Fatalf("a hidden value was accepted: %+v", accepted)
	}
	// Once the condition holds the value is required.
	if _, err := contract.AcceptValues(map[string]any{
		titleFieldID.String(): "Launch", urgentFieldID.String(): true,
	}); err == nil || !strings.Contains(err.Error(), "Enter a value for Notes") {
		t.Fatalf("a conditionally required field accepted no value: %v", err)
	}
	if _, err := contract.AcceptValues(map[string]any{
		titleFieldID.String(): "Launch", urgentFieldID.String(): true, notesFieldID.String(): "Details",
	}); err != nil {
		t.Fatalf("a conditionally required field refused a value: %v", err)
	}
}

func TestAcceptValuesEnforcesTheContract(t *testing.T) {
	svc := formService(t)
	table := formTable(t)
	config := formConfigJSON(t, map[string]any{"fields": []any{
		field(titleFieldID, map[string]any{"required": true}),
		field(filesFieldID),
	}})
	contract, err := svc.BuildFormContract(formViewID, "Intake", table, config)
	if err != nil {
		t.Fatalf("build contract: %v", err)
	}
	if _, err := contract.AcceptValues(map[string]any{titleFieldID.String(): " "}); err == nil {
		t.Fatal("a blank required field was accepted")
	}
	if _, err := contract.AcceptValues(map[string]any{
		titleFieldID.String(): "Launch", priceFieldID.String(): "10",
	}); err == nil || !strings.Contains(err.Error(), "not shown") {
		t.Fatalf("a value for a field the form does not show was accepted: %v", err)
	}
	// Files are uploaded after the record exists, so a submitted file value is
	// ignored rather than refused.
	accepted, err := contract.AcceptValues(map[string]any{
		titleFieldID.String(): "Launch", filesFieldID.String(): []any{"file-1"},
	})
	if err != nil {
		t.Fatalf("attachment value: %v", err)
	}
	if _, ok := accepted[filesFieldID.String()]; ok {
		t.Fatalf("an attachment took a submitted value: %+v", accepted)
	}
}

func TestAcceptValuesUsesTableDefaults(t *testing.T) {
	svc := formService(t)
	table := formTable(t)
	defaults, err := json.Marshal("Open")
	if err != nil {
		t.Fatal(err)
	}
	for i := range table.Fields {
		if table.Fields[i].ID == titleFieldID {
			table.Fields[i].DefaultValue = defaults
		}
	}
	// The Title field is required by the table but has a default, so a form
	// that hides it can still be submitted.
	config := formConfigJSON(t, map[string]any{"fields": []any{
		field(notesFieldID),
		field(titleFieldID, map[string]any{"hidden": true}),
	}})
	contract, err := svc.BuildFormContract(formViewID, "Intake", table, config)
	if err != nil {
		t.Fatalf("build contract: %v", err)
	}
	if _, err := contract.AcceptValues(map[string]any{notesFieldID.String(): "Details"}); err != nil {
		t.Fatalf("a defaulted required field was demanded: %v", err)
	}
	for _, field := range contract.Fields {
		if field.FieldID == titleFieldID && (field.Default == nil || field.Required) {
			t.Fatalf("a defaulted field must carry its default and not be required: %+v", field)
		}
	}
}

func TestFormContractWithoutSettingsShowsEveryInputField(t *testing.T) {
	svc := formService(t)
	table := formTable(t)
	contract, err := svc.BuildFormContract(formViewID, "Intake", table, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("build contract: %v", err)
	}
	if contract.Configured {
		t.Fatal("a form without settings is not configured")
	}
	seen := make(map[uuid.UUID]bool, len(contract.Fields))
	for _, field := range contract.Fields {
		seen[field.FieldID] = true
		if field.FieldID == createdField {
			t.Fatal("a read-only field belongs on no form")
		}
	}
	for _, id := range []uuid.UUID{titleFieldID, notesFieldID, priceFieldID, statusFieldID, urgentFieldID, filesFieldID} {
		if !seen[id] {
			t.Fatalf("input field %s is missing", id)
		}
	}
	// Without settings the table's own rules decide what a record may store.
	values := map[string]any{titleFieldID.String(): "Launch", createdField.String(): "now"}
	accepted, err := contract.AcceptValues(values)
	if err != nil {
		t.Fatalf("accept values: %v", err)
	}
	if len(accepted) != len(values) {
		t.Fatalf("accepted = %+v", accepted)
	}
}

func TestFormContractComparesNumbersNumerically(t *testing.T) {
	svc := formService(t)
	table := formTable(t)
	config := formConfigJSON(t, map[string]any{"fields": []any{
		field(titleFieldID),
		field(priceFieldID),
		field(notesFieldID, map[string]any{"conditions": []any{
			condition(priceFieldID, conditionIs, "10"),
		}}),
	}})
	contract, err := svc.BuildFormContract(formViewID, "Intake", table, config)
	if err != nil {
		t.Fatalf("build contract: %v", err)
	}
	values := map[string]any{titleFieldID.String(): "Launch", priceFieldID.String(): json.Number("10.00")}
	if visible := contract.Visible(values); !visible[notesFieldID] {
		t.Fatalf("10.00 did not equal 10: %+v", visible)
	}
}

func TestNormalizeFormAcceptsEveryFeature(t *testing.T) {
	svc := formService(t)
	table := formTable(t)
	cfg := formConfig{
		Cover:  &formCover{ImageURL: " https://example.org/cover.png ", Height: "large"},
		Theme:  formThemeDark,
		Accent: " #AABBCC ",
		Fields: []formField{
			{FieldID: titleFieldID, Label: " Summary "},
			{FieldID: urgentFieldID},
			{FieldID: statusFieldID},
			{FieldID: notesFieldID, Required: true, Conditions: []formCondition{
				{FieldID: urgentFieldID, Operator: conditionIs, Value: "true"},
				{FieldID: statusFieldID, Operator: conditionIsNot, Value: featureOption},
			}},
			{FieldID: priceFieldID, Hidden: true},
			{FieldID: filesFieldID},
		},
	}
	if err := svc.normalizeForm(table, &cfg); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if cfg.Cover.ImageURL != "https://example.org/cover.png" || cfg.Cover.Height != "large" {
		t.Fatalf("cover = %+v", cfg.Cover)
	}
	if cfg.Theme != formThemeDark || cfg.Accent != "#aabbcc" {
		t.Fatalf("theme = %q accent = %q", cfg.Theme, cfg.Accent)
	}
	if cfg.Fields[0].Label != "Summary" {
		t.Fatalf("label = %q", cfg.Fields[0].Label)
	}
	if len(cfg.Fields[3].Conditions) != 2 {
		t.Fatalf("conditions = %+v", cfg.Fields[3].Conditions)
	}
}

func TestNormalizeFormRefusesWhatCannotWork(t *testing.T) {
	svc := formService(t)
	table := formTable(t)
	gone := uuid.New()
	cases := map[string]struct {
		config formConfig
		reason string
	}{
		"a field the table does not have": {
			config: formConfig{Fields: []formField{{FieldID: titleFieldID}, {FieldID: gone}}},
			reason: "input fields",
		},
		"a field twice": {
			config: formConfig{Fields: []formField{{FieldID: titleFieldID}, {FieldID: titleFieldID}}},
			reason: "only once",
		},
		"the required field missing": {
			config: formConfig{Fields: []formField{{FieldID: notesFieldID}}},
			reason: "must be included",
		},
		"the required field hidden": {
			config: formConfig{Fields: []formField{{FieldID: titleFieldID, Hidden: true}}},
			reason: "must be shown",
		},
		"the required field conditional": {
			config: formConfig{Fields: []formField{
				{FieldID: titleFieldID, Conditions: []formCondition{{FieldID: notesFieldID, Operator: conditionIsNotEmpty}}},
				{FieldID: notesFieldID},
			}},
			reason: "always be shown",
		},
		"a hidden required field": {
			config: formConfig{Fields: []formField{
				{FieldID: titleFieldID}, {FieldID: notesFieldID, Required: true, Hidden: true},
			}},
			reason: "hidden field cannot be required",
		},
		"a required upload": {
			config: formConfig{Fields: []formField{
				{FieldID: titleFieldID}, {FieldID: filesFieldID, Required: true},
			}},
			reason: "File uploads",
		},
		"a condition on the field itself": {
			config: formConfig{Fields: []formField{
				{FieldID: titleFieldID}, {FieldID: notesFieldID, Conditions: []formCondition{{FieldID: notesFieldID, Operator: conditionIsNotEmpty}}},
			}},
			reason: "another input field",
		},
		"a condition on a field the form does not show": {
			config: formConfig{Fields: []formField{
				{FieldID: titleFieldID}, {FieldID: notesFieldID, Conditions: []formCondition{{FieldID: priceFieldID, Operator: conditionIsNotEmpty}}},
			}},
			reason: "that the form shows",
		},
		"a condition on a hidden field": {
			config: formConfig{Fields: []formField{
				{FieldID: titleFieldID},
				{FieldID: priceFieldID, Hidden: true},
				{FieldID: notesFieldID, Conditions: []formCondition{{FieldID: priceFieldID, Operator: conditionIsNotEmpty}}},
			}},
			reason: "cannot compare a field that is hidden",
		},
		"a condition on an upload": {
			config: formConfig{Fields: []formField{
				{FieldID: titleFieldID}, {FieldID: filesFieldID},
				{FieldID: notesFieldID, Conditions: []formCondition{{FieldID: filesFieldID, Operator: conditionIsNotEmpty}}},
			}},
			reason: "another input field",
		},
		"an operator that does not exist": {
			config: formConfig{Fields: []formField{
				{FieldID: titleFieldID}, {FieldID: notesFieldID},
				{FieldID: priceFieldID, Conditions: []formCondition{{FieldID: notesFieldID, Operator: "soundsLike", Value: "x"}}},
			}},
			reason: "Choose a condition",
		},
		"a comparison without a value": {
			config: formConfig{Fields: []formField{
				{FieldID: titleFieldID}, {FieldID: notesFieldID},
				{FieldID: priceFieldID, Conditions: []formCondition{{FieldID: notesFieldID, Operator: conditionIs}}},
			}},
			reason: "needs that value",
		},
		"a checkbox compared with text": {
			config: formConfig{Fields: []formField{
				{FieldID: titleFieldID}, {FieldID: urgentFieldID},
				{FieldID: notesFieldID, Conditions: []formCondition{{FieldID: urgentFieldID, Operator: conditionIs, Value: "yes"}}},
			}},
			reason: "true or false",
		},
		"an option the field does not have": {
			config: formConfig{Fields: []formField{
				{FieldID: titleFieldID}, {FieldID: statusFieldID},
				{FieldID: notesFieldID, Conditions: []formCondition{{FieldID: statusFieldID, Operator: conditionIs, Value: "cccccccccc"}}},
			}},
			reason: "one of the field's options",
		},
		"a number compared with text": {
			config: formConfig{Fields: []formField{
				{FieldID: titleFieldID}, {FieldID: priceFieldID},
				{FieldID: notesFieldID, Conditions: []formCondition{{FieldID: priceFieldID, Operator: conditionIs, Value: "free"}}},
			}},
			reason: "must compare a number",
		},
		"a loop of conditions": {
			config: formConfig{Fields: []formField{
				{FieldID: titleFieldID},
				{FieldID: notesFieldID, Conditions: []formCondition{{FieldID: priceFieldID, Operator: conditionIsNotEmpty}}},
				{FieldID: priceFieldID, Conditions: []formCondition{{FieldID: notesFieldID, Operator: conditionIsNotEmpty}}},
			}},
			reason: "depend on each other",
		},
		"a cover image that is not a web address": {
			config: formConfig{Cover: &formCover{ImageURL: "javascript:alert(1)"}, Fields: []formField{{FieldID: titleFieldID}}},
			reason: "http or https",
		},
		"a cover height that does not exist": {
			config: formConfig{Cover: &formCover{ImageURL: "https://example.org/a.png", Height: "huge"}, Fields: []formField{{FieldID: titleFieldID}}},
			reason: "cover height",
		},
		"a theme that does not exist": {
			config: formConfig{Theme: "neon", Fields: []formField{{FieldID: titleFieldID}}},
			reason: "form theme",
		},
		"an accent that is not a colour": {
			config: formConfig{Accent: "blue", Fields: []formField{{FieldID: titleFieldID}}},
			reason: "#rrggbb",
		},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			err := svc.normalizeForm(table, &test.config)
			if err == nil {
				t.Fatal("the configuration was accepted")
			}
			if !strings.Contains(err.Error(), test.reason) {
				t.Fatalf("error %q does not mention %q", err, test.reason)
			}
			var invalid *kernel.InvalidError
			if !asInvalid(err, &invalid) {
				t.Fatalf("error %v is not an invalid error", err)
			}
		})
	}
}

func TestNormalizeFormDropsDuplicateConditions(t *testing.T) {
	svc := formService(t)
	table := formTable(t)
	cfg := formConfig{Fields: []formField{
		{FieldID: titleFieldID},
		{FieldID: urgentFieldID},
		{FieldID: notesFieldID, Conditions: []formCondition{
			{FieldID: urgentFieldID, Operator: conditionIs, Value: "true"},
			{FieldID: urgentFieldID, Operator: conditionIs, Value: "true"},
			{FieldID: urgentFieldID, Operator: conditionIsEmpty},
		}},
	}}
	if err := svc.normalizeForm(table, &cfg); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if got := len(cfg.Fields[2].Conditions); got != 2 {
		t.Fatalf("conditions = %+v", cfg.Fields[2].Conditions)
	}
	if cfg.Fields[2].Conditions[1].Value != "" {
		t.Fatalf("an empty comparison keeps no value: %+v", cfg.Fields[2].Conditions[1])
	}
}

// asInvalid unwraps an InvalidError.
func asInvalid(err error, target **kernel.InvalidError) bool {
	invalid, ok := err.(*kernel.InvalidError)
	if ok {
		*target = invalid
	}
	return ok
}
