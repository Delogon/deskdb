package transfer

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
)

// The steps of Import, in the order it runs them.

// planShape is what validatePlan learns from an import plan.
type planShape struct {
	needsSchemaChange bool
	activeCount       int // columns that are mapped or created
}

// validatePlan checks the plan's columns against the source before anything
// is locked: each source column and each target field at most once, and at
// least one column that is imported.
func validatePlan(plan api.ImportPlan, src ParsedSource) (planShape, error) {
	var shape planShape
	seenCols := make(map[int]bool, len(plan.Columns))
	seenTargets := make(map[uuid.UUID]bool, len(plan.Columns))
	for _, cm := range plan.Columns {
		if cm.Index < 0 || cm.Index >= len(src.Headers) {
			return shape, kernel.Invalid("A column mapping points outside the source columns.")
		}
		if seenCols[cm.Index] {
			return shape, kernel.Invalid("Each source column can only be mapped once.")
		}
		seenCols[cm.Index] = true
		switch cm.Action {
		case "skip":
		case "map":
			if cm.FieldID == nil {
				return shape, kernel.Invalid("Choose a target field for each mapped column.")
			}
			if seenTargets[*cm.FieldID] {
				return shape, kernel.Invalid("Two source columns cannot map to the same field.")
			}
			seenTargets[*cm.FieldID] = true
			shape.activeCount++
		case "create":
			shape.needsSchemaChange = true
			shape.activeCount++
		default:
			return shape, kernel.Invalid("Choose a column action: map, create, or skip.")
		}
	}
	if shape.activeCount == 0 {
		return shape, kernel.Invalid("Map or create at least one column to import.")
	}
	if plan.Hierarchy != nil {
		shape.needsSchemaChange = true // M7-D17: the parent field
	}
	return shape, nil
}

// lockImportTable loads the table under the lock the import needs and checks
// the actions beyond data.import: adding fields needs schema.edit, writing the
// rows still needs data.import, and replacing the table's records deletes them.
func (s *Service) lockImportTable(ctx context.Context, tx pgx.Tx, actor auth.Actor, tableID uuid.UUID, mode string, shape planShape) (tables.Table, error) {
	var (
		t   tables.Table
		err error
	)
	if shape.needsSchemaChange {
		t, err = s.tables.LockForSchemaChange(ctx, tx, actor, tableID)
	} else {
		t, err = s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionImport)
	}
	if err != nil {
		return t, err
	}
	extra := make([]authz.Action, 0, 2)
	if shape.needsSchemaChange {
		extra = append(extra, authz.ActionImport)
	}
	if mode == "replace" {
		extra = append(extra, authz.ActionRecordDelete)
	}
	for _, a := range extra {
		if err := authz.New(tx).CheckIn(ctx, actor.UserID, t.WorkspaceID, t.BaseID, a); err != nil {
			return t, err
		}
	}
	return t, nil
}

// resolveMappings turns the plan's columns into the fields the rows are
// written to, creating the fields of "create" columns. It returns the table
// as the field changes left it.
func (s *Service) resolveMappings(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table,
	plan api.ImportPlan, src ParsedSource, activeCount int,
) (tables.Table, []activeMapping, []api.Field, error) {
	mappings := make([]activeMapping, 0, activeCount)
	var createdFields []api.Field
	for _, cm := range plan.Columns {
		switch cm.Action {
		case "skip":
			continue
		case "map":
			field, ok := t.Field(*cm.FieldID)
			if !ok && t.Access.PersonalOnlyHidden(*cm.FieldID) {
				return t, nil, nil, authz.PersonalWriteForbidden(t.Access.PersonalTokenOnly(), "")
			}
			if !ok {
				return t, nil, nil, kernel.Invalid("A mapped field does not exist on this table.")
			}
			if !s.fieldWritable(t, field) {
				return t, nil, nil, kernel.Invalid(fmt.Sprintf("The field \"%s\" cannot be imported into.", field.Name))
			}
			mappings = append(mappings, activeMapping{colIndex: cm.Index, header: src.Headers[cm.Index], field: field})
		case "create":
			fieldName := strings.TrimSpace(cm.FieldName)
			if fieldName == "" {
				fieldName = src.Headers[cm.Index]
			}
			fieldType := fieldtypes.ID(strings.TrimSpace(cm.FieldType))
			if fieldType == "" {
				fieldType = fieldtypes.Text
			}
			typ, ok := s.tables.FieldType(fieldType)
			if !ok || typ.ReadOnly() || typ.Virtual() || fieldType == fieldtypes.Attachment {
				return t, nil, nil, kernel.Invalid(fmt.Sprintf("Cannot create field \"%s\" with type \"%s\".", fieldName, fieldType))
			}
			rawOpts, err := buildNewFieldOptions(fieldType, cm.FieldOptions, src.Rows, cm.Index)
			if err != nil {
				return t, nil, nil, err
			}
			var apiField api.Field
			t, apiField, err = s.tables.AddFieldInTx(ctx, tx, actor, t, tables.NewField{
				Name:         fieldName,
				Type:         fieldType,
				Options:      rawOpts,
				PersonalData: cm.PersonalData,
			})
			if err != nil {
				return t, nil, nil, err
			}
			createdFields = append(createdFields, apiField)
			newField, _ := t.Unrestricted().Field(apiField.ID)
			mappings = append(mappings, activeMapping{colIndex: cm.Index, header: src.Headers[cm.Index], field: newField})
		}
	}
	return t, mappings, createdFields, nil
}

// checkMatchField validates the upsert match field and reads the existing
// records by its value. Outside upsert mode there is nothing to match.
func (s *Service) checkMatchField(ctx context.Context, tx pgx.Tx, t tables.Table, plan api.ImportPlan,
	mappings []activeMapping,
) (tables.Field, map[string][]uuid.UUID, error) {
	if plan.Mode != "upsert" {
		return tables.Field{}, nil, nil
	}
	matchField, ok := t.Field(*plan.MatchField)
	if !ok {
		return matchField, nil, kernel.Invalid("The match field for upsert does not exist on this table.")
	}
	if matchField.Type == fieldtypes.Attachment || matchField.Type == fieldtypes.MultiSelect {
		return matchField, nil, kernel.Invalid("Choose a single-value field as the upsert match field.")
	}
	if !slices.ContainsFunc(mappings, func(m activeMapping) bool { return m.field.ID == matchField.ID }) {
		return matchField, nil, kernel.Invalid(fmt.Sprintf("Map a source column to \"%s\" to use it as the upsert match field.", matchField.Name))
	}
	existingByKey, err := s.records.LookupByFieldTx(ctx, tx, t, matchField)
	return matchField, existingByKey, err
}

// rowPrep is what prepareRows reads. It holds no connection, so the step runs
// in a unit test.
type rowPrep struct {
	t             tables.Table
	src           ParsedSource
	plan          api.ImportPlan
	mappings      []activeMapping
	matchField    tables.Field
	existingByKey map[string][]uuid.UUID
	members       []api.WorkspaceMember
	// fieldType and writable are the field type registry and the table's
	// field write check.
	fieldType func(fieldtypes.ID) (fieldtypes.Type, bool)
	writable  func(tables.Field) bool
}

// firstDataRow is the spreadsheet row number of the first data row.
func firstDataRow(src ParsedSource) int {
	if src.HasHeader {
		return 2
	}
	return 1
}

// prepareRows parses and validates every data row: cell conversion, the
// upsert match, required fields and duplicates in unique fields. It returns
// the rows to write, the first maxRowErrors errors, and how many rows are
// left out (empty or invalid).
func prepareRows(p rowPrep) (valid []preparedRow, rowErrors []api.ImportRowError, skipped int) {
	addRowErr := func(rowNum int, colName, msg string) {
		if len(rowErrors) < maxRowErrors {
			rowErrors = append(rowErrors, api.ImportRowError{Row: rowNum, Column: colName, Message: msg})
		}
	}
	valid = make([]preparedRow, 0, len(p.src.Rows))
	rowOffset := firstDataRow(p.src)

	// Track unique-field values within the import to surface row-level errors cleanly.
	var uniqueFields []tables.Field
	for _, f := range p.t.Fields {
		if f.Unique {
			uniqueFields = append(uniqueFields, f)
		}
	}
	seenUnique := make(map[uuid.UUID]map[string]int, len(uniqueFields))
	for _, uf := range uniqueFields {
		seenUnique[uf.ID] = make(map[string]int)
	}

	for i, rawRow := range p.src.Rows {
		if isEmptyRow(rawRow) {
			skipped++
			continue
		}
		lineNum := i + rowOffset
		rowValues := make(map[string]any, len(p.mappings))
		rowCanon := make(map[uuid.UUID]json.RawMessage, len(p.mappings))
		rowOK := true

		for _, m := range p.mappings {
			cell := ""
			if m.colIndex < len(rawRow) {
				cell = rawRow[m.colIndex]
			}
			val, canon, convErr := convertCell(p.fieldType, cell, m.field, p.src.Locale, p.members)
			if convErr != nil {
				addRowErr(lineNum, m.header, convErr.Error())
				rowOK = false
				continue
			}
			if !fieldtypes.IsNull(canon) {
				rowValues[m.field.ID.String()] = val
				rowCanon[m.field.ID] = canon
			}
			// An empty checkbox cell stays omitted so defaults apply on
			// create; an explicit empty on update is skipped.
		}

		var matchKey string
		isUpdate := false
		if p.plan.Mode == "upsert" && rowOK {
			matchKey = records.CanonicalMatchKey(p.matchField, rowCanon[p.matchField.ID])
			if matchKey != "" {
				if matches := p.existingByKey[matchKey]; len(matches) > 1 {
					addRowErr(lineNum, p.matchField.Name, "Multiple existing records match this key.")
					rowOK = false
				} else if len(matches) == 1 {
					isUpdate = true
				}
			}
		}

		// Verify required fields for records that will be created.
		if rowOK && !isUpdate {
			for _, f := range p.t.Fields {
				if !f.Required || !p.writable(f) {
					continue
				}
				if _, hasVal := rowValues[f.ID.String()]; hasVal {
					continue
				}
				if len(f.DefaultValue) > 0 && !fieldtypes.IsNull(f.DefaultValue) {
					continue
				}
				addRowErr(lineNum, f.Name, fmt.Sprintf("The field \"%s\" is required.", f.Name))
				rowOK = false
			}
		}

		// Detect duplicate values in unique columns within the file.
		if rowOK {
			for _, uf := range uniqueFields {
				key := records.CanonicalMatchKey(uf, rowCanon[uf.ID])
				if key == "" {
					continue
				}
				// In upsert mode, duplicates on the match field itself update the same record.
				if p.plan.Mode == "upsert" && uf.ID == p.matchField.ID {
					continue
				}
				if prevRow, dup := seenUnique[uf.ID][key]; dup {
					addRowErr(lineNum, uf.Name, fmt.Sprintf("Duplicate value for unique field \"%s\" (already seen on row %d).", uf.Name, prevRow))
					rowOK = false
					continue
				}
				seenUnique[uf.ID][key] = lineNum
			}
		}

		if !rowOK {
			skipped++
			continue
		}
		valid = append(valid, preparedRow{lineNum: lineNum, values: rowValues, matchKey: matchKey})
	}
	return valid, rowErrors, skipped
}

// writeRows writes the prepared rows in the import's mode, in batches within
// the one transaction. Replace trashes the table's records first and then
// appends.
func (s *Service) writeRows(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, mode string,
	rows []preparedRow, existingByKey map[string][]uuid.UUID,
) (created, updated, deleted int, err error) {
	switch mode {
	case "replace":
		if deleted, err = s.records.TrashAllTx(ctx, tx, actor, t); err != nil {
			return 0, 0, deleted, err
		}
		created, err = s.appendRows(ctx, tx, actor, t, rows)
	case "append":
		created, err = s.appendRows(ctx, tx, actor, t, rows)
	case "upsert":
		created, updated, err = s.upsertRows(ctx, tx, actor, t, rows, existingByKey)
	}
	return created, updated, deleted, err
}

func (s *Service) appendRows(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, rows []preparedRow) (int, error) {
	inputs := make([]api.RecordInput, len(rows))
	for i, r := range rows {
		inputs[i] = api.RecordInput{Values: r.values}
		if r.id != uuid.Nil {
			id := r.id
			inputs[i].ID = &id
		}
	}
	return s.createInBatches(ctx, tx, actor, t, inputs)
}

func (s *Service) upsertRows(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, rows []preparedRow,
	existingByKey map[string][]uuid.UUID,
) (created, updated int, err error) {
	var toCreate []api.RecordInput
	var toUpdate []api.RecordPatch
	for _, r := range rows {
		if r.matchKey != "" {
			if matches := existingByKey[r.matchKey]; len(matches) == 1 {
				toUpdate = append(toUpdate, api.RecordPatch{ID: matches[0], Values: r.values})
				continue
			}
		}
		newID := kernel.NewID()
		toCreate = append(toCreate, api.RecordInput{ID: &newID, Values: r.values})
		if r.matchKey != "" {
			existingByKey[r.matchKey] = []uuid.UUID{newID}
		}
	}
	if created, err = s.createInBatches(ctx, tx, actor, t, toCreate); err != nil {
		return created, 0, err
	}
	if len(toUpdate) > 0 {
		updated, err = inBatches(toUpdate, s.batchSize, func(b []api.RecordPatch) (int, error) {
			return s.records.UpdateTx(ctx, tx, actor, t, b)
		})
	}
	return created, updated, err
}

func (s *Service) createInBatches(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, inputs []api.RecordInput) (int, error) {
	return inBatches(inputs, s.batchSize, func(b []api.RecordInput) (int, error) {
		return s.records.CreateTx(ctx, tx, actor, t, b)
	})
}

// convertCell reads one source cell into the value to write and its
// canonical form, through the field type's codec.
func convertCell(fieldType func(fieldtypes.ID) (fieldtypes.Type, bool), raw string, field tables.Field, loc LocaleSettings, members []api.WorkspaceMember) (any, json.RawMessage, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, json.RawMessage(`null`), nil
	}
	typ, ok := fieldType(field.Type)
	if !ok {
		return nil, nil, kernel.Invalid("Unsupported field type.")
	}
	codec := cellCodecs[field.Type]
	parse := codec.parse
	if parse == nil {
		parse = parseTrimmedCell
	}
	goVal, rawJSON, err := parse(cellIn{raw: raw, trimmed: trimmed, field: field, loc: loc, members: members})
	if err != nil {
		return nil, nil, err
	}
	canonical, err := typ.ValidateValue(field.Options, rawJSON)
	if err != nil {
		return nil, nil, err
	}
	if codec.useCanonical {
		return canonical, canonical, nil
	}
	return goVal, canonical, nil
}

// parseTrimmedCell is the reading of a field type without a codec: the
// trimmed text.
func parseTrimmedCell(in cellIn) (any, json.RawMessage, error) {
	return in.trimmed, marshalCell(in.trimmed), nil
}

// inBatches calls fn for consecutive slices of at most size items and adds up
// what it returns. A size below 1 passes everything in one call.
func inBatches[T any](items []T, size int, fn func([]T) (int, error)) (int, error) {
	if size < 1 || len(items) <= size {
		if len(items) == 0 {
			return 0, nil
		}
		return fn(items)
	}
	total := 0
	for start := 0; start < len(items); start += size {
		n, err := fn(items[start:min(start+size, len(items))])
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

func buildNewFieldOptions(fieldType fieldtypes.ID, provided map[string]any, rows [][]string, colIndex int) (json.RawMessage, error) {
	if fieldType == fieldtypes.SingleSelect || fieldType == fieldtypes.MultiSelect {
		hasOptions := false
		if provided != nil {
			if raw, ok := provided["options"]; ok && raw != nil {
				hasOptions = true
			}
		}
		if !hasOptions {
			seen := make(map[string]bool)
			opts := make([]map[string]any, 0)
			for _, row := range rows {
				if colIndex >= len(row) {
					continue
				}
				rawCell := strings.TrimSpace(row[colIndex])
				if rawCell == "" {
					continue
				}
				parts := []string{rawCell}
				if fieldType == fieldtypes.MultiSelect {
					parts = splitCSVTokens(rawCell)
				}
				for _, part := range parts {
					name := strings.TrimSpace(part)
					if name == "" {
						continue
					}
					key := strings.ToLower(name)
					if !seen[key] {
						seen[key] = true
						opts = append(opts, map[string]any{
							"name":  name,
							"color": selectPalette[len(opts)%len(selectPalette)],
						})
					}
				}
			}
			return json.Marshal(map[string]any{"options": opts})
		}
	}
	if len(provided) == 0 {
		return nil, nil
	}
	return json.Marshal(provided)
}
