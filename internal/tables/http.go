package tables

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Register mounts the table and field endpoints.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/tables", "listTables", "List the tables of a base"),
		auth.Protected(s.list))

	createTable := httpx.ProtectedOperation(http.MethodPost, p+"/bases/{baseId}/tables", "createTable", "Add a table to a base")
	createTable.DefaultStatus = http.StatusCreated
	httpx.Register(srv, createTable, auth.Protected(s.create))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/tables/{tableId}", "getTable", "Get a table with its fields and views"),
		auth.Protected(s.get))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPatch, p+"/tables/{tableId}", "renameTable", "Rename a table"),
		auth.Protected(s.rename))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPut, p+"/bases/{baseId}/tables/order", "reorderTables", "Set the order of the tables of a base: send every table id in the new order"),
		auth.Protected(s.reorder))

	duplicateTable := httpx.ProtectedOperation(http.MethodPost, p+"/tables/{tableId}/duplicate", "duplicateTable",
		"Copy a table with its fields and views, and optionally its records")
	duplicateTable.DefaultStatus = http.StatusCreated
	duplicateTable.Errors = append(duplicateTable.Errors, http.StatusNotFound, http.StatusConflict)
	httpx.Register(srv, duplicateTable, auth.Protected(s.duplicate))

	trashTable := httpx.ProtectedOperation(http.MethodDelete, p+"/tables/{tableId}", "trashTable", "Move a table to the trash")
	trashTable.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, trashTable, auth.Protected(s.trash))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/tables/{tableId}/fields", "listFields", "List a table's fields in order"),
		auth.Protected(s.listFields))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/fields/{fieldId}", "getField", "Get one field"),
		auth.Protected(s.getField))

	createField := httpx.ProtectedOperation(http.MethodPost, p+"/tables/{tableId}/fields", "createField", "Add a field to a table")
	createField.DefaultStatus = http.StatusCreated
	httpx.Register(srv, createField, auth.Protected(s.addField))

	updateField := httpx.ProtectedOperation(http.MethodPatch, p+"/fields/{fieldId}", "updateField",
		"Change the name, description, type or options of a field")
	updateField.Errors = append(updateField.Errors, http.StatusNotFound, http.StatusConflict)
	httpx.Register(srv, updateField, auth.Protected(s.updateField))

	previewConversion := httpx.ProtectedOperation(http.MethodPost, p+"/fields/{fieldId}/conversion/preview", "previewFieldConversion",
		"Preview how the current values would convert to a new field type")
	previewConversion.Errors = append(previewConversion.Errors, http.StatusNotFound)
	httpx.Register(srv, previewConversion, auth.Protected(s.previewFieldConversion))

	confirmConversion := httpx.ProtectedOperation(http.MethodPost, p+"/fields/{fieldId}/conversion", "confirmFieldConversion",
		"Apply a previewed field type conversion")
	confirmConversion.Errors = append(confirmConversion.Errors, http.StatusNotFound, http.StatusConflict)
	httpx.Register(srv, confirmConversion, auth.Protected(s.confirmFieldConversion))

	// #79 safe schema changes: progress and cancel of a background conversion.
	getConversion := httpx.ProtectedOperation(http.MethodGet, p+"/fields/{fieldId}/conversion", "getFieldConversion",
		"Get the progress of the latest type conversion of a field")
	getConversion.Errors = append(getConversion.Errors, http.StatusNotFound)
	httpx.Register(srv, getConversion, auth.Protected(s.getFieldConversion))
	cancelConversion := httpx.ProtectedOperation(http.MethodPost, p+"/fields/{fieldId}/conversion/cancel", "cancelFieldConversion",
		"Cancel a type conversion that runs in the background")
	cancelConversion.Errors = append(cancelConversion.Errors, http.StatusNotFound, http.StatusConflict)
	httpx.Register(srv, cancelConversion, auth.Protected(s.cancelFieldConversion))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPut, p+"/tables/{tableId}/fields/order", "reorderFields", "Set the order of the fields of a table: send every field id in the new order"),
		auth.Protected(s.reorderFields))

	duplicateField := httpx.ProtectedOperation(http.MethodPost, p+"/fields/{fieldId}/duplicate", "duplicateField", "Duplicate a field")
	duplicateField.DefaultStatus = http.StatusCreated
	httpx.Register(srv, duplicateField, auth.Protected(s.duplicateField))

	addSelectOption := httpx.ProtectedOperation(http.MethodPost, p+"/fields/{fieldId}/options", "addSelectOption",
		"Add one option to a single-select or multi-select field")
	addSelectOption.Errors = append(addSelectOption.Errors, http.StatusNotFound)
	httpx.Register(srv, addSelectOption, auth.Protected(s.addSelectOption))

	mergeSelectOptions := httpx.ProtectedOperation(http.MethodPost, p+"/fields/{fieldId}/options/merge", "mergeSelectOptions",
		"Merge one or more select options into a target option")
	mergeSelectOptions.Errors = append(mergeSelectOptions.Errors, http.StatusNotFound, http.StatusConflict)
	httpx.Register(srv, mergeSelectOptions, auth.Protected(s.mergeSelectOptions))

	trashField := httpx.ProtectedOperation(http.MethodDelete, p+"/fields/{fieldId}", "trashField", "Move a field to the trash")
	trashField.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, trashField, auth.Protected(s.trashField))

	fieldImpact := httpx.ProtectedOperation(http.MethodGet, p+"/fields/{fieldId}/impact", "getFieldImpact",
		"List the fields that depend on this field, directly and through other dependent fields")
	fieldImpact.Errors = append(fieldImpact.Errors, http.StatusNotFound)
	httpx.Register(srv, fieldImpact, auth.Protected(s.fieldImpact))

	tableImpact := httpx.ProtectedOperation(http.MethodGet, p+"/tables/{tableId}/impact", "getTableImpact",
		"List the fields that link to this table or read its fields, and what depends on them")
	tableImpact.Errors = append(tableImpact.Errors, http.StatusNotFound)
	httpx.Register(srv, tableImpact, auth.Protected(s.tableImpact))

	s.registerPersonal(srv) // M6-A19

	changeSchema := httpx.ProtectedOperation(http.MethodPost, p+"/tables/{tableId}/schema-changes", "changeTableSchema",
		"Rename a table, change fields and add fields in one transaction: all or nothing")
	changeSchema.Errors = append(changeSchema.Errors, http.StatusNotFound, http.StatusConflict)
	httpx.Register(srv, changeSchema, auth.Protected(s.changeSchema))
}

type baseInput struct {
	BaseID uuid.UUID `path:"baseId"`
}

type tableInput struct {
	TableID uuid.UUID `path:"tableId"`
}

type fieldInput struct {
	FieldID uuid.UUID `path:"fieldId"`
}

type orderBody struct {
	IDs []uuid.UUID `json:"ids" minItems:"1" doc:"Every item of the parent, in the desired order."`
}

// ---------------------------------------------------------------- tables

type listOutput struct {
	Body []api.TableSummary
}

func (s *Service) list(ctx context.Context, input *baseInput, actor auth.Actor) (*listOutput, error) {
	items, err := s.List(ctx, actor, input.BaseID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &listOutput{Body: items}, nil
}

type createTableInput struct {
	BaseID uuid.UUID `path:"baseId"`
	Body   struct {
		Name string `json:"name" maxLength:"120" doc:"Name of the table."`
		// Storage makes a time series (M7-D07); without it the table is a
		// standard one.
		Storage *api.NewTableStorage `json:"storage,omitempty" doc:"How the table keeps its records: a time series names its time and series fields."`
	}
}

func (s *Service) create(ctx context.Context, input *createTableInput, actor auth.Actor) (*tableOutput, error) {
	table, err := s.CreateWithStorage(ctx, actor, input.BaseID, input.Body.Name, input.Body.Storage)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &tableOutput{Body: table}, nil
}

type tableOutput struct {
	Body api.Table
}

func (s *Service) get(ctx context.Context, input *tableInput, actor auth.Actor) (*tableOutput, error) {
	table, err := s.Get(ctx, actor, input.TableID, authz.ActionRead)
	if err != nil {
		return nil, httpx.Err(err)
	}
	out := s.tableToAPI(table)
	if s.views != nil {
		if out.Views, err = s.views.List(ctx, s.pool, table.ID, actor.UserID); err != nil {
			return nil, httpx.Err(err)
		}
	}
	return &tableOutput{Body: out}, nil
}

type renameTableInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    struct {
		Name string `json:"name" maxLength:"120" doc:"New name of the table."`
	}
}

func (s *Service) rename(ctx context.Context, input *renameTableInput, actor auth.Actor) (*tableOutput, error) {
	table, err := s.Rename(ctx, actor, input.TableID, input.Body.Name)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &tableOutput{Body: table}, nil
}

type reorderTablesInput struct {
	BaseID uuid.UUID `path:"baseId"`
	Body   orderBody
}

type duplicateTableInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    struct {
		Name           string `json:"name,omitempty" maxLength:"120" doc:"Name of the copy. Defaults to the name of the table plus \" copy\"."`
		IncludeRecords bool   `json:"includeRecords,omitempty" doc:"Copy the records as well. Without it the copy holds the same fields and views and no records."`
	}
}

func (s *Service) duplicate(ctx context.Context, input *duplicateTableInput, actor auth.Actor) (*tableOutput, error) {
	table, err := s.Duplicate(ctx, actor, input.TableID, DuplicateOptions{
		Name: input.Body.Name, IncludeRecords: input.Body.IncludeRecords,
	})
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &tableOutput{Body: table}, nil
}

func (s *Service) reorder(ctx context.Context, input *reorderTablesInput, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.Reorder(ctx, actor, input.BaseID, input.Body.IDs); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

func (s *Service) trash(ctx context.Context, input *tableInput, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.Trash(ctx, actor, input.TableID); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

// ---------------------------------------------------------------- fields

type addFieldInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    struct {
		Name string `json:"name" maxLength:"120" doc:"Name of the field."`
		Type string `json:"type" doc:"A field type: text, longText, number, rating, checkbox, singleSelect, multiSelect, date, dateTime, url, email, phone, collaborator, formula, autoNumber, createdTime, lastModifiedTime, createdBy or lastModifiedBy."`
		// Options depend on the type, for example the choices of a select field.
		Options      any    `json:"options,omitempty"`
		Description  string `json:"description,omitempty" maxLength:"2000" doc:"A short hint shown in the header."`
		Required     bool   `json:"required,omitempty" doc:"Whether records must provide a value for this field."`
		Unique       bool   `json:"unique,omitempty" doc:"Whether non-empty values must be unique across the table."`
		DefaultValue any    `json:"defaultValue,omitempty" doc:"Default value applied when creating a record without setting this field."`
		PersonalData bool   `json:"personalData,omitempty" doc:"Mark the field as personal data: members without the permission to see personal data do not get it."`
	}
}

func (s *Service) addField(ctx context.Context, input *addFieldInput, actor auth.Actor) (*fieldOutput, error) {
	body := input.Body
	field, err := s.AddField(ctx, actor, input.TableID, NewField{
		Name: body.Name, Type: fieldtypes.ID(body.Type), Options: rawOptions(body.Options),
		Description: body.Description, Required: body.Required, Unique: body.Unique,
		DefaultValue: rawOptions(body.DefaultValue), PersonalData: body.PersonalData,
	})
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &fieldOutput{Body: field}, nil
}

type fieldOutput struct {
	Body api.Field
}

// rawOptions turns decoded JSON back into bytes. Absent options are empty.
func rawOptions(options any) json.RawMessage {
	if options == nil {
		return nil
	}
	raw, err := json.Marshal(options)
	if err != nil {
		return nil
	}
	return raw
}

type updateFieldInput struct {
	FieldID uuid.UUID `path:"fieldId"`
	Body    struct {
		Name        *string `json:"name,omitempty" maxLength:"120" doc:"New name of the field."`
		Description *string `json:"description,omitempty" maxLength:"2000" doc:"New description, or empty to remove it."`
		Type        *string `json:"type,omitempty" doc:"New type. Only changes that lose no value are allowed."`
		// Options replace the options of the field.
		Options         any   `json:"options,omitempty"`
		ExpectedOptions any   `json:"expectedOptions,omitempty" doc:"Existing select options to match before saving changes."`
		Required        *bool `json:"required,omitempty" doc:"Toggle whether this field requires a value."`
		Unique          *bool `json:"unique,omitempty" doc:"Toggle whether non-empty values must be unique."`
		DefaultValue    any   `json:"defaultValue,omitempty" doc:"New default value for this field."`
		ClearDefault    bool  `json:"clearDefault,omitempty" doc:"Remove any existing default value."`
		PersonalData    *bool `json:"personalData,omitempty" doc:"Mark the field as personal data, or take the mark off (owners and admins)."`
		NotPersonal     *bool `json:"notPersonal,omitempty" doc:"Mark a computed field that reads personal data as not personal data on purpose (owners and admins)."`
		// PersonalHandling is what people without the permission get of a personal field.
		PersonalHandling *string `json:"personalHandling,omitempty" enum:"hidden,masked,pseudonym" doc:"What members who may not see a personal field get instead: hidden (default), masked (that a value exists, nothing of it) or pseudonym (a stable code per value). Text, e-mail, phone and URL fields only. Choosing more than hidden needs an owner or admin."`
	}
}

func (s *Service) updateField(ctx context.Context, input *updateFieldInput, actor auth.Actor) (*fieldOutput, error) {
	body := input.Body
	changes := FieldChanges{
		Name:         body.Name,
		Description:  body.Description,
		Required:     body.Required,
		Unique:       body.Unique,
		ClearDefault: body.ClearDefault,
		PersonalData: body.PersonalData, NotPersonal: body.NotPersonal, PersonalHandling: body.PersonalHandling,
	}
	if body.Type != nil {
		id := fieldtypes.ID(*body.Type)
		changes.Type = &id
	}
	if body.Options != nil {
		changes.Options = rawOptions(body.Options)
	}
	if body.ExpectedOptions != nil {
		changes.ExpectedOptions = rawOptions(body.ExpectedOptions)
	}
	if body.DefaultValue != nil {
		changes.DefaultValue = rawOptions(body.DefaultValue)
	}
	field, err := s.UpdateField(ctx, actor, input.FieldID, changes)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &fieldOutput{Body: field}, nil
}

type duplicateFieldInput struct {
	FieldID uuid.UUID `path:"fieldId"`
	Body    struct {
		Name       string `json:"name,omitempty" maxLength:"120" doc:"Optional name for the duplicated field."`
		CopyValues *bool  `json:"copyValues,omitempty" doc:"Whether to copy existing row values (defaults to true)."`
	}
}

func (s *Service) duplicateField(ctx context.Context, input *duplicateFieldInput, actor auth.Actor) (*fieldOutput, error) {
	copyValues := true
	if input.Body.CopyValues != nil {
		copyValues = *input.Body.CopyValues
	}
	field, err := s.DuplicateField(ctx, actor, input.FieldID, input.Body.Name, copyValues)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &fieldOutput{Body: field}, nil
}

type previewFieldConversionInput struct {
	FieldID uuid.UUID `path:"fieldId"`
	Body    struct {
		Type    string `json:"type" minLength:"1"`
		Options any    `json:"options,omitempty" doc:"The options of the new type. A select without options takes the field's values. From text, readAs {dateOrder: dmy|mdy, decimalSeparator} reads numbers and dates as the import does."`
	}
}

type fieldConversionOutput struct {
	Body api.FieldConversionPreview
}

func (s *Service) previewFieldConversion(ctx context.Context, input *previewFieldConversionInput, actor auth.Actor) (*fieldConversionOutput, error) {
	preview, err := s.PreviewFieldConversion(ctx, actor, input.FieldID, fieldtypes.ID(input.Body.Type), rawOptions(input.Body.Options))
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &fieldConversionOutput{Body: preview}, nil
}

type confirmFieldConversionInput struct {
	FieldID uuid.UUID `path:"fieldId"`
	Body    struct {
		Type    string `json:"type" minLength:"1"`
		Options any    `json:"options,omitempty"`
		Token   string `json:"token" minLength:"64" maxLength:"64"`
	}
}

func (s *Service) confirmFieldConversion(ctx context.Context, input *confirmFieldConversionInput, actor auth.Actor) (*fieldOutput, error) {
	body := input.Body
	field, err := s.ConfirmFieldConversion(ctx, actor, input.FieldID, fieldtypes.ID(body.Type), rawOptions(body.Options), body.Token)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &fieldOutput{Body: field}, nil
}

type addSelectOptionInput struct {
	FieldID uuid.UUID `path:"fieldId"`
	Body    struct {
		Name  string `json:"name" minLength:"1" maxLength:"100" doc:"Name of the new option."`
		Color string `json:"color,omitempty" doc:"Colour of the new option as #rrggbb; empty for no colour."`
	}
}

func (s *Service) addSelectOption(ctx context.Context, input *addSelectOptionInput, actor auth.Actor) (*fieldOutput, error) {
	field, err := s.AddSelectOption(ctx, actor, input.FieldID, input.Body.Name, input.Body.Color)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &fieldOutput{Body: field}, nil
}

type mergeSelectOptionsInput struct {
	FieldID uuid.UUID `path:"fieldId"`
	Body    struct {
		SourceOptionIDs []string `json:"sourceOptionIds" minItems:"1" doc:"Option ids to merge away."`
		TargetOptionID  string   `json:"targetOptionId" minLength:"1" doc:"Option id that absorbs the merged options."`
		ExpectedOptions any      `json:"expectedOptions,omitempty" doc:"Existing select options to match before merging."`
	}
}

func (s *Service) mergeSelectOptions(ctx context.Context, input *mergeSelectOptionsInput, actor auth.Actor) (*fieldOutput, error) {
	field, err := s.MergeSelectOptions(ctx, actor, input.FieldID, input.Body.SourceOptionIDs, input.Body.TargetOptionID, rawOptions(input.Body.ExpectedOptions))
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &fieldOutput{Body: field}, nil
}

type reorderFieldsInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    orderBody
}

type fieldsOutput struct {
	Body []api.Field
}

func (s *Service) reorderFields(ctx context.Context, input *reorderFieldsInput, actor auth.Actor) (*fieldsOutput, error) {
	fields, err := s.ReorderFields(ctx, actor, input.TableID, input.Body.IDs)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &fieldsOutput{Body: fields}, nil
}

func (s *Service) trashField(ctx context.Context, input *fieldInput, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.TrashField(ctx, actor, input.FieldID); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

// ------------------------------------------------------------ dependencies

type impactOutput struct {
	Body api.Impact
}

func (s *Service) fieldImpact(ctx context.Context, input *fieldInput, actor auth.Actor) (*impactOutput, error) {
	impact, err := s.FieldImpact(ctx, actor, input.FieldID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &impactOutput{Body: impact}, nil
}

func (s *Service) tableImpact(ctx context.Context, input *tableInput, actor auth.Actor) (*impactOutput, error) {
	impact, err := s.TableImpact(ctx, actor, input.TableID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &impactOutput{Body: impact}, nil
}

func (s *Service) listFields(ctx context.Context, input *tableInput, actor auth.Actor) (*fieldsOutput, error) {
	table, err := s.Get(ctx, actor, input.TableID, authz.ActionRead)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &fieldsOutput{Body: s.fieldsToAPIFor(table.Access, table.ListedFields())}, nil
}

type getFieldInput struct {
	FieldID uuid.UUID `path:"fieldId"`
}

func (s *Service) getField(ctx context.Context, input *getFieldInput, actor auth.Actor) (*fieldOutput, error) {
	field, err := s.GetField(ctx, actor, input.FieldID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &fieldOutput{Body: field}, nil
}

type fieldConversionProgressInput struct {
	FieldID uuid.UUID `path:"fieldId"`
}

type fieldConversionProgressOutput struct {
	Body api.FieldConversionProgress
}

func (s *Service) getFieldConversion(ctx context.Context, input *fieldConversionProgressInput, actor auth.Actor) (*fieldConversionProgressOutput, error) {
	progress, err := s.GetFieldConversion(ctx, actor, input.FieldID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &fieldConversionProgressOutput{Body: progress}, nil
}

func (s *Service) cancelFieldConversion(ctx context.Context, input *fieldConversionProgressInput, actor auth.Actor) (*fieldConversionProgressOutput, error) {
	progress, err := s.CancelFieldConversion(ctx, actor, input.FieldID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &fieldConversionProgressOutput{Body: progress}, nil
}

// ---------------------------------------------------------------- schema changes

type schemaFieldChange struct {
	FieldID     uuid.UUID `json:"fieldId" doc:"The field to change."`
	Name        *string   `json:"name,omitempty" maxLength:"120" doc:"New name of the field."`
	Description *string   `json:"description,omitempty" maxLength:"2000" doc:"New description, or empty to remove it."`
	// Options replace the options of the field.
	Options      any   `json:"options,omitempty"`
	Required     *bool `json:"required,omitempty" doc:"Toggle whether this field requires a value."`
	Unique       *bool `json:"unique,omitempty" doc:"Toggle whether non-empty values must be unique."`
	DefaultValue any   `json:"defaultValue,omitempty" doc:"New default value for this field."`
	ClearDefault bool  `json:"clearDefault,omitempty" doc:"Remove any existing default value."`
}

type schemaNewField struct {
	Name string `json:"name" maxLength:"120" doc:"Name of the field."`
	Type string `json:"type" doc:"A field type, as when adding one field."`
	// Options depend on the type, for example the choices of a select field.
	Options      any    `json:"options,omitempty"`
	Description  string `json:"description,omitempty" maxLength:"2000" doc:"A short hint shown in the header."`
	Required     bool   `json:"required,omitempty" doc:"Whether records must provide a value for this field."`
	Unique       bool   `json:"unique,omitempty" doc:"Whether non-empty values must be unique across the table."`
	DefaultValue any    `json:"defaultValue,omitempty" doc:"Default value applied when creating a record without setting this field."`
	PersonalData bool   `json:"personalData,omitempty" doc:"Mark the field as personal data."`
}

type changeSchemaInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    struct {
		Name    *string             `json:"name,omitempty" maxLength:"120" doc:"New name of the table."`
		Changes []schemaFieldChange `json:"changes,omitempty" maxItems:"500" doc:"Fields to change, each at most once. A field's type is not changed here."`
		Adds    []schemaNewField    `json:"adds,omitempty" maxItems:"500" doc:"Fields to add at the end of the table, after the changes."`
	}
}

type changeSchemaOutput struct {
	Body struct {
		Table   api.Table   `json:"table"`
		Changed []api.Field `json:"changed" doc:"The changed fields, in the order of the request."`
		Added   []api.Field `json:"added" doc:"The new fields, in the order of the request."`
	}
}

func (s *Service) changeSchema(ctx context.Context, input *changeSchemaInput, actor auth.Actor) (*changeSchemaOutput, error) {
	body := input.Body
	change := SchemaChange{Rename: body.Name}
	for _, c := range body.Changes {
		change.Changes = append(change.Changes, FieldUpdate{FieldID: c.FieldID, FieldChanges: FieldChanges{
			Name: c.Name, Description: c.Description, Options: rawOptions(c.Options),
			Required: c.Required, Unique: c.Unique, DefaultValue: rawOptions(c.DefaultValue), ClearDefault: c.ClearDefault,
		}})
	}
	for _, a := range body.Adds {
		change.Adds = append(change.Adds, NewField{
			Name: a.Name, Type: fieldtypes.ID(a.Type), Options: rawOptions(a.Options),
			Description: a.Description, Required: a.Required, Unique: a.Unique,
			DefaultValue: rawOptions(a.DefaultValue), PersonalData: a.PersonalData,
		})
	}
	res, err := s.ChangeSchema(ctx, actor, input.TableID, change)
	if err != nil {
		return nil, httpx.Err(schemaStepRefusal(err))
	}
	out := &changeSchemaOutput{}
	out.Body.Table, out.Body.Changed, out.Body.Added = res.Table, res.Changed, res.Added
	if out.Body.Changed == nil {
		out.Body.Changed = []api.Field{}
	}
	if out.Body.Added == nil {
		out.Body.Added = []api.Field{}
	}
	return out, nil
}

// schemaStepRefusal names the part of the request a refusal is about.
func schemaStepRefusal(err error) error {
	var step *SchemaStepError
	if !errors.As(err, &step) {
		return err
	}
	where := "name: "
	switch step.Part {
	case SchemaPartChange:
		where = fmt.Sprintf("changes[%d]: ", step.Index)
	case SchemaPartAdd:
		where = fmt.Sprintf("adds[%d]: ", step.Index)
	}
	var (
		invalid  *kernel.InvalidError
		conflict *kernel.ConflictError
	)
	switch {
	case errors.As(err, &invalid):
		return kernel.Invalid(where + invalid.Reason)
	case errors.As(err, &conflict):
		return kernel.Conflict(where + conflict.Reason)
	}
	return err
}
