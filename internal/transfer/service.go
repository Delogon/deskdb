package transfer

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/xuri/excelize/v2"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/views"
	"github.com/Delogon/deskdb/internal/workspaces"
)

const (
	maxRowErrors  = 100
	maxExportRows = 100000
	exportPage    = 500
)

var errImportAborted = errors.New("import aborted due to validation errors")

// Service handles CSV, XLSX, and JSON import and export for tables and views.
type Service struct {
	pool       *pgxpool.Pool
	tables     *tables.Service
	records    *records.Service
	views      *views.Service
	workspaces *workspaces.Service

	// batchSize is how many rows an import hands to the record service in one
	// call (Limits.ImportBatchSize). The calls share the import's one
	// transaction, so batching bounds the size of a statement, not the
	// all-or-nothing behaviour. 0 means all rows in one call.
	batchSize int
}

// SetImportBatchSize sets how many rows an import writes per call, within
// its single transaction (docs/PROFILES.md, "Import batch size").
func (s *Service) SetImportBatchSize(n int) { s.batchSize = max(n, 0) }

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

// New creates the import/export service.
func New(pool *pgxpool.Pool, tablesSvc *tables.Service, recordsSvc *records.Service,
	viewsSvc *views.Service, workspacesSvc *workspaces.Service,
) *Service {
	return &Service{
		pool:       pool,
		tables:     tablesSvc,
		records:    recordsSvc,
		views:      viewsSvc,
		workspaces: workspacesSvc,
	}
}

func (s *Service) fieldWritable(t tables.Table, f tables.Field) bool {
	if f.Type == fieldtypes.Attachment || !t.Access.FieldWritable(f.ID) {
		return false
	}
	typ, ok := s.tables.FieldType(f.Type)
	// A link keeps its records in its own table, so a spreadsheet cell cannot
	// carry one; its values are written through the record API.
	return ok && !typ.ReadOnly() && !typ.Virtual()
}

// Preview parses a CSV/XLSX file or pasted spreadsheet text and returns
// detected locale settings, inferred field types, suggested mappings, and
// sample rows without modifying the database.
func (s *Service) Preview(ctx context.Context, actor auth.Actor, tableID uuid.UUID,
	data []byte, opts ParseOptions,
) (api.ImportPreview, error) {
	var t tables.Table
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var loadErr error
		t, loadErr = s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionImport)
		return loadErr
	})
	if err != nil {
		return api.ImportPreview{}, err
	}

	src, err := parseSource(data, opts)
	if err != nil {
		return api.ImportPreview{}, err
	}

	cols := buildPreviewColumns(src, t, func(f tables.Field) bool { return s.fieldWritable(t, f) })
	sampleCount := min(len(src.Rows), 10)
	sampleRows := make([][]string, sampleCount)
	for i := range sampleCount {
		row := make([]string, len(src.Headers))
		copy(row, src.Rows[i])
		sampleRows[i] = row
	}

	return api.ImportPreview{
		Format:           src.Format,
		Sheets:           src.Sheets,
		ActiveSheet:      src.ActiveSheet,
		Delimiter:        src.Delimiter,
		Locale:           src.Locale.Locale,
		DecimalSeparator: src.Locale.DecimalSeparator,
		DateOrder:        src.Locale.DateOrder,
		HasHeader:        src.HasHeader,
		TotalRows:        len(src.Rows),
		Columns:          cols,
		SampleRows:       sampleRows,
	}, nil
}

type activeMapping struct {
	colIndex int
	header   string
	field    tables.Field
}

type preparedRow struct {
	lineNum  int
	values   map[string]any
	matchKey string
}

// Import applies an ImportPlan (append, replace, or upsert) inside a single
// transaction. When plan.SkipInvalid is false and any row fails validation,
// the transaction is rolled back and Applied is false with detailed Errors.
func (s *Service) Import(ctx context.Context, actor auth.Actor, tableID uuid.UUID,
	data []byte, opts ParseOptions, plan api.ImportPlan,
) (api.ImportResult, error) {
	switch plan.Mode {
	case "append", "replace", "upsert":
	default:
		return api.ImportResult{}, kernel.Invalid("Choose an import mode: append, replace, or upsert.")
	}
	if plan.Mode == "upsert" && plan.MatchField == nil {
		return api.ImportResult{}, kernel.Invalid("Choose a match field for upsert mode.")
	}

	hasHeader := plan.HasHeader
	opts.HasHeader = &hasHeader
	if plan.Delimiter != "" {
		opts.Delimiter = plan.Delimiter
	}
	if plan.Locale != "" {
		opts.Locale = plan.Locale
	}
	if plan.DateOrder != "" {
		opts.DateOrder = plan.DateOrder
	}
	if plan.Sheet != "" {
		opts.Sheet = plan.Sheet
	}

	src, err := parseSource(data, opts)
	if err != nil {
		return api.ImportResult{}, err
	}

	if len(plan.Columns) == 0 {
		return api.ImportResult{}, kernel.Invalid("Map at least one column to import.")
	}

	needsSchemaChange := false
	seenCols := make(map[int]bool, len(plan.Columns))
	seenTargets := make(map[uuid.UUID]bool, len(plan.Columns))
	activeCount := 0
	for _, cm := range plan.Columns {
		if cm.Index < 0 || cm.Index >= len(src.Headers) {
			return api.ImportResult{}, kernel.Invalid("A column mapping points outside the source columns.")
		}
		if seenCols[cm.Index] {
			return api.ImportResult{}, kernel.Invalid("Each source column can only be mapped once.")
		}
		seenCols[cm.Index] = true
		switch cm.Action {
		case "skip":
		case "map":
			if cm.FieldID == nil {
				return api.ImportResult{}, kernel.Invalid("Choose a target field for each mapped column.")
			}
			if seenTargets[*cm.FieldID] {
				return api.ImportResult{}, kernel.Invalid("Two source columns cannot map to the same field.")
			}
			seenTargets[*cm.FieldID] = true
			activeCount++
		case "create":
			needsSchemaChange = true
			activeCount++
		default:
			return api.ImportResult{}, kernel.Invalid("Choose a column action: map, create, or skip.")
		}
	}
	if activeCount == 0 {
		return api.ImportResult{}, kernel.Invalid("Map or create at least one column to import.")
	}

	var result api.ImportResult
	// Every record this import writes says so in its history, and the whole
	// import is one change (M6-A02).
	ctx = history.WithSource(ctx, history.SourceImport)
	ctx, change := history.EnsureChange(ctx, history.KindImport, tableID)
	if err := s.records.Safeguard(ctx, actor, tableID, authz.ActionImport, len(src.Rows)); err != nil {
		return api.ImportResult{}, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			t       tables.Table
			loadErr error
		)
		if needsSchemaChange {
			t, loadErr = s.tables.LockForSchemaChange(ctx, tx, actor, tableID)
		} else {
			t, loadErr = s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionImport)
		}
		if loadErr != nil {
			return loadErr
		}
		// Adding fields needs schema.edit, writing the rows still needs
		// data.import, and replacing the table's records deletes them.
		extra := make([]authz.Action, 0, 2)
		if needsSchemaChange {
			extra = append(extra, authz.ActionImport)
		}
		if plan.Mode == "replace" {
			extra = append(extra, authz.ActionRecordDelete)
		}
		for _, a := range extra {
			if err := authz.New(tx).CheckIn(ctx, actor.UserID, t.WorkspaceID, t.BaseID, a); err != nil {
				return err
			}
		}

		members, err := s.workspaces.MembersOf(ctx, t.WorkspaceID)
		if err != nil {
			return err
		}

		mappings := make([]activeMapping, 0, activeCount)
		var createdFields []api.Field
		for _, cm := range plan.Columns {
			switch cm.Action {
			case "skip":
				continue
			case "map":
				field, ok := t.Field(*cm.FieldID)
				if !ok && t.Access.PersonalOnlyHidden(*cm.FieldID) {
					return authz.PersonalWriteForbidden(t.Access.PersonalTokenOnly(), "")
				}
				if !ok {
					return kernel.Invalid("A mapped field does not exist on this table.")
				}
				if !s.fieldWritable(t, field) {
					return kernel.Invalid(fmt.Sprintf("The field \"%s\" cannot be imported into.", field.Name))
				}
				mappings = append(mappings, activeMapping{
					colIndex: cm.Index,
					header:   src.Headers[cm.Index],
					field:    field,
				})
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
					return kernel.Invalid(fmt.Sprintf("Cannot create field \"%s\" with type \"%s\".", fieldName, fieldType))
				}
				rawOpts, err := buildNewFieldOptions(fieldType, cm.FieldOptions, src.Rows, cm.Index)
				if err != nil {
					return err
				}
				var apiField api.Field
				t, apiField, err = s.tables.AddFieldInTx(ctx, tx, actor, t, tables.NewField{
					Name:         fieldName,
					Type:         fieldType,
					Options:      rawOpts,
					PersonalData: cm.PersonalData,
				})
				if err != nil {
					return err
				}
				createdFields = append(createdFields, apiField)
				newField, _ := t.Unrestricted().Field(apiField.ID)
				mappings = append(mappings, activeMapping{
					colIndex: cm.Index,
					header:   src.Headers[cm.Index],
					field:    newField,
				})
			}
		}

		var matchField tables.Field
		if plan.Mode == "upsert" {
			var ok bool
			matchField, ok = t.Field(*plan.MatchField)
			if !ok {
				return kernel.Invalid("The match field for upsert does not exist on this table.")
			}
			if matchField.Type == fieldtypes.Attachment || matchField.Type == fieldtypes.MultiSelect {
				return kernel.Invalid("Choose a single-value field as the upsert match field.")
			}
			mapped := false
			for _, m := range mappings {
				if m.field.ID == matchField.ID {
					mapped = true
					break
				}
			}
			if !mapped {
				return kernel.Invalid(fmt.Sprintf("Map a source column to \"%s\" to use it as the upsert match field.", matchField.Name))
			}
		}

		var existingByKey map[string][]uuid.UUID
		if plan.Mode == "upsert" {
			existingByKey, err = s.records.LookupByFieldTx(ctx, tx, t, matchField)
			if err != nil {
				return err
			}
		}

		// Parse and validate every data row before mutating records.
		var rowErrors []api.ImportRowError
		addRowErr := func(rowNum int, colName, msg string) {
			if len(rowErrors) < maxRowErrors {
				rowErrors = append(rowErrors, api.ImportRowError{Row: rowNum, Column: colName, Message: msg})
			}
		}

		validRows := make([]preparedRow, 0, len(src.Rows))
		skipped := 0
		rowOffset := 1
		if src.HasHeader {
			rowOffset = 2
		}

		// Track unique-field values within the import to surface row-level errors cleanly.
		uniqueFields := make([]tables.Field, 0)
		for _, f := range t.Fields {
			if f.Unique {
				uniqueFields = append(uniqueFields, f)
			}
		}
		seenUnique := make(map[uuid.UUID]map[string]int, len(uniqueFields))
		for _, uf := range uniqueFields {
			seenUnique[uf.ID] = make(map[string]int)
		}

		for i, rawRow := range src.Rows {
			if isEmptyRow(rawRow) {
				skipped++
				continue
			}
			lineNum := i + rowOffset
			rowValues := make(map[string]any, len(mappings))
			rowCanon := make(map[uuid.UUID]json.RawMessage, len(mappings))
			rowOK := true

			for _, m := range mappings {
				cell := ""
				if m.colIndex < len(rawRow) {
					cell = rawRow[m.colIndex]
				}
				val, canon, convErr := s.convertCell(cell, m.field, src.Locale, members)
				if convErr != nil {
					addRowErr(lineNum, m.header, convErr.Error())
					rowOK = false
					continue
				}
				if !fieldtypes.IsNull(canon) {
					rowValues[m.field.ID.String()] = val
					rowCanon[m.field.ID] = canon
				} else if strings.TrimSpace(cell) == "" && m.field.Type == fieldtypes.Checkbox {
					// Keep omitted so defaults apply on create; explicit empty on update is skipped.
					continue
				}
			}

			var matchKey string
			isUpdate := false
			if plan.Mode == "upsert" && rowOK {
				matchKey = records.CanonicalMatchKey(matchField, rowCanon[matchField.ID])
				if matchKey != "" {
					if matches := existingByKey[matchKey]; len(matches) > 1 {
						addRowErr(lineNum, matchField.Name, "Multiple existing records match this key.")
						rowOK = false
					} else if len(matches) == 1 {
						isUpdate = true
					}
				}
			}

			// Verify required fields for records that will be created.
			if rowOK && !isUpdate {
				for _, f := range t.Fields {
					if !f.Required || !s.fieldWritable(t, f) {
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
					if plan.Mode == "upsert" && uf.ID == matchField.ID {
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
			validRows = append(validRows, preparedRow{
				lineNum:  lineNum,
				values:   rowValues,
				matchKey: matchKey,
			})
		}

		if len(rowErrors) > 0 && !plan.SkipInvalid {
			result = api.ImportResult{
				Applied: false,
				Skipped: len(src.Rows),
				Errors:  rowErrors,
			}
			return errImportAborted
		}

		var deletedCount, createdCount, updatedCount int
		switch plan.Mode {
		case "replace":
			deletedCount, err = s.records.TrashAllTx(ctx, tx, actor, t)
			if err != nil {
				return err
			}
			inputs := make([]api.RecordInput, len(validRows))
			for i, r := range validRows {
				inputs[i] = api.RecordInput{Values: r.values}
			}
			createdCount, err = inBatches(inputs, s.batchSize, func(b []api.RecordInput) (int, error) {
				return s.records.CreateTx(ctx, tx, actor, t, b)
			})
			if err != nil {
				return err
			}
		case "append":
			inputs := make([]api.RecordInput, len(validRows))
			for i, r := range validRows {
				inputs[i] = api.RecordInput{Values: r.values}
			}
			createdCount, err = inBatches(inputs, s.batchSize, func(b []api.RecordInput) (int, error) {
				return s.records.CreateTx(ctx, tx, actor, t, b)
			})
			if err != nil {
				return err
			}
		case "upsert":
			var toCreate []api.RecordInput
			var toUpdate []api.RecordPatch
			for _, r := range validRows {
				if r.matchKey != "" {
					if matches := existingByKey[r.matchKey]; len(matches) == 1 {
						toUpdate = append(toUpdate, api.RecordPatch{
							ID:     matches[0],
							Values: r.values,
						})
						continue
					}
				}
				newID := kernel.NewID()
				toCreate = append(toCreate, api.RecordInput{
					ID:     &newID,
					Values: r.values,
				})
				if r.matchKey != "" {
					existingByKey[r.matchKey] = []uuid.UUID{newID}
				}
			}
			if len(toCreate) > 0 {
				createdCount, err = inBatches(toCreate, s.batchSize, func(b []api.RecordInput) (int, error) {
					return s.records.CreateTx(ctx, tx, actor, t, b)
				})
				if err != nil {
					return err
				}
			}
			if len(toUpdate) > 0 {
				updatedCount, err = inBatches(toUpdate, s.batchSize, func(b []api.RecordPatch) (int, error) {
					return s.records.UpdateTx(ctx, tx, actor, t, b)
				})
				if err != nil {
					return err
				}
			}
		}

		if err := audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: audit.RecordsImport,
			ObjectType: "table", ObjectID: t.ID.String(),
			Details: map[string]any{
				"table": t.Name, "mode": plan.Mode, "file": opts.Filename,
				"created": createdCount, "updated": updatedCount, "deleted": deletedCount,
				"skipped": skipped, "createdFields": len(createdFields),
			},
		}); err != nil {
			return err
		}
		result = api.ImportResult{
			Applied:       true,
			Created:       createdCount,
			Updated:       updatedCount,
			Deleted:       deletedCount,
			Skipped:       skipped,
			CreatedFields: createdFields,
			Errors:        rowErrors,
		}
		return nil
	})
	if errors.Is(err, errImportAborted) {
		return result, nil
	}
	if err != nil {
		return api.ImportResult{}, err
	}
	if change.Written() {
		result.ChangeID = &change.ID
	}
	return result, nil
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

func (s *Service) convertCell(raw string, field tables.Field, loc LocaleSettings, members []api.WorkspaceMember) (any, json.RawMessage, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, json.RawMessage(`null`), nil
	}
	typ, ok := s.tables.FieldType(field.Type)
	if !ok {
		return nil, nil, kernel.Invalid("Unsupported field type.")
	}

	var goVal any
	var rawJSON json.RawMessage
	switch field.Type {
	case fieldtypes.Number:
		parsed, err := parseLocaleNumber(trimmed, loc)
		if err != nil {
			return nil, nil, kernel.Invalid("Invalid number \"" + trimmed + "\".")
		}
		// Keep exact decimal representation without touching float64.
		rawJSON = json.RawMessage(parsed.Canonical)
		goVal = rawJSON
	case fieldtypes.Rating:
		parsed, err := parseLocaleNumber(trimmed, loc)
		if err != nil || !parsed.IsInteger {
			return nil, nil, kernel.Invalid("Enter a whole rating number.")
		}
		n, err := strconv.ParseInt(parsed.Canonical, 10, 64)
		if err != nil {
			return nil, nil, kernel.Invalid("Enter a valid rating number.")
		}
		goVal = n
		rawJSON, _ = json.Marshal(n)
	case fieldtypes.Checkbox:
		b, err := parseBoolean(trimmed, false)
		if err != nil {
			return nil, nil, kernel.Invalid("Invalid checkbox value \"" + trimmed + "\".")
		}
		goVal = b
		rawJSON, _ = json.Marshal(b)
	case fieldtypes.Date:
		iso, err := parseLocaleDate(trimmed, loc)
		if err != nil {
			return nil, nil, kernel.Invalid("Invalid date \"" + trimmed + "\".")
		}
		goVal = iso
		rawJSON, _ = json.Marshal(iso)
	case fieldtypes.DateTime:
		iso, _, err := parseLocaleDateTime(trimmed, loc)
		if err != nil {
			return nil, nil, kernel.Invalid("Invalid date and time \"" + trimmed + "\".")
		}
		goVal = iso
		rawJSON, _ = json.Marshal(iso)
	case fieldtypes.SingleSelect:
		id, ok := resolveSelectOption(field.Options, trimmed)
		if !ok {
			return nil, nil, kernel.Invalid("Unknown option \"" + trimmed + "\".")
		}
		goVal = id
		rawJSON, _ = json.Marshal(id)
	case fieldtypes.MultiSelect:
		tokens := splitCSVTokens(trimmed)
		ids := make([]string, 0, len(tokens))
		seen := make(map[string]bool, len(tokens))
		for _, tok := range tokens {
			tok = strings.TrimSpace(tok)
			if tok == "" {
				continue
			}
			id, ok := resolveSelectOption(field.Options, tok)
			if !ok {
				return nil, nil, kernel.Invalid("Unknown option \"" + tok + "\".")
			}
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		goVal = ids
		rawJSON, _ = json.Marshal(ids)
	case fieldtypes.Collaborator:
		uid, err := resolveMember(members, trimmed)
		if err != nil {
			return nil, nil, err
		}
		goVal = uid.String()
		rawJSON, _ = json.Marshal(uid.String())
	case fieldtypes.Text, fieldtypes.LongText:
		goVal = raw
		rawJSON, _ = json.Marshal(raw)
	default:
		goVal = trimmed
		rawJSON, _ = json.Marshal(trimmed)
	}

	canonical, err := typ.ValidateValue(field.Options, rawJSON)
	if err != nil {
		return nil, nil, err
	}
	if field.Type == fieldtypes.Number {
		return canonical, canonical, nil
	}
	return goVal, canonical, nil
}

func resolveSelectOption(optionsRaw json.RawMessage, input string) (string, bool) {
	var parsed struct {
		Options []fieldtypes.SelectOption `json:"options"`
	}
	if err := json.Unmarshal(optionsRaw, &parsed); err != nil {
		return "", false
	}
	lower := strings.ToLower(strings.TrimSpace(input))
	for _, opt := range parsed.Options {
		if opt.ID == input || strings.ToLower(opt.Name) == lower {
			return opt.ID, true
		}
	}
	return "", false
}

func resolveMember(members []api.WorkspaceMember, input string) (uuid.UUID, error) {
	if id, err := uuid.Parse(input); err == nil {
		for _, m := range members {
			if m.ID == id {
				return m.ID, nil
			}
		}
		return uuid.Nil, kernel.Invalid("Collaborator \"" + input + "\" is not a member of this workspace.")
	}
	lower := strings.ToLower(strings.TrimSpace(input))
	for _, m := range members {
		if strings.ToLower(m.Email) == lower {
			return m.ID, nil
		}
	}
	var matched []uuid.UUID
	for _, m := range members {
		if strings.ToLower(strings.TrimSpace(m.Name)) == lower {
			matched = append(matched, m.ID)
		}
	}
	if len(matched) == 1 {
		return matched[0], nil
	}
	if len(matched) > 1 {
		return uuid.Nil, kernel.Invalid("Multiple workspace members match \"" + input + "\"; use their email address.")
	}
	return uuid.Nil, kernel.Invalid("Collaborator \"" + input + "\" was not found in this workspace.")
}

func splitCSVTokens(s string) []string {
	r := csv.NewReader(strings.NewReader(s))
	r.LazyQuotes = true
	r.FieldsPerRecord = -1
	rec, err := r.Read()
	if err != nil {
		return strings.Split(s, ",")
	}
	return rec
}

// ExportPayload is the rendered download produced by Export.
type ExportPayload struct {
	Filename    string
	ContentType string
	Data        []byte
}

// Export renders all records matching the requested view/query to CSV, XLSX,
// or JSON with exact numeric precision and English/European Excel locale support.
func (s *Service) Export(ctx context.Context, actor auth.Actor, tableID uuid.UUID, req api.ExportRequest) (ExportPayload, error) {
	switch req.Format {
	case "csv", "xlsx", "json":
	default:
		return ExportPayload{}, kernel.Invalid("Choose an export format: csv, xlsx, or json.")
	}

	var t tables.Table
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var loadErr error
		t, loadErr = s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionExport)
		return loadErr
	})
	if err != nil {
		return ExportPayload{}, err
	}
	// A field the member gets in a reduced form is exported in that form
	// (M6-A20).
	t = t.WithReduced()

	members, err := s.workspaces.MembersOf(ctx, t.WorkspaceID)
	if err != nil {
		return ExportPayload{}, err
	}

	filter := req.Filter
	sorts := req.Sorts
	search := req.Search
	var viewCfg *views.ExportConfig
	baseName := t.Name

	if req.ViewID != nil {
		cfg, err := s.views.GetExportConfig(ctx, actor, tableID, *req.ViewID)
		if err != nil {
			return ExportPayload{}, err
		}
		viewCfg = &cfg
		// A saved view may filter or sort by a field the member may not
		// see; the member gets the view without those parts.
		if filter == nil {
			filter = records.VisibleFilter(t, cfg.Filter)
		}
		if len(sorts) == 0 {
			sorts = records.VisibleSorts(t, cfg.Sorts)
		}
		if search == "" {
			search = cfg.Search
		}
		if cfg.Name != "" {
			baseName = t.Name + " - " + cfg.Name
		}
	}

	exportFields, err := resolveExportFields(t, req.FieldIDs, viewCfg)
	if err != nil {
		return ExportPayload{}, err
	}

	fieldIDs := make([]uuid.UUID, len(exportFields))
	searchIDs := make([]uuid.UUID, 0, len(exportFields))
	for i, f := range exportFields {
		fieldIDs[i] = f.ID
		if t.Access.Handling(f.ID) == "" {
			searchIDs = append(searchIDs, f.ID) // a reduced form cannot be searched
		}
	}

	// Stream all matching records across pages (respecting filter, sorts, search).
	var allRecords []api.Record
	cursor := ""
	for {
		page, err := s.records.Query(ctx, actor, tableID, records.Query{
			FieldIDs:       fieldIDs,
			Filter:         filter,
			Sorts:          sorts,
			Search:         search,
			SearchFieldIDs: searchIDs,
			Limit:          exportPage,
			Cursor:         cursor,
		})
		if err != nil {
			return ExportPayload{}, err
		}
		allRecords = append(allRecords, page.Records...)
		if page.NextCursor == "" || len(allRecords) >= maxExportRows {
			break
		}
		cursor = page.NextCursor
	}

	locale := req.Locale
	if locale == "" {
		locale = "en"
	}

	memberLabels := buildMemberLabels(members)
	safeName := sanitizeExportFilename(baseName)

	payload, err := renderExport(req, t, exportFields, allRecords, locale, memberLabels, safeName)
	if err != nil {
		return ExportPayload{}, err
	}
	// The export is recorded before the file is handed over.
	details := map[string]any{"table": t.Name, "format": req.Format, "records": len(allRecords), "fields": len(exportFields)}
	if req.ViewID != nil {
		details["viewId"] = req.ViewID.String()
	}
	personal := 0
	for _, f := range exportFields {
		if t.Access.IsPersonal(f.ID) {
			personal++
		}
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: audit.RecordsExport,
			ObjectType: "table", ObjectID: t.ID.String(), Details: details,
		}); err != nil {
			return err
		}
		// An export that holds personal fields is an event of its own (M6-A19).
		if personal == 0 {
			return nil
		}
		return audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: audit.PersonalExport,
			ObjectType: "table", ObjectID: t.ID.String(),
			Details: map[string]any{"kind": "export", "table": t.Name, "fields": personal},
		})
	})
	if err != nil {
		return ExportPayload{}, err
	}
	return payload, nil
}

// renderExport writes the records in the requested format.
func renderExport(req api.ExportRequest, t tables.Table, exportFields []tables.Field, allRecords []api.Record,
	locale string, memberLabels map[string]string, safeName string,
) (ExportPayload, error) {
	switch req.Format {
	case "csv":
		data, err := renderCSV(exportFields, allRecords, locale, req.Delimiter, req.BOM, memberLabels)
		if err != nil {
			return ExportPayload{}, err
		}
		return ExportPayload{
			Filename:    safeName + ".csv",
			ContentType: "text/csv; charset=utf-8",
			Data:        data,
		}, nil
	case "xlsx":
		data, err := renderXLSX(t.Name, exportFields, allRecords, locale, memberLabels)
		if err != nil {
			return ExportPayload{}, err
		}
		return ExportPayload{
			Filename:    safeName + ".xlsx",
			ContentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
			Data:        data,
		}, nil
	default: // json
		data, err := renderJSON(exportFields, allRecords, memberLabels)
		if err != nil {
			return ExportPayload{}, err
		}
		return ExportPayload{
			Filename:    safeName + ".json",
			ContentType: "application/json; charset=utf-8",
			Data:        data,
		}, nil
	}
}

func resolveExportFields(t tables.Table, requested []uuid.UUID, viewCfg *views.ExportConfig) ([]tables.Field, error) {
	if len(requested) > 0 {
		out := make([]tables.Field, 0, len(requested))
		seen := make(map[uuid.UUID]bool, len(requested))
		for _, id := range requested {
			if seen[id] {
				continue
			}
			f, ok := t.Field(id)
			if !ok {
				return nil, kernel.Invalid("An export field does not exist on this table.")
			}
			seen[id] = true
			out = append(out, f)
		}
		return out, nil
	}
	ordered := make([]tables.Field, 0, len(t.Fields))
	if viewCfg != nil && len(viewCfg.Order) > 0 {
		seen := make(map[uuid.UUID]bool, len(t.Fields))
		for _, id := range viewCfg.Order {
			if f, ok := t.Field(id); ok && !seen[id] {
				seen[id] = true
				ordered = append(ordered, f)
			}
		}
		for _, f := range t.Fields {
			if !seen[f.ID] {
				ordered = append(ordered, f)
			}
		}
	} else {
		ordered = append(ordered, t.Fields...)
	}
	if viewCfg != nil && len(viewCfg.Hidden) > 0 {
		visible := make([]tables.Field, 0, len(ordered))
		for _, f := range ordered {
			if !viewCfg.Hidden[f.ID] {
				visible = append(visible, f)
			}
		}
		return visible, nil
	}
	return ordered, nil
}

func buildMemberLabels(members []api.WorkspaceMember) map[string]string {
	nameCounts := make(map[string]int, len(members))
	for _, m := range members {
		nameCounts[strings.ToLower(strings.TrimSpace(m.Name))]++
	}
	out := make(map[string]string, len(members))
	for _, m := range members {
		label := m.Name
		if label == "" || nameCounts[strings.ToLower(strings.TrimSpace(m.Name))] > 1 {
			label = m.Email
		}
		out[m.ID.String()] = label
	}
	return out
}

func sanitizeExportFilename(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		switch {
		case r < 32 || r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), " .")
	if out == "" {
		return "export"
	}
	if utf8.RuneCountInString(out) > 80 {
		runes := []rune(out)
		out = string(runes[:80])
	}
	return out
}

func renderCSV(fields []tables.Field, recs []api.Record, locale, delimOverride string, bomOverride *bool, members map[string]string) ([]byte, error) {
	var buf bytes.Buffer
	useBOM := locale == "de"
	if bomOverride != nil {
		useBOM = *bomOverride
	}
	if useBOM {
		buf.Write(utf8BOM)
	}

	sep := ','
	if locale == "de" {
		sep = ';'
	}
	switch delimOverride {
	case ",":
		sep = ','
	case ";":
		sep = ';'
	case "tab", "\t":
		sep = '\t'
	}

	w := csv.NewWriter(&buf)
	w.Comma = sep
	w.UseCRLF = true

	headers := make([]string, len(fields))
	for i, f := range fields {
		headers[i] = f.Name
	}
	if err := w.Write(headers); err != nil {
		return nil, err
	}

	row := make([]string, len(fields))
	for _, rec := range recs {
		for i, f := range fields {
			row[i] = formatExportText(rec.Values[f.ID.String()], f, locale, members)
		}
		if err := w.Write(row); err != nil {
			return nil, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func renderXLSX(sheetTitle string, fields []tables.Field, recs []api.Record, locale string, members map[string]string) ([]byte, error) {
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()

	sheet := sanitizeSheetName(sheetTitle)
	if err := f.SetSheetName("Sheet1", sheet); err != nil {
		sheet = "Sheet1"
	}

	headerStyle, _ := f.NewStyle(&excelize.Style{
		Font: &excelize.Font{Bold: true},
	})
	dateFmt := "yyyy-mm-dd"
	dateTimeFmt := "yyyy-mm-dd hh:mm:ss"
	if locale == "de" {
		dateFmt = "dd.mm.yyyy"
		dateTimeFmt = "dd.mm.yyyy hh:mm:ss"
	}
	dateStyle, _ := f.NewStyle(&excelize.Style{CustomNumFmt: &dateFmt})
	dateTimeStyle, _ := f.NewStyle(&excelize.Style{CustomNumFmt: &dateTimeFmt})

	for cIdx, field := range fields {
		cell, _ := excelize.CoordinatesToCellName(cIdx+1, 1)
		_ = f.SetCellValue(sheet, cell, field.Name)
		if headerStyle != 0 {
			_ = f.SetCellStyle(sheet, cell, cell, headerStyle)
		}
	}

	for rIdx, rec := range recs {
		excelRow := rIdx + 2
		for cIdx, field := range fields {
			val := rec.Values[field.ID.String()]
			field = exportResultField(field)
			if val == nil {
				continue
			}
			cell, _ := excelize.CoordinatesToCellName(cIdx+1, excelRow)
			switch field.Type {
			case fieldtypes.Number, fieldtypes.AutoNumber, fieldtypes.Rating:
				rawNum := rawExactString(val)
				if rawNum == "" {
					continue
				}
				// Preserve exact precision: write as Excel numeric only when it fits
				// IEEE 754 without losing a single digit; otherwise store as exact text.
				if n, ok := exactFloat64(rawNum); ok {
					_ = f.SetCellValue(sheet, cell, n)
				} else {
					_ = f.SetCellStr(sheet, cell, rawNum)
				}
			case fieldtypes.Checkbox:
				if b, ok := val.(bool); ok {
					_ = f.SetCellValue(sheet, cell, b)
				}
			case fieldtypes.Date:
				if s, ok := val.(string); ok {
					if t, err := time.Parse(time.DateOnly, s); err == nil {
						_ = f.SetCellValue(sheet, cell, t)
						if dateStyle != 0 {
							_ = f.SetCellStyle(sheet, cell, cell, dateStyle)
						}
						continue
					}
				}
				_ = f.SetCellStr(sheet, cell, formatExportText(val, field, locale, members))
			case fieldtypes.DateTime, fieldtypes.CreatedTime, fieldtypes.LastModifiedTime:
				if s, ok := val.(string); ok {
					if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
						_ = f.SetCellValue(sheet, cell, t.UTC())
						if dateTimeStyle != 0 {
							_ = f.SetCellStyle(sheet, cell, cell, dateTimeStyle)
						}
						continue
					}
				}
				_ = f.SetCellStr(sheet, cell, formatExportText(val, field, locale, members))
			default:
				_ = f.SetCellStr(sheet, cell, formatExportText(val, field, locale, members))
			}
		}
	}

	buf, err := f.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func sanitizeSheetName(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		switch r {
		case '\\', '/', '?', '*', '[', ']', ':':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), " '")
	if out == "" {
		return "Data"
	}
	if utf8.RuneCountInString(out) > 31 {
		runes := []rune(out)
		out = strings.TrimSpace(string(runes[:31]))
	}
	return out
}

// exactFloat64 returns (f, true) only when rawNum converts to IEEE 754 float64
// and back with exact rational equality and at most 15 significant digits
// (Excel's numeric precision ceiling).
func exactFloat64(rawNum string) (float64, bool) {
	sigDigits := 0
	for i := 0; i < len(rawNum); i++ {
		if rawNum[i] >= '0' && rawNum[i] <= '9' {
			sigDigits++
		}
	}
	if sigDigits == 0 || sigDigits > 15 {
		return 0, false
	}
	f, err := strconv.ParseFloat(rawNum, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	rOrig, ok1 := new(big.Rat).SetString(rawNum)
	rFloat, ok2 := new(big.Rat).SetString(strconv.FormatFloat(f, 'f', -1, 64))
	if !ok1 || !ok2 || rOrig.Cmp(rFloat) != 0 {
		return 0, false
	}
	return f, true
}

func renderJSON(fields []tables.Field, recs []api.Record, members map[string]string) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('[')
	for rIdx, rec := range recs {
		if rIdx > 0 {
			buf.WriteByte(',')
		}
		buf.WriteByte('{')
		for cIdx, field := range fields {
			if cIdx > 0 {
				buf.WriteByte(',')
			}
			keyBytes, err := json.Marshal(field.Name)
			if err != nil {
				return nil, err
			}
			buf.Write(keyBytes)
			buf.WriteByte(':')
			valBytes, err := marshalExportJSONValue(rec.Values[field.ID.String()], field, members)
			if err != nil {
				return nil, err
			}
			buf.Write(valBytes)
		}
		buf.WriteByte('}')
	}
	buf.WriteString("]\n")
	return buf.Bytes(), nil
}

func exportResultField(field tables.Field) tables.Field {
	if field.Type != fieldtypes.Formula {
		return field
	}
	var opts fieldtypes.FormulaOptions
	_ = json.Unmarshal(field.Options, &opts)
	switch opts.ResultType {
	case "number":
		field.Type = fieldtypes.Number
	case "boolean":
		field.Type = fieldtypes.Checkbox
	case "date":
		field.Type = fieldtypes.Date
	case "date and time":
		field.Type = fieldtypes.DateTime
	case "text":
		field.Type = fieldtypes.Text
	}
	return field
}

func marshalExportJSONValue(val any, field tables.Field, members map[string]string) ([]byte, error) {
	if val == nil {
		return []byte("null"), nil
	}
	field = exportResultField(field)
	switch field.Type {
	case fieldtypes.Number:
		s := rawExactString(val)
		if s == "" {
			return []byte("null"), nil
		}
		return []byte(s), nil
	case fieldtypes.SingleSelect:
		if id, ok := val.(string); ok {
			return json.Marshal(selectOptionName(field.Options, id))
		}
	case fieldtypes.MultiSelect:
		ids := extractStringSlice(val)
		names := make([]string, len(ids))
		for i, id := range ids {
			names[i] = selectOptionName(field.Options, id)
		}
		return json.Marshal(names)
	case fieldtypes.Collaborator, fieldtypes.CreatedBy, fieldtypes.LastModifiedBy:
		if id, ok := val.(string); ok {
			if label, found := members[id]; found {
				return json.Marshal(label)
			}
			return json.Marshal(id)
		}
	case fieldtypes.Attachment:
		return json.Marshal(extractAttachmentNames(val))
	}
	return json.Marshal(val)
}

func formatExportText(val any, field tables.Field, locale string, members map[string]string) string {
	if val == nil {
		return ""
	}
	field = exportResultField(field)
	switch field.Type {
	case fieldtypes.Number:
		s := rawExactString(val)
		if locale == "de" {
			return strings.Replace(s, ".", ",", 1)
		}
		return s
	case fieldtypes.AutoNumber, fieldtypes.Rating:
		return rawExactString(val)
	case fieldtypes.Checkbox:
		if b, ok := val.(bool); ok {
			if b {
				return "true"
			}
			return "false"
		}
	case fieldtypes.Date:
		if s, ok := val.(string); ok {
			if locale == "de" {
				if t, err := time.Parse(time.DateOnly, s); err == nil {
					return t.Format("02.01.2006")
				}
			}
			return s
		}
	case fieldtypes.DateTime, fieldtypes.CreatedTime, fieldtypes.LastModifiedTime:
		if s, ok := val.(string); ok {
			if locale == "de" {
				if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
					return t.UTC().Format("02.01.2006 15:04:05")
				}
			}
			return s
		}
	case fieldtypes.SingleSelect:
		if id, ok := val.(string); ok {
			return selectOptionName(field.Options, id)
		}
	case fieldtypes.MultiSelect:
		ids := extractStringSlice(val)
		var buf bytes.Buffer
		w := csv.NewWriter(&buf)
		names := make([]string, len(ids))
		for i, id := range ids {
			names[i] = selectOptionName(field.Options, id)
		}
		_ = w.Write(names)
		w.Flush()
		return strings.TrimRight(buf.String(), "\r\n")
	case fieldtypes.Collaborator, fieldtypes.CreatedBy, fieldtypes.LastModifiedBy:
		if id, ok := val.(string); ok {
			if label, found := members[id]; found {
				return label
			}
			return id
		}
	case fieldtypes.Attachment:
		return strings.Join(extractAttachmentNames(val), ", ")
	case fieldtypes.Link:
		// A link exports the ids it holds. Their primary values are a join
		// away, and belong to a linked-record export that does not exist yet.
		return strings.Join(extractStringSlice(val), ", ")
	}
	if s, ok := val.(string); ok {
		return s
	}
	b, err := json.Marshal(val)
	if err != nil {
		return fmt.Sprint(val)
	}
	return string(b)
}

func rawExactString(val any) string {
	switch v := val.(type) {
	case json.RawMessage:
		return strings.TrimSpace(string(v))
	case json.Number:
		return v.String()
	case int64:
		return strconv.FormatInt(v, 10)
	case int:
		return strconv.Itoa(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case string:
		return v
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		return strings.Trim(string(b), `"`)
	}
}

func selectOptionName(optionsRaw json.RawMessage, id string) string {
	var parsed struct {
		Options []fieldtypes.SelectOption `json:"options"`
	}
	if err := json.Unmarshal(optionsRaw, &parsed); err != nil {
		return id
	}
	for _, opt := range parsed.Options {
		if opt.ID == id {
			return opt.Name
		}
	}
	return id
}

func extractStringSlice(val any) []string {
	switch v := val.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case json.RawMessage:
		var out []string
		_ = json.Unmarshal(v, &out)
		return out
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil
		}
		var out []string
		_ = json.Unmarshal(b, &out)
		return out
	}
}

func extractAttachmentNames(val any) []string {
	b, err := json.Marshal(val)
	if err != nil {
		return nil
	}
	var files []api.Attachment
	if err := json.Unmarshal(b, &files); err != nil {
		return nil
	}
	names := make([]string, 0, len(files))
	for _, f := range files {
		if f.Name != "" {
			names = append(names, f.Name)
		}
	}
	return names
}
