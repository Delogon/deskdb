package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/formulas"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/testutil"
)

// Two computed field types stand in for lookup, rollup and formula while
// those are built, and show how a type registers what it reads
// (docs/DEPENDENCIES.md §1). "testComputed" names the fields it reads and
// has no Revalidator, so it gets the default policy. "testFormula" is a
// Preparer that compiles a source with the real compiler and keeps
// Compiled.FieldIDs in its options, and a Revalidator that compiles again.

const (
	testComputed = fieldtypes.ID("testComputed")
	testFormula  = fieldtypes.ID("testFormula")
)

// computedType is a Dependent whose options are {"fieldIds": [...]}.
type computedType struct{}

func (computedType) ID() fieldtypes.ID { return testComputed }
func (computedType) IsSystem() bool    { return false }
func (computedType) Virtual() bool     { return true }
func (computedType) ColumnDefinition(json.RawMessage) string {
	return ""
}
func (computedType) ValidateOptions(raw json.RawMessage) (json.RawMessage, error) {
	if fieldtypes.IsNull(raw) {
		return json.RawMessage(`{"fieldIds":[]}`), nil
	}
	var given struct {
		FieldIDs []uuid.UUID `json:"fieldIds"`
	}
	if err := json.Unmarshal(raw, &given); err != nil {
		return nil, kernel.Invalid("The field options are not valid.")
	}
	// Passed through as it was validated, so a change that does not touch
	// the options leaves the bytes unchanged.
	return raw, nil
}
func (computedType) Operators() []fieldtypes.Operator {
	return []fieldtypes.Operator{fieldtypes.OpIsEmpty, fieldtypes.OpIsNotEmpty}
}
func (computedType) Sortable() bool    { return false }
func (computedType) ReadOnly() bool    { return true }
func (computedType) SetByUpload() bool { return false }
func (computedType) ValidateValue(_ json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if fieldtypes.IsNull(value) {
		return json.RawMessage(`null`), nil
	}
	return nil, kernel.Invalid("A computed field is read-only.")
}
func (computedType) Param(json.RawMessage, json.RawMessage) (any, error) { return nil, nil }
func (computedType) Decode(json.RawMessage, any) (json.RawMessage, error) {
	return json.RawMessage(`null`), nil
}
func (computedType) SortExpression(json.RawMessage, string) (string, []any)  { return "NULL", nil }
func (computedType) SortParam(json.RawMessage, json.RawMessage) (any, error) { return nil, nil }
func (computedType) Filter(*sqlbuilder.Builder, json.RawMessage, string, fieldtypes.Operator, json.RawMessage) error {
	return kernel.Invalid("A computed field cannot be filtered yet.")
}
func (computedType) Dependencies(options json.RawMessage) (fieldtypes.Dependencies, error) {
	var o struct {
		FieldIDs []uuid.UUID `json:"fieldIds"`
	}
	if err := json.Unmarshal(options, &o); err != nil {
		return fieldtypes.Dependencies{}, err
	}
	return fieldtypes.Dependencies{Fields: o.FieldIDs}, nil
}

// formulaOptions are the stored options of a testFormula field: the source,
// the fields it compiles to, and the type of its result.
type formulaOptions struct {
	Formula  string      `json:"formula"`
	FieldIDs []uuid.UUID `json:"fieldIds"`
	Type     string      `json:"type"`
}

type formulaType struct{}

func (formulaType) ID() fieldtypes.ID { return testFormula }
func (formulaType) IsSystem() bool    { return false }
func (formulaType) Virtual() bool     { return true }
func (formulaType) ColumnDefinition(json.RawMessage) string {
	return ""
}
func (formulaType) ValidateOptions(raw json.RawMessage) (json.RawMessage, error) {
	var o struct {
		Formula string `json:"formula"`
	}
	if err := json.Unmarshal(raw, &o); err != nil || strings.TrimSpace(o.Formula) == "" {
		return nil, kernel.Invalid("Give the formula of this field.")
	}
	return raw, nil
}
func (formulaType) Operators() []fieldtypes.Operator {
	return []fieldtypes.Operator{fieldtypes.OpIsEmpty, fieldtypes.OpIsNotEmpty}
}
func (formulaType) Sortable() bool    { return false }
func (formulaType) ReadOnly() bool    { return true }
func (formulaType) SetByUpload() bool { return false }
func (formulaType) ValidateValue(_ json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if fieldtypes.IsNull(value) {
		return json.RawMessage(`null`), nil
	}
	return nil, kernel.Invalid("A formula field is read-only.")
}
func (formulaType) Param(json.RawMessage, json.RawMessage) (any, error) { return nil, nil }
func (formulaType) Decode(json.RawMessage, any) (json.RawMessage, error) {
	return json.RawMessage(`null`), nil
}
func (formulaType) SortExpression(json.RawMessage, string) (string, []any)  { return "NULL", nil }
func (formulaType) SortParam(json.RawMessage, json.RawMessage) (any, error) { return nil, nil }
func (formulaType) Filter(*sqlbuilder.Builder, json.RawMessage, string, fieldtypes.Operator, json.RawMessage) error {
	return kernel.Invalid("A formula field cannot be filtered yet.")
}
func (formulaType) Dependencies(options json.RawMessage) (fieldtypes.Dependencies, error) {
	var o formulaOptions
	if err := json.Unmarshal(options, &o); err != nil {
		return fieldtypes.Dependencies{}, err
	}
	return fieldtypes.Dependencies{Fields: o.FieldIDs}, nil
}

// Prepare compiles the source against the live fields of the base and
// stores Compiled.FieldIDs with it. That list is the formula's edges.
func (formulaType) Prepare(options json.RawMessage, self fieldtypes.FieldRef, fields []fieldtypes.FieldRef) (json.RawMessage, error) {
	var o formulaOptions
	if err := json.Unmarshal(options, &o); err != nil {
		return nil, kernel.Invalid("The field options are not valid.")
	}
	compiled, err := compileAgainst(o.Formula, self, fields)
	if err != nil {
		return nil, err
	}
	out, _ := json.Marshal(formulaOptions{Formula: o.Formula, FieldIDs: compiled.FieldIDs, Type: compiled.Type.String()})
	return out, nil
}

// Revalidate compiles the source again with the changed field in place. A
// formula survives only if it still compiles to the same result type.
func (formulaType) Revalidate(options json.RawMessage, self fieldtypes.FieldRef, changed uuid.UUID, fields []fieldtypes.FieldRef) error {
	var o formulaOptions
	if err := json.Unmarshal(options, &o); err != nil {
		return err
	}
	compiled, err := compileAgainst(o.Formula, self, fields)
	if err != nil {
		return err
	}
	if got := compiled.Type.String(); got != o.Type {
		return kernel.Invalid(fmt.Sprintf("its result would become %s instead of %s.", got, o.Type))
	}
	return nil
}

// formulaKind maps a field type to the type a formula sees (docs/formulas.md
// §3). A type outside the five scalar kinds is not usable.
func formulaKind(f fieldtypes.FieldRef) (formulas.Type, bool) {
	switch f.Type {
	case fieldtypes.Text, fieldtypes.LongText, fieldtypes.Email, fieldtypes.URL, fieldtypes.Phone,
		fieldtypes.SingleSelect, fieldtypes.MultiSelect:
		return formulas.Text, true
	case fieldtypes.Number, fieldtypes.Rating, fieldtypes.AutoNumber:
		return formulas.Number, true
	case fieldtypes.Checkbox:
		return formulas.Boolean, true
	case fieldtypes.Date:
		return formulas.Date, true
	case fieldtypes.DateTime, fieldtypes.CreatedTime, fieldtypes.LastModifiedTime:
		return formulas.DateTime, true
	}
	return formulas.Invalid, false
}

// compileAgainst is the resolver a formula field builds from its table: a
// reference is a label or a stable id, and only fields of the formula's own
// table resolve. A formula field resolves with the result type stored in its
// options and a synthetic column, so a formula can read another formula.
func compileAgainst(source string, self fieldtypes.FieldRef, fields []fieldtypes.FieldRef) (*formulas.Compiled, error) {
	byName := map[string]formulas.Field{}
	byID := map[uuid.UUID]formulas.Field{}
	for _, f := range fields {
		if f.TableID != self.TableID {
			continue
		}
		kind, ok := formulaKind(f)
		if !ok && f.Type == testFormula {
			var o formulaOptions
			if json.Unmarshal(f.Options, &o) == nil {
				kind, ok = kindByName(o.Type)
			}
		}
		if !ok {
			continue
		}
		column := f.PhysicalName
		if column == "" {
			column = "c_" + strings.ReplaceAll(f.ID.String(), "-", "")
		}
		field := formulas.Field{ID: f.ID, Name: f.Name, Kind: kind, Column: column}
		byName[strings.ToLower(f.Name)] = field
		byID[f.ID] = field
	}
	compiled, err := formulas.Compile(source, formulas.ResolverFunc(func(reference string) (formulas.Field, bool) {
		if id, err := uuid.Parse(reference); err == nil {
			f, ok := byID[id]
			return f, ok
		}
		f, ok := byName[strings.ToLower(reference)]
		return f, ok
	}))
	if err != nil {
		return nil, kernel.Invalid(err.Error())
	}
	return compiled, nil
}

// kindByName reads the type a formula stored as formulas.Type.
func kindByName(name string) (formulas.Type, bool) {
	for _, kind := range []formulas.Type{formulas.Text, formulas.Number, formulas.Boolean, formulas.Date, formulas.DateTime} {
		if kind.String() == name {
			return kind, true
		}
	}
	return formulas.Invalid, false
}

// ------------------------------------------------------------ test helpers

// dependentBase starts a server that knows the test computed types, with
// two tables ready.
func dependentBase(t *testing.T) (*server, *client, api.WorkspaceInfo, api.Base, api.Table, api.Table) {
	t.Helper()
	s := start(t)
	s.app.FieldTypes.Register(computedType{})
	s.app.FieldTypes.Register(formulaType{})
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	tasks := createTable(admin, base.ID, "Tasks")
	people := createTable(admin, base.ID, "People")
	return s, admin, ws, base, tasks, people
}

// computedBody is the options of a testComputed field reading the fields.
func computedBody(ids ...uuid.UUID) map[string]any {
	return map[string]any{"fieldIds": ids}
}

func formulaBody(source string) map[string]any {
	return map[string]any{"formula": source}
}

func fieldImpact(c *client, fieldID uuid.UUID) api.Impact {
	c.t.Helper()
	var impact api.Impact
	c.ok(http.MethodGet, url("fields", fieldID.String(), "impact"), nil, &impact)
	return impact
}

func tableImpact(c *client, tableID uuid.UUID) api.Impact {
	c.t.Helper()
	var impact api.Impact
	c.ok(http.MethodGet, url("tables", tableID.String(), "impact"), nil, &impact)
	return impact
}

func conversionPreview(c *client, fieldID uuid.UUID, target string) api.FieldConversionPreview {
	c.t.Helper()
	var preview api.FieldConversionPreview
	c.ok(http.MethodPost, url("fields", fieldID.String(), "conversion", "preview"),
		map[string]any{"type": target}, &preview)
	return preview
}

// impactIDs lists the field ids of an impact list, in order.
func impactIDs(items []api.DependencyImpact) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(items))
	for _, it := range items {
		out = append(out, it.FieldID)
	}
	return out
}

func trashField(c *client, fieldID uuid.UUID) response {
	c.t.Helper()
	return c.send(http.MethodDelete, url("fields", fieldID.String()), nil)
}

func trashTable(c *client, tableID uuid.UUID) response {
	c.t.Helper()
	return c.send(http.MethodDelete, url("tables", tableID.String()), nil)
}

// readers counts the live computed fields whose options name a field.
func (s *server) readers(fieldID uuid.UUID) int {
	s.t.Helper()
	return s.count(`SELECT count(*) FROM deskdb.fields
		WHERE deleted_at IS NULL AND options -> 'fieldIds' ? $1`, fieldID.String())
}

// ---------------------------------------------------------------- the tests

func TestTheImpactListsDirectAndTransitiveDependentsByStableID(t *testing.T) {
	_, admin, _, _, tasks, people := dependentBase(t)
	notes := fieldNamed(admin, getTable(admin, tasks.ID), "Notes")
	price := addField(admin, tasks.ID, "Price", "number", nil)
	total := addField(admin, tasks.ID, "Total", "testComputed", computedBody(price.ID))
	margin := addField(admin, tasks.ID, "Margin", "testComputed", computedBody(total.ID))
	echo := addField(admin, tasks.ID, "Echo", "testComputed", computedBody(total.ID))

	if got := fieldImpact(admin, notes.ID); got.Total != 0 || got.Direct == nil || got.Transitive == nil {
		t.Fatalf("the impact of a plain field is %+v, want empty lists", got)
	}
	// Price is read by Total, which is read by Margin and Echo, in field
	// order. Each entry names the field and its table by stable id.
	got := fieldImpact(admin, price.ID)
	if got.Total != 3 || !slices.Equal(impactIDs(got.Direct), []uuid.UUID{total.ID}) {
		t.Fatalf("the impact of Price is %+v", got)
	}
	if transitive := impactIDs(got.Transitive); !slices.Equal(transitive, []uuid.UUID{margin.ID, echo.ID}) {
		t.Fatalf("the transitive readers are %v, want Margin then Echo", transitive)
	}
	direct, indirect := got.Direct[0], got.Transitive[1]
	if direct.Name != "Total" || direct.Type != "testComputed" || direct.TableID != tasks.ID || direct.TableName != "Tasks" ||
		!slices.Equal(direct.Path, []uuid.UUID{total.ID}) || direct.Via != price.ID {
		t.Errorf("Total is %+v", direct)
	}
	if !slices.Equal(indirect.Path, []uuid.UUID{total.ID, echo.ID}) || indirect.Via != total.ID {
		t.Errorf("Echo is %+v, want the path Total → Echo", indirect)
	}
	// A rename changes nothing: the edges are ids.
	updateField(admin, price.ID, map[string]any{"name": "Unit price"}).wantStatus(http.StatusOK)
	updateField(admin, total.ID, map[string]any{"name": "Sum"}).wantStatus(http.StatusOK)
	if again := fieldImpact(admin, price.ID); again.Total != 3 || again.Direct[0].Name != "Sum" {
		t.Fatalf("after the renames the impact is %+v", again)
	}

	// A table is read by the links that point at it. A self-link goes with
	// its table and is not listed.
	owners := addField(admin, tasks.ID, "Owners", "link", linkBody(people.ID, "", ""))
	addField(admin, people.ID, "Peers", "link", linkBody(people.ID, "", ""))
	if got := tableImpact(admin, people.ID); got.Total != 1 || !slices.Equal(impactIDs(got.Direct), []uuid.UUID{owners.ID}) {
		t.Fatalf("the impact of People is %+v, want Owners alone", got)
	}
	if got := tableImpact(admin, tasks.ID); got.Total != 0 {
		t.Fatalf("the impact of Tasks is %+v, want none: Owners reads People, it does not read Tasks", got)
	}
	// A field of a table can be read from another table through the graph:
	// a reader of a field of People counts for People.
	addField(admin, tasks.ID, "Names", "testComputed", computedBody(primary(admin, getTable(admin, people.ID)).ID))
	if got := tableImpact(admin, people.ID); got.Total != 2 {
		t.Fatalf("the impact of People is %+v, want Owners and Names", got)
	}
}

func TestAFieldThatIsReadCannotBeTrashed(t *testing.T) {
	s, admin, _, _, tasks, _ := dependentBase(t)
	price := addField(admin, tasks.ID, "Price", "number", nil)
	total := addField(admin, tasks.ID, "Total", "testComputed", computedBody(price.ID))
	echo := addField(admin, tasks.ID, "Echo", "testComputed", computedBody(total.ID))

	// The refusal names the direct reader and counts what reads it in turn.
	trashField(admin, price.ID).refused(http.StatusConflict, "depends on this field")
	trashField(admin, price.ID).refused(http.StatusConflict, `"Total" in "Tasks"`)
	trashField(admin, price.ID).refused(http.StatusConflict, "and 1 more field depends on it in turn")
	// The field is still there, with its column.
	if got := fieldNamed(admin, getTable(admin, tasks.ID), "Price").ID; got != price.ID {
		t.Fatalf("Price is gone")
	}
	// Reading order is removed from the outside in: Echo, then Total, then
	// Price, each only once nothing reads it.
	trashField(admin, total.ID).refused(http.StatusConflict, `"Echo" in "Tasks"`)
	trashField(admin, echo.ID).wantStatus(http.StatusNoContent)
	trashField(admin, price.ID).refused(http.StatusConflict, `"Total" in "Tasks"`)
	trashField(admin, total.ID).wantStatus(http.StatusNoContent)
	trashField(admin, price.ID).wantStatus(http.StatusNoContent)
	if s.readers(price.ID) != 0 || s.count(`SELECT count(*) FROM deskdb.fields WHERE id = $1 AND deleted_at IS NOT NULL`, price.ID) != 1 {
		t.Fatal("Price was not moved to the trash after its readers were")
	}
}

func TestSupportedChangesLeaveDependentsAlone(t *testing.T) {
	_, admin, _, _, tasks, _ := dependentBase(t)
	price := addField(admin, tasks.ID, "Price", "number", nil)
	total := addField(admin, tasks.ID, "Total", "testComputed", computedBody(price.ID))
	stage := addField(admin, tasks.ID, "Stage", "singleSelect", map[string]any{
		"options": []map[string]string{{"name": "Open", "color": "#2457e6"}},
	})
	addField(admin, tasks.ID, "Stage name", "testComputed", computedBody(stage.ID))

	// Name, description, rule and options a reader does not compute from
	// are supported: nothing to show, nothing to refuse.
	updateField(admin, price.ID, map[string]any{"name": "Unit price", "description": "Per unit", "required": true}).wantStatus(http.StatusOK)
	updateField(admin, price.ID, map[string]any{"options": map[string]any{"format": "decimal", "precision": 2}}).wantStatus(http.StatusOK)
	updateField(admin, stage.ID, map[string]any{"options": map[string]any{"options": []map[string]string{
		{"id": optionIDs(stage)["Open"], "name": "Open", "color": "#2457e6"},
		{"name": "Closed", "color": "#a3a3a3"},
	}}}).wantStatus(http.StatusOK)
	updateField(admin, total.ID, map[string]any{"name": "Sum", "description": "Price times nothing"}).wantStatus(http.StatusOK)
	if got := fieldImpact(admin, price.ID); got.Total != 1 || got.Direct[0].Name != "Sum" {
		t.Fatalf("the impact of Price changed to %+v", got)
	}

	// A new definition of a computed field is checked against what reads
	// it: a reader without a Revalidator is invalidated, so the edit of
	// Total is refused while Echo reads it.
	echo := addField(admin, tasks.ID, "Echo", "testComputed", computedBody(total.ID))
	updateField(admin, total.ID, map[string]any{"options": computedBody(stage.ID)}).
		refused(http.StatusConflict, "changing the definition of this field")
	updateField(admin, total.ID, map[string]any{"options": computedBody(price.ID, stage.ID)}).
		refused(http.StatusConflict, `"Echo" in "Tasks"`)
	// Its own reads are still checked: a field in the trash cannot be read.
	notes := fieldNamed(admin, getTable(admin, tasks.ID), "Notes")
	trashField(admin, notes.ID).wantStatus(http.StatusNoContent)
	trashField(admin, echo.ID).wantStatus(http.StatusNoContent)
	updateField(admin, total.ID, map[string]any{"options": computedBody(notes.ID)}).
		refused(http.StatusUnprocessableEntity, "does not exist or is in the trash")
	updateField(admin, total.ID, map[string]any{"options": computedBody(price.ID, stage.ID)}).wantStatus(http.StatusOK)
}

func TestATypeChangeIsRefusedWhileAReaderCannotComputeWithIt(t *testing.T) {
	_, admin, _, _, tasks, _ := dependentBase(t)
	code := addField(admin, tasks.ID, "Code", "text", nil)
	label := addField(admin, tasks.ID, "Label", "testComputed", computedBody(code.ID))

	// A type change through PATCH names the reader.
	updateField(admin, code.ID, map[string]any{"type": "email"}).
		refused(http.StatusConflict, "changing the type of this field")
	updateField(admin, code.ID, map[string]any{"type": "email"}).refused(http.StatusConflict, `"Label" in "Tasks"`)
	// So does a conversion: the preview reports the reader and is blocked,
	// and a confirmation cannot go through.
	preview := conversionPreview(admin, code.ID, "number")
	if preview.Impact.Total != 1 || !slices.Equal(impactIDs(preview.Impact.Direct), []uuid.UUID{label.ID}) {
		t.Fatalf("the preview's impact is %+v", preview.Impact)
	}
	if preview.BlockedReason == "" || !strings.Contains(preview.BlockedReason, `"Label" in "Tasks"`) {
		t.Fatalf("the preview is not blocked by its reader: %q", preview.BlockedReason)
	}
	admin.send(http.MethodPost, url("fields", code.ID.String(), "conversion"),
		map[string]any{"type": "number", "token": preview.Token}).refused(http.StatusConflict, "changing the type of this field")
	fresh := fieldNamed(admin, getTable(admin, tasks.ID), "Code")
	if fresh.Type != "text" {
		t.Fatalf("Code is now a %s field", fresh.Type)
	}

	// Without the reader the same changes go through.
	trashField(admin, label.ID).wantStatus(http.StatusNoContent)
	updateField(admin, code.ID, map[string]any{"type": "email"}).wantStatus(http.StatusOK)
	if got := fieldImpact(admin, code.ID); got.Total != 0 {
		t.Fatalf("a field in the trash still reads Code: %+v", got)
	}
}

func TestARevalidatorKeepsAReaderAliveWhenItStillComputes(t *testing.T) {
	_, admin, _, _, tasks, _ := dependentBase(t)
	code := addField(admin, tasks.ID, "Code", "text", nil)
	anyText := addField(admin, tasks.ID, "Any text", "testFormula", formulaBody(`T({Code})`))
	upper := addField(admin, tasks.ID, "Upper", "testFormula", formulaBody(`UPPER({Code})`))
	bare := addField(admin, tasks.ID, "Bare", "testFormula", formulaBody(`{Code}`))

	// text → email keeps every kind a formula sees: all three still compile
	// to what they did, so the change is supported although three fields
	// read Code.
	updateField(admin, code.ID, map[string]any{"type": "email"}).wantStatus(http.StatusOK)
	if got := fieldImpact(admin, code.ID); got.Total != 3 || !slices.Equal(impactIDs(got.Direct),
		[]uuid.UUID{anyText.ID, upper.ID, bare.ID}) {
		t.Fatalf("the impact of Code is %+v, want Any text, Upper and Bare", got)
	}
	// The preview reports the readers and is not blocked: T() and UPPER()
	// still compile, and {Code} is still text.
	preview := conversionPreview(admin, code.ID, "longText")
	if preview.Impact.Total != 3 || preview.BlockedReason != "" {
		t.Fatalf("the preview is blocked (%q) or miscounted: %+v", preview.BlockedReason, preview.Impact)
	}
	admin.ok(http.MethodPost, url("fields", code.ID.String(), "conversion"),
		map[string]any{"type": "longText", "token": preview.Token}, nil)

	// longText → number: T() takes any value and stays text, but UPPER()
	// needs text and {Code} would become a number. Both are named.
	preview = conversionPreview(admin, code.ID, "number")
	if preview.Impact.Total != 3 {
		t.Fatalf("the impact is %+v", preview.Impact)
	}
	if !strings.Contains(preview.BlockedReason, `"Upper" in "Tasks" cannot compute with this change`) {
		t.Fatalf("the preview is blocked for the wrong reason: %q", preview.BlockedReason)
	}
	admin.send(http.MethodPost, url("fields", code.ID.String(), "conversion"),
		map[string]any{"type": "number", "token": preview.Token}).refused(http.StatusConflict, "cannot compute with this change")
	// With Upper gone, Bare refuses next: its result type would change.
	trashField(admin, upper.ID).wantStatus(http.StatusNoContent)
	if preview = conversionPreview(admin, code.ID, "number"); !strings.Contains(preview.BlockedReason, `"Bare" in "Tasks"`) ||
		!strings.Contains(preview.BlockedReason, "its result would become number instead of text") {
		t.Fatalf("Bare does not refuse: %q", preview.BlockedReason)
	}
	// T({Code}) alone survives, and the conversion goes through.
	updateField(admin, bare.ID, map[string]any{"options": formulaBody(`T({Code}) & "!"`)}).wantStatus(http.StatusOK)
	preview = conversionPreview(admin, code.ID, "number")
	if preview.Impact.Total != 2 || preview.BlockedReason != "" {
		t.Fatalf("the preview is blocked (%q): %+v", preview.BlockedReason, preview.Impact)
	}
	admin.ok(http.MethodPost, url("fields", code.ID.String(), "conversion"),
		map[string]any{"type": "number", "token": preview.Token}, nil)
	if fresh := fieldNamed(admin, getTable(admin, tasks.ID), "Code"); fresh.Type != "number" {
		t.Fatalf("Code is a %s field", fresh.Type)
	}
}

func TestAFormulaRegistersWhatItCompilesTo(t *testing.T) {
	_, admin, _, _, tasks, people := dependentBase(t)
	price := addField(admin, tasks.ID, "Price", "number", nil)
	qty := addField(admin, tasks.ID, "Qty", "number", nil)
	total := addField(admin, tasks.ID, "Total", "testFormula", formulaBody(`{Price} * {Qty}`))

	// The options hold exactly Compiled.FieldIDs: once each, first use
	// first, and those are the edges.
	var stored formulaOptions
	if err := json.Unmarshal(toJSON(total.Options), &stored); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stored.FieldIDs, []uuid.UUID{price.ID, qty.ID}) || stored.Type != "number" {
		t.Fatalf("the stored formula is %+v", stored)
	}
	if got := fieldImpact(admin, qty.ID); got.Total != 1 || !slices.Equal(impactIDs(got.Direct), []uuid.UUID{total.ID}) {
		t.Fatalf("the impact of Qty is %+v", got)
	}

	// A formula cannot reference itself: the compiler does not know the
	// field being prepared, and reports it.
	admin.send(http.MethodPost, url("tables", tasks.ID.String(), "fields"), map[string]any{
		"name": "Echo", "type": "testFormula", "options": formulaBody(`{Echo}`),
	}).refused(http.StatusUnprocessableEntity, `no field "Echo"`)
	// A cycle closed by an edit is found by the graph, which names the
	// chain. Echo reads Total; Total reading Echo would close a cycle.
	echo := addField(admin, tasks.ID, "Echo", "testFormula", formulaBody(`{Total}`))
	updateField(admin, total.ID, map[string]any{"options": formulaBody(`{Echo}`)}).
		refused(http.StatusUnprocessableEntity, `"Total" would depend on itself: "Total" → "Echo" → "Total".`)
	// Total still reads Price and Qty, and Echo still reads Total.
	if got := fieldImpact(admin, total.ID); got.Total != 1 || got.Direct[0].FieldID != echo.ID {
		t.Fatalf("the refused edit changed the graph: %+v", got)
	}
	if got := fieldImpact(admin, price.ID); got.Total != 2 || !slices.Equal(impactIDs(got.Direct), []uuid.UUID{total.ID}) {
		t.Fatalf("the impact of Price is %+v", got)
	}
	// A reference to a field of another table does not resolve either.
	other := getTable(admin, people.ID)
	admin.send(http.MethodPost, url("tables", tasks.ID.String(), "fields"), map[string]any{
		"name": "Elsewhere", "type": "testFormula", "options": formulaBody(`{` + primary(admin, other).ID.String() + `}`),
	}).refused(http.StatusUnprocessableEntity, "no field")
}

func TestADependentMustReadLiveFieldsOfItsBase(t *testing.T) {
	s, admin, ws, _, tasks, people := dependentBase(t)
	gone := fieldNamed(admin, getTable(admin, tasks.ID), "Notes")
	trashField(admin, gone.ID).wantStatus(http.StatusNoContent)

	for name, ids := range map[string][]uuid.UUID{
		"Nowhere":  {uuid.New()},
		"Trashed":  {gone.ID},
		"NotField": {people.ID},
	} {
		admin.send(http.MethodPost, url("tables", tasks.ID.String(), "fields"), map[string]any{
			"name": name, "type": "testComputed", "options": computedBody(ids...),
		}).refused(http.StatusUnprocessableEntity, "does not exist or is in the trash")
	}
	// A field of another base is not part of the graph, so it cannot be read.
	other := createBase(admin, ws.ID, "Elsewhere")
	foreign := addField(admin, firstTable(admin, other.ID).ID, "Foreign", "text", nil)
	admin.send(http.MethodPost, url("tables", tasks.ID.String(), "fields"), map[string]any{
		"name": "Foreign", "type": "testComputed", "options": computedBody(foreign.ID),
	}).refused(http.StatusUnprocessableEntity, "does not exist or is in the trash")
	// The same field of this base is fine once it is back, and it counts
	// as a reader from then on.
	restore(admin, trashItem(admin, ws.ID, "field", gone.ID)).wantStatus(http.StatusOK)
	reader := addField(admin, tasks.ID, "Reader", "testComputed", computedBody(gone.ID))
	if s.readers(gone.ID) != 1 || fieldImpact(admin, gone.ID).Direct[0].FieldID != reader.ID {
		t.Fatal("the restored field is not read by the new field")
	}
}

func TestACycleBetweenComputedFieldsIsRefused(t *testing.T) {
	_, admin, _, _, tasks, _ := dependentBase(t)
	a := addField(admin, tasks.ID, "A", "testComputed", computedBody())
	b := addField(admin, tasks.ID, "B", "testComputed", computedBody(a.ID))

	// Self-reference, a two-field cycle closed by an edit, and a cycle
	// through a third field are all refused before anything is written.
	updateField(admin, b.ID, map[string]any{"options": computedBody(b.ID)}).
		refused(http.StatusUnprocessableEntity, `"B" cannot depend on itself.`)
	updateField(admin, a.ID, map[string]any{"options": computedBody(b.ID)}).
		refused(http.StatusUnprocessableEntity, `"A" would depend on itself: "A" → "B" → "A".`)
	c := addField(admin, tasks.ID, "C", "testComputed", computedBody(b.ID))
	updateField(admin, a.ID, map[string]any{"options": computedBody(c.ID)}).
		refused(http.StatusUnprocessableEntity, `"A" would depend on itself: "A" → "C" → "B" → "A".`)
	// A's definition did not change, so the graph is as it was.
	var stored struct {
		FieldIDs []uuid.UUID `json:"fieldIds"`
	}
	_ = json.Unmarshal(toJSON(fieldNamed(admin, getTable(admin, tasks.ID), "A").Options), &stored)
	if len(stored.FieldIDs) != 0 {
		t.Fatalf("A reads %v", stored.FieldIDs)
	}
	// A is read by B, so its definition is locked until B is gone.
	updateField(admin, a.ID, map[string]any{"options": computedBody(fieldNamed(admin, getTable(admin, tasks.ID), "Notes").ID)}).
		refused(http.StatusConflict, "changing the definition of this field")
	trashField(admin, c.ID).wantStatus(http.StatusNoContent)
	trashField(admin, b.ID).wantStatus(http.StatusNoContent)
	// Reading a field that reads nothing is fine.
	updateField(admin, a.ID, map[string]any{"options": computedBody(fieldNamed(admin, getTable(admin, tasks.ID), "Notes").ID)}).wantStatus(http.StatusOK)
}

func TestALinkThatIsReadCannotBePointedElsewhere(t *testing.T) {
	_, admin, _, base, tasks, people := dependentBase(t)
	owners := addField(admin, tasks.ID, "Owners", "link", linkBody(people.ID, "", ""))
	addField(admin, tasks.ID, "Summary", "testComputed", computedBody(owners.ID))
	tags := createTable(admin, base.ID, "Tags")

	// Pointing the link at another table changes what Summary reads.
	updateField(admin, owners.ID, map[string]any{"options": linkBody(tags.ID, "", "")}).
		refused(http.StatusConflict, "pointing this link at another table")
	updateField(admin, owners.ID, map[string]any{"options": linkBody(tags.ID, "", "")}).
		refused(http.StatusConflict, `"Summary" in "Tasks"`)
	// The relation and the delete behaviour are supported, and so is the
	// name.
	updateField(admin, owners.ID, map[string]any{"options": linkBody(people.ID, "oneToMany", "blockDelete")}).wantStatus(http.StatusOK)
	updateField(admin, owners.ID, map[string]any{"name": "People"}).wantStatus(http.StatusOK)
	// Trashing the link is refused while Summary reads it.
	trashField(admin, owners.ID).refused(http.StatusConflict, `"Summary" in "Tasks"`)
	// A link that nothing reads can be pointed elsewhere, but not at a
	// table in the trash.
	addField(admin, tasks.ID, "Tags", "link", linkBody(tags.ID, "", ""))
	tagsLink := fieldNamed(admin, getTable(admin, tasks.ID), "Tags")
	updateField(admin, tagsLink.ID, map[string]any{"options": linkBody(people.ID, "", "")}).wantStatus(http.StatusOK)
	trashTable(admin, tags.ID).wantStatus(http.StatusNoContent)
	updateField(admin, tagsLink.ID, map[string]any{"options": linkBody(tags.ID, "", "")}).
		refused(http.StatusUnprocessableEntity, "trash")
	// Remove Summary: Owners can be pointed at another table, and trashed.
	summary := fieldNamed(admin, getTable(admin, tasks.ID), "Summary")
	trashField(admin, summary.ID).wantStatus(http.StatusNoContent)
	updateField(admin, owners.ID, map[string]any{"options": linkBody(tasks.ID, "", "")}).wantStatus(http.StatusOK)
	trashField(admin, owners.ID).wantStatus(http.StatusNoContent)
}

func TestRestoreChecksWhatARestoredFieldReads(t *testing.T) {
	s, admin, ws, _, tasks, _ := dependentBase(t)
	price := addField(admin, tasks.ID, "Price", "number", nil)
	qty := addField(admin, tasks.ID, "Qty", "number", nil)
	total := addField(admin, tasks.ID, "Total", "testComputed", computedBody(price.ID, qty.ID))

	// From the inside out: Total first, then Qty and Price.
	trashField(admin, total.ID).wantStatus(http.StatusNoContent)
	trashField(admin, price.ID).wantStatus(http.StatusNoContent)
	trashField(admin, qty.ID).wantStatus(http.StatusNoContent)
	restore(admin, trashItem(admin, ws.ID, "field", total.ID)).
		refused(http.StatusUnprocessableEntity, `Restore the field "Price" in "Tasks" before restoring "Total".`)
	restore(admin, trashItem(admin, ws.ID, "field", price.ID)).wantStatus(http.StatusOK)
	restore(admin, trashItem(admin, ws.ID, "field", total.ID)).
		refused(http.StatusUnprocessableEntity, `Restore the field "Qty" in "Tasks" before restoring "Total".`)
	restore(admin, trashItem(admin, ws.ID, "field", qty.ID)).wantStatus(http.StatusOK)
	restore(admin, trashItem(admin, ws.ID, "field", total.ID)).wantStatus(http.StatusOK)
	if s.readers(price.ID) != 1 || s.readers(qty.ID) != 1 {
		t.Fatal("the restored field does not read what it read")
	}
	// A dependency purged for good leaves the reader unrestorable, and
	// named so.
	trashField(admin, total.ID).wantStatus(http.StatusNoContent)
	trashField(admin, qty.ID).wantStatus(http.StatusNoContent)
	purge(admin, trashItem(admin, ws.ID, "field", qty.ID)).wantStatus(http.StatusNoContent)
	restore(admin, trashItem(admin, ws.ID, "field", total.ID)).
		refused(http.StatusUnprocessableEntity, "deleted for good")
	// Trashing Price is now fine: its only reader is in the trash.
	trashField(admin, price.ID).wantStatus(http.StatusNoContent)
}

func TestATableComesBackOnlyWhenItsLinksTargetsAreBack(t *testing.T) {
	_, admin, ws, base, tasks, people := dependentBase(t)
	addField(admin, tasks.ID, "Owners", "link", linkBody(people.ID, "", ""))

	// Tasks leaves with its link; People is free once Tasks is gone.
	trashTable(admin, people.ID).refused(http.StatusConflict, "links to this table")
	trashTable(admin, tasks.ID).wantStatus(http.StatusNoContent)
	trashTable(admin, people.ID).wantStatus(http.StatusNoContent)
	// Tasks cannot come back while the table its link points at is away,
	// and the refused restore leaves it in the trash.
	restore(admin, trashItem(admin, ws.ID, "table", tasks.ID)).
		refused(http.StatusUnprocessableEntity, `Restore the table "People" before restoring "Owners": it reads it.`)
	for _, listed := range listTables(admin, base.ID) {
		if listed.ID == tasks.ID {
			t.Fatal("Tasks came back without its link's table")
		}
	}
	restore(admin, trashItem(admin, ws.ID, "table", people.ID)).wantStatus(http.StatusOK)
	restore(admin, trashItem(admin, ws.ID, "table", tasks.ID)).wantStatus(http.StatusOK)
	if got := tableImpact(admin, people.ID); got.Total != 1 {
		t.Fatalf("the link did not come back with its table: %+v", got)
	}
	// A self-link never keeps its table from coming back.
	addField(admin, people.ID, "Peers", "link", linkBody(people.ID, "", ""))
	trashTable(admin, tasks.ID).wantStatus(http.StatusNoContent)
	trashTable(admin, people.ID).wantStatus(http.StatusNoContent)
	restore(admin, trashItem(admin, ws.ID, "table", people.ID)).wantStatus(http.StatusOK)
}

func TestAStaleConversionPreviewCannotInvalidateADependent(t *testing.T) {
	s, admin, _, _, tasks, _ := dependentBase(t)
	code := addField(admin, tasks.ID, "Code", "text", nil)

	// The preview sees no reader and is not blocked.
	preview := conversionPreview(admin, code.ID, "number")
	if preview.Impact.Total != 0 || preview.BlockedReason != "" {
		t.Fatalf("the preview is %+v", preview)
	}
	// Somebody adds a reader before the confirmation. The token no longer
	// matches, so the confirmation is refused instead of stranding it.
	reader := addField(admin, tasks.ID, "Label", "testComputed", computedBody(code.ID))
	admin.send(http.MethodPost, url("fields", code.ID.String(), "conversion"),
		map[string]any{"type": "number", "token": preview.Token}).refused(http.StatusConflict, "Preview the conversion again")
	if fresh := fieldNamed(admin, getTable(admin, tasks.ID), "Code"); fresh.Type != "text" || s.readers(code.ID) != 1 {
		t.Fatal("the stale preview went through")
	}
	// A fresh preview is blocked and names the reader.
	preview = conversionPreview(admin, code.ID, "number")
	if preview.Impact.Total != 1 || !strings.Contains(preview.BlockedReason, `"Label" in "Tasks"`) || preview.Token == "" {
		t.Fatalf("the fresh preview is %+v", preview)
	}
	// The reader leaving again changes the token back to a schema without
	// readers, and the conversion goes through.
	trashField(admin, reader.ID).wantStatus(http.StatusNoContent)
	preview = conversionPreview(admin, code.ID, "number")
	if preview.Impact.Total != 0 || preview.BlockedReason != "" {
		t.Fatalf("the preview is %+v", preview)
	}
	admin.ok(http.MethodPost, url("fields", code.ID.String(), "conversion"),
		map[string]any{"type": "number", "token": preview.Token}, nil)
}

func TestConcurrentChangesCannotStrandADependent(t *testing.T) {
	s, admin, _, _, tasks, _ := dependentBase(t)
	// Several rounds: trashing a field and adding a reader of it start at
	// the same time. Whatever the order, exactly one goes through, and a
	// live field has its reader while a trashed one has none.
	for round := range 8 {
		price := addField(admin, tasks.ID, fmt.Sprintf("Price %d", round), "number", nil)
		var wg sync.WaitGroup
		results := make([]response, 2)
		wg.Add(2)
		go func() {
			defer wg.Done()
			results[0] = trashField(admin, price.ID)
		}()
		go func() {
			defer wg.Done()
			results[1] = admin.send(http.MethodPost, url("tables", tasks.ID.String(), "fields"), map[string]any{
				"name": fmt.Sprintf("Total %d", round), "type": "testComputed", "options": computedBody(price.ID),
			})
		}()
		wg.Wait()
		trashed, added := results[0], results[1]
		switch {
		case trashed.status == http.StatusNoContent && added.status == http.StatusCreated:
			t.Fatalf("round %d: the field was trashed and a reader of it was added at once", round)
		case trashed.status == http.StatusNoContent:
			added.refused(http.StatusUnprocessableEntity, "does not exist or is in the trash")
			if s.readers(price.ID) != 0 {
				t.Fatalf("round %d: a trashed field has a live reader", round)
			}
		case added.status == http.StatusCreated:
			trashed.refused(http.StatusConflict, "depends on this field")
			if s.readers(price.ID) != 1 || fieldImpact(admin, price.ID).Total != 1 {
				t.Fatalf("round %d: the live field's reader is missing", round)
			}
		default:
			t.Fatalf("round %d: trash = %d %s, add = %d %s", round, trashed.status, trashed.body, added.status, added.body)
		}
	}
}

func TestTheImpactIsOnlyForMembersOfTheWorkspace(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Private")
	table := createTable(admin, base.ID, "Secrets")
	field := primary(admin, table)

	outsider := s.stranger("someone@example.org", "Someone")
	outsider.send(http.MethodGet, url("fields", field.ID.String(), "impact"), nil).refused(http.StatusNotFound, "not found")
	outsider.send(http.MethodGet, url("tables", table.ID.String(), "impact"), nil).refused(http.StatusNotFound, "not found")
	// A member with no editor role still sees the impact: it is a read.
	other := s.stranger("viewer@example.org", "Viewer")
	testutil.AddMembership(t, s.pool, ws.ID, other.session().User.ID, "viewer")
	if got := fieldImpact(other, field.ID); got.Total != 0 {
		t.Fatalf("the impact of a plain field is %+v", got)
	}
	// An unknown id is not found for a member too.
	admin.send(http.MethodGet, url("fields", uuid.NewString(), "impact"), nil).refused(http.StatusNotFound, "not found")
	admin.send(http.MethodGet, url("tables", uuid.NewString(), "impact"), nil).refused(http.StatusNotFound, "not found")
}

// toJSON re-encodes a decoded options object for a test that reads it.
func toJSON(v any) []byte {
	out, _ := json.Marshal(v)
	return out
}
