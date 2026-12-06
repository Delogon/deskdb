package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

// schemaDeniedMessage is what a token without the schema capability hears
// when it calls a schema tool anyway.
const schemaDeniedMessage = "This token may not change tables and fields. Its owner can allow that in DeskDB under API tokens."

// schemaNote closes every answer of the schema tools: what they leave to
// people.
const schemaNote = "Changing a field's type, removing fields or tables and changing views are not done through MCP: use the DeskDB app. " +
	"The same goes for retention (deleting old readings), summary tables, search by meaning and converting a table to a time series: " +
	"a person with the schema right does these in the app (retention and conversion also need the delete right and the admin role of the base). " +
	"In a base that holds personal data, schema changes need a token with the capability 'See personal data' (personal) whose owner may see personal data."

// maxNewFields bounds the fields of one call.
const maxNewFields = 100

// fieldSpec is one field an agent asks for. The type decides which of the
// optional properties apply; a property that does not fit the type is
// refused.
type fieldSpec struct {
	Name        string   `json:"name" desc:"Name of the field."`
	Type        string   `json:"type" enum:"text,longText,number,checkbox,singleSelect,multiSelect,date,dateTime,url,email,phone,rating,collaborator,attachment,link,formula,autoNumber,createdTime,lastModifiedTime,createdBy,lastModifiedBy" desc:"The field type. lookup and rollup fields are made in the app."`
	Description string   `json:"description,omitempty" desc:"A short hint for people, at most 2000 characters."`
	Required    bool     `json:"required,omitempty" desc:"Records must have a value."`
	Unique      bool     `json:"unique,omitempty" desc:"Non-empty values must be unique in the table."`
	Choices     []string `json:"choices,omitempty" desc:"singleSelect and multiSelect only: the names of the options."`
	Format      string   `json:"format,omitempty" enum:"integer,decimal,percent,currency" desc:"number only. Default integer (whole numbers)."`
	Precision   *int     `json:"precision,omitempty" desc:"number only, with decimal, percent or currency: the decimals, 0 to 10."`
	Currency    string   `json:"currency,omitempty" desc:"number only, with format currency: the ISO 4217 code, for example EUR."`
	MaxRating   *int     `json:"max_rating,omitempty" desc:"rating only: the highest rating, default 5."`
	Formula     string   `json:"formula,omitempty" desc:"formula only: the formula, with fields of this table written as {Field name}."`
	LinkTo      string   `json:"link_to,omitempty" desc:"link only: name or id of the table whose records are linked. It must be a table of the same base that this token reaches."`
	Hierarchy   bool     `json:"hierarchy,omitempty" desc:"link only, with link_to the table itself: the field holds the parent of a record (one record at most, never a loop), so the records form a tree. deskdb_traverse walks it. Only in deskdb_change_fields: a new table cannot link to itself yet."`
}

type createTableInput struct {
	Base   string      `json:"base,omitempty" desc:"Name or id of the base. May be left out when the token reaches only one base."`
	Name   string      `json:"name" desc:"Name of the new table."`
	Fields []fieldSpec `json:"fields,omitempty" desc:"The fields in order, at most 100. The first one is the table's primary field, which labels the records, and must be of type text; it is 'Name' when you give no fields. With a time_series storage they are the fields besides the ones it makes (the time field, the series fields and a number field 'Value')."`
	// Storage asks for a time series (M7-D18).
	Storage *storageSpec `json:"storage,omitempty" desc:"Leave out for an ordinary table. {\"kind\":\"time_series\"} makes a table of readings over time. The settings of it are fixed once the table exists. Retention (deleting old readings), summary tables, search by meaning and converting a table are not available here: a person does those in the app."`
}

func createTableTool() Tool {
	return NewTool(Spec{
		Name:  "deskdb_create_table",
		Title: "Create a table",
		Description: "Creates a table in a base with its fields in one call, for example 'a table for invoices with Number, Customer, " +
			"Amount, Status and Due date'. Each field has a name and a type (text, longText, number, checkbox, singleSelect, " +
			"multiSelect, date, dateTime, url, email, phone, rating, collaborator, attachment, link, formula, autoNumber and the " +
			"system types); a select field takes its options as 'choices', a link field the table it points to as 'link_to'. The first " +
			"field is the primary field and must be text. All or none: if one field is not valid nothing is created and the answer " +
			"names the field. The answer lists the table and every field with its id. It adds a table, nothing else: the " +
			"tool changes no existing table; use deskdb_change_fields to add or rename fields of one. " +
			"With 'storage' kind time_series it makes a table of readings over time (the time field, its series fields and a number field 'Value' are made " +
			"for you, and 'fields' adds more): use it for sensor values, events or prices that will grow large, not for lists of things. " + schemaNote,
		Group:  GroupSchema,
		Denied: schemaDeniedMessage,
	}, createTable)
}

type createdField struct {
	ID      uuid.UUID `json:"id"`
	Name    string    `json:"name"`
	Type    string    `json:"type"`
	Primary bool      `json:"primary,omitempty"`
}

type createTableAnswer struct {
	TableID uuid.UUID      `json:"tableId"`
	Table   string         `json:"table"`
	Base    string         `json:"base"`
	Fields  []createdField `json:"fields"`
	Note    string         `json:"note"`
}

func createTable(ctx context.Context, env *Env, in createTableInput) (Result, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return Result{}, UserError("Give the table a name: argument 'name' is empty.")
	}
	if len(in.Fields) > maxNewFields {
		return Result{}, UserErrorf("A call takes at most %d fields and 'fields' has %d. Create the table with fewer and add the rest with deskdb_change_fields.", maxNewFields, len(in.Fields))
	}
	if err := checkWritable(ctx); err != nil {
		return Result{}, err
	}
	base, _, err := env.findBase(ctx, in.Base)
	if err != nil {
		return Result{}, err
	}
	existing, err := env.Tables.List(ctx, env.Actor, base.ID)
	if err != nil {
		return Result{}, err
	}
	names := make([]string, len(existing))
	for i, t := range existing {
		names[i] = t.Name
		if strings.EqualFold(t.Name, name) {
			return Result{}, UserErrorf("The base '%s' already has a table called '%s'. Choose another name, or use deskdb_change_fields to change that table.", base.Name, t.Name)
		}
	}

	if in.Storage != nil && in.Storage.Kind == "time_series" { // M7-D18
		return env.createTimeSeriesTable(ctx, base, name, in)
	}
	if in.Storage != nil && in.Storage.Kind != "" && in.Storage.Kind != "standard" {
		return Result{}, UserErrorf("storage.kind '%s' is not available: use 'time_series', or leave 'storage' out for an ordinary table.", in.Storage.Kind)
	}
	specs := in.Fields
	if len(specs) == 0 {
		specs = []fieldSpec{{Name: "Name", Type: string(fieldtypes.Text)}}
	}
	probs := &problems{}
	if specs[0].Type != string(fieldtypes.Text) {
		probs.add("%s: the first field is the primary field, which labels the records, and must be of type text; it is '%s'.", at("fields", 0), specs[0].Type)
	}
	if strings.EqualFold(strings.TrimSpace(specs[0].LinkTo), name) {
		probs.add("%s: a link to the new table itself cannot be made yet; create the table first and add the link with deskdb_change_fields.", at("fields", 0))
	}
	fields := env.newFields(ctx, base, nil, specs, name, probs)
	if probs.any() {
		return Result{}, probs.asError("The table is not valid.")
	}
	fields[0].IsPrimary = true

	created, err := env.Tables.CreateWithFields(ctx, env.Actor, base.ID, name, fields)
	if err != nil {
		return Result{}, err
	}
	out := createTableAnswer{TableID: created.ID, Table: created.Name, Base: base.Name, Note: schemaNote}
	for _, f := range created.Fields {
		out.Fields = append(out.Fields, createdField{ID: f.ID, Name: f.Name, Type: f.Type, Primary: f.IsPrimary})
	}
	return Object(out), nil
}

// createTimeSeriesTable checks the whole call, creates the table with its
// storage and adds the other fields.
func (e *Env) createTimeSeriesTable(ctx context.Context, base api.Base, name string, in createTableInput) (Result, error) {
	probs := &problems{}
	st := e.timeSeriesStorage(ctx, base, *in.Storage, probs)
	// The table makes these fields itself: the others must not clash.
	var made []tables.Field
	if st != nil {
		tn := st.TimeFieldName
		if tn == "" {
			tn = "Time"
		}
		made = append(made, tables.Field{Name: tn}, tables.Field{Name: "Value"}, tables.Field{Name: "Reading"})
		for _, sf := range st.SeriesFields {
			made = append(made, tables.Field{Name: sf.Name})
		}
	}
	for i, spec := range in.Fields {
		if spec.Type == "reference" {
			probs.add("%s, field '%s': a reference field is a series field of a time series: give it in storage.series_fields with reference_to.", at("fields", i), spec.Name)
		}
	}
	extra := e.newFields(ctx, base, made, in.Fields, name, probs)
	if probs.any() {
		return Result{}, probs.asError("The table is not valid.")
	}
	return e.createTimeSeries(ctx, base, name, st, extra, in.Fields)
}

// selectColors are the colours new options take in turn.
var selectColors = []string{"#2457e6", "#0a8a3a", "#c0392b", "#d97706", "#7c3aed", "#0891b2", "#be185d", "#64748b"}

// newFields turns what an agent asked for into fields for the tables
// service, collecting what is wrong with each. existing are the fields the
// table has already (none for a new table); selfTable is the name of the table
// the fields go to, to refuse a link to itself where it cannot work.
func (e *Env) newFields(ctx context.Context, base api.Base, existing []tables.Field, specs []fieldSpec, selfTable string, probs *problems) []tables.NewField {
	out := make([]tables.NewField, len(specs))
	taken := map[string]int{}
	for _, f := range existing {
		taken[strings.ToLower(f.Name)] = -1
	}
	for i, spec := range specs {
		where := at("fields", i)
		if strings.TrimSpace(spec.Name) == "" {
			probs.add("%s: 'name' is empty.", where)
		} else if prev, dup := taken[strings.ToLower(strings.TrimSpace(spec.Name))]; dup {
			if prev < 0 {
				probs.add("%s: the table already has a field called '%s'.", where, spec.Name)
			} else {
				probs.add("%s: the name '%s' is already used by %s.", where, spec.Name, at("fields", prev))
			}
		} else {
			taken[strings.ToLower(strings.TrimSpace(spec.Name))] = i
		}
		typ, ok := e.creatableType(spec.Type)
		if !ok {
			probs.add("%s, field '%s': the type '%s' cannot be created here. Types: %s.", where, spec.Name, spec.Type, creatableTypeList())
			continue
		}
		options, msg := e.fieldOptions(ctx, base, spec, selfTable)
		if msg != "" {
			probs.add("%s, field '%s': %s", where, spec.Name, msg)
			continue
		}
		if spec.Required && (typ.ReadOnly() || typ.IsSystem()) {
			probs.add("%s, field '%s': a %s field cannot be required.", where, spec.Name, spec.Type)
		}
		if spec.Unique && (typ.ReadOnly() || typ.Virtual() || typ.ID() == fieldtypes.Checkbox || typ.ID() == fieldtypes.MultiSelect) {
			probs.add("%s, field '%s': a %s field cannot enforce unique values.", where, spec.Name, spec.Type)
		}
		out[i] = tables.NewField{
			ID: uuid.New(), Name: spec.Name, Description: spec.Description, Type: fieldtypes.ID(spec.Type),
			Options: options, Required: spec.Required, Unique: spec.Unique,
		}
	}
	return out
}

// creatableTypes are the field types an agent may create: those a person can
// create by hand, but not the two that read other tables' fields, whose
// options are too intricate to give blind.
var creatableTypes = []fieldtypes.ID{
	fieldtypes.Text, fieldtypes.LongText, fieldtypes.Number, fieldtypes.Checkbox, fieldtypes.SingleSelect,
	fieldtypes.MultiSelect, fieldtypes.Date, fieldtypes.DateTime, fieldtypes.URL, fieldtypes.Email,
	fieldtypes.Phone, fieldtypes.Rating, fieldtypes.Collaborator, fieldtypes.Attachment, fieldtypes.Link,
	fieldtypes.Formula, fieldtypes.AutoNumber, fieldtypes.CreatedTime, fieldtypes.LastModifiedTime,
	fieldtypes.CreatedBy, fieldtypes.LastModifiedBy,
}

func creatableTypeList() string {
	names := make([]string, len(creatableTypes))
	for i, t := range creatableTypes {
		names[i] = string(t)
	}
	return strings.Join(names, ", ")
}

func (e *Env) creatableType(id string) (fieldtypes.Type, bool) {
	for _, t := range creatableTypes {
		if string(t) == id {
			return e.Tables.FieldType(t)
		}
	}
	return nil, false
}

// fieldOptions builds the options of a field from the typed properties of
// the spec. A property the type has no use for is a message, so that a model
// learns what it got wrong instead of having it ignored.
func (e *Env) fieldOptions(ctx context.Context, base api.Base, s fieldSpec, selfTable string) (json.RawMessage, string) {
	type used struct {
		prop string
		set  bool
		only string
	}
	for _, u := range []used{
		{"choices", len(s.Choices) > 0, "singleSelect and multiSelect"},
		{"format", s.Format != "", "number"},
		{"precision", s.Precision != nil, "number"},
		{"currency", s.Currency != "", "number"},
		{"max_rating", s.MaxRating != nil, "rating"},
		{"formula", s.Formula != "", "formula"},
		{"link_to", s.LinkTo != "", "link"},
		{"hierarchy", s.Hierarchy, "link"},
	} {
		if !u.set {
			continue
		}
		ok := false
		for _, t := range strings.Split(u.only, " and ") {
			ok = ok || t == s.Type
		}
		if !ok {
			return nil, fmt.Sprintf("'%s' is for %s fields, not %s.", u.prop, u.only, s.Type)
		}
	}
	obj := map[string]any{}
	switch fieldtypes.ID(s.Type) {
	case fieldtypes.SingleSelect, fieldtypes.MultiSelect:
		opts := make([]map[string]string, len(s.Choices))
		for i, c := range s.Choices {
			opts[i] = map[string]string{"name": c, "color": selectColors[i%len(selectColors)]}
		}
		obj["options"] = opts
	case fieldtypes.Number:
		if s.Format != "" {
			obj["format"] = s.Format
		}
		if s.Precision != nil {
			obj["precision"] = *s.Precision
		}
		if s.Currency != "" {
			obj["currency"] = s.Currency
		}
		if s.Format == "currency" && s.Currency == "" {
			return nil, "format currency needs 'currency', for example \"EUR\"."
		}
	case fieldtypes.Rating:
		if s.MaxRating != nil {
			obj["max"] = *s.MaxRating
		}
	case fieldtypes.Formula:
		if strings.TrimSpace(s.Formula) == "" {
			return nil, "a formula field needs 'formula'."
		}
		obj["formula"] = s.Formula
	case fieldtypes.Link:
		id, msg := e.linkTarget(ctx, base, s.LinkTo)
		if msg != "" {
			return nil, msg
		}
		obj["targetTableId"] = id.String()
		if s.Hierarchy { // M7-D18: the service checks that the link is to the table itself
			obj["hierarchy"] = true
		}
	}
	if len(obj) == 0 {
		return nil, ""
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		return nil, "the options cannot be read."
	}
	return raw, ""
}

// linkTarget finds the table a new link field points to. Only a table of the
// same base that the token's owner may see qualifies: a link never leaves the
// base, and so never leaves what the token reaches.
func (e *Env) linkTarget(ctx context.Context, base api.Base, ref string) (uuid.UUID, string) {
	if strings.TrimSpace(ref) == "" {
		return uuid.Nil, "a link field needs 'link_to', the table whose records it links."
	}
	t, err := e.findTable(ctx, base, ref)
	if err != nil {
		msg, _ := toolErrorText(err)
		return uuid.Nil, "link_to: " + msg + " A link can only point to a table of the same base."
	}
	return t.ID, ""
}
