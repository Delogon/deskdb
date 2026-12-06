package transfer

// M7-D17: the two shapes an import can take on its own plan: a new
// time-series table made from the file, and a parent column turned into a
// self-link marked as a hierarchy.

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
	"github.com/Delogon/deskdb/internal/detect"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// importAsTimeSeries creates a time-series table in the base of the target
// table and imports the file into it. The column of the time and the series
// columns map to the fields the new table is made with; the first number
// column that the plan creates takes the table's value field; the other
// columns are created like in any import. When nothing is imported the new
// table goes to the trash again.
func (s *Service) importAsTimeSeries(ctx context.Context, actor auth.Actor, tableID uuid.UUID,
	data []byte, opts ParseOptions, plan api.ImportPlan, src ParsedSource,
) (api.ImportResult, error) {
	ts := plan.TimeSeries
	if plan.Mode != "append" || plan.Hierarchy != nil {
		return api.ImportResult{}, kernel.Invalid("A new time series is made by appending: choose append and no parent column.")
	}
	name := strings.TrimSpace(ts.TableName)
	if name == "" {
		return api.ImportResult{}, kernel.Invalid("Name the new time-series table.")
	}
	target, err := s.tables.Get(ctx, actor, tableID, authz.ActionImport)
	if err != nil {
		return api.ImportResult{}, err
	}
	inferred := buildPreviewColumns(src, target, func(tables.Field) bool { return false })
	special := map[int]bool{ts.TimeColumn: true}
	if ts.TimeColumn < 0 || ts.TimeColumn >= len(src.Headers) || inferred[ts.TimeColumn].InferredType != "dateTime" {
		return api.ImportResult{}, kernel.Invalid("The time column must hold dates with a time.")
	}
	storage := api.NewTableStorage{Kind: string(tables.StorageTimeSeries), TimeFieldName: strings.TrimSpace(src.Headers[ts.TimeColumn])}
	for _, c := range ts.SeriesColumns {
		if c < 0 || c >= len(src.Headers) || special[c] {
			return api.ImportResult{}, kernel.Invalid("A series column points outside the file or repeats a column.")
		}
		special[c] = true
		typ := "text"
		switch inferred[c].InferredType {
		case "number":
			typ = "number"
		case "text", "singleSelect":
		default:
			return api.ImportResult{}, kernel.Invalid("A series column holds text or whole numbers.")
		}
		storage.SeriesFields = append(storage.SeriesFields, api.NewSeriesField{Name: strings.TrimSpace(src.Headers[c]), Type: typ})
	}
	for _, cm := range plan.Columns {
		if !special[cm.Index] && cm.Action == "map" {
			return api.ImportResult{}, kernel.Invalid("A new time series has no fields to map to: create the column or skip it.")
		}
	}

	created, err := s.tables.CreateWithStorage(ctx, actor, target.BaseID, name, &storage)
	if err != nil {
		return api.ImportResult{}, err
	}
	trash := func() { _ = s.tables.Trash(ctx, actor, created.ID) }

	fieldIDs := []uuid.UUID{*created.Storage.TimeFieldID}
	fieldIDs = append(fieldIDs, created.Storage.SeriesFieldIDs...)
	plan2 := plan
	plan2.TimeSeries = nil
	plan2.Columns = nil
	for _, cm := range plan.Columns {
		if !special[cm.Index] {
			plan2.Columns = append(plan2.Columns, cm)
		}
	}
	mapTo := func(index int, id uuid.UUID) {
		plan2.Columns = append(plan2.Columns, api.ImportColumnMap{Index: index, Action: "map", FieldID: &id})
	}
	mapTo(ts.TimeColumn, fieldIDs[0])
	for i, c := range ts.SeriesColumns {
		mapTo(c, fieldIDs[1+i])
	}
	// The value field the table starts with becomes the first measure.
	var valueID uuid.UUID
	for _, f := range created.Fields {
		if f.Type == string(fieldtypes.Number) && !slices.Contains(fieldIDs, f.ID) {
			valueID = f.ID
		}
	}
	if valueID != uuid.Nil {
		for i, cm := range plan2.Columns {
			if cm.Action != "create" || cm.FieldType != string(fieldtypes.Number) {
				continue
			}
			newName := strings.TrimSpace(cm.FieldName)
			if newName == "" {
				newName = strings.TrimSpace(src.Headers[cm.Index])
			}
			if _, err := s.tables.UpdateField(ctx, actor, valueID, tables.FieldChanges{Name: &newName}); err == nil {
				plan2.Columns[i] = api.ImportColumnMap{Index: cm.Index, Action: "map", FieldID: &valueID}
			}
			break
		}
	}
	slices.SortFunc(plan2.Columns, func(a, b api.ImportColumnMap) int { return a.Index - b.Index })

	result, err := s.Import(ctx, actor, created.ID, data, opts, plan2)
	if err != nil || !result.Applied {
		trash()
		return result, err
	}
	result.CreatedTable = &api.ImportCreatedTable{ID: created.ID, Name: created.Name, TimeSeries: true}
	return result, nil
}

// checkHierarchyPlan validates the parent column of a plan.
func checkHierarchyPlan(plan api.ImportPlan, src ParsedSource) error {
	h := plan.Hierarchy
	if h == nil {
		return nil
	}
	if plan.Mode == "upsert" {
		return kernel.Invalid("A parent column can be imported with append or replace, not upsert.")
	}
	n := len(src.Headers)
	if h.ParentColumn < 0 || h.ParentColumn >= n || h.KeyColumn < 0 || h.KeyColumn >= n || h.ParentColumn == h.KeyColumn {
		return kernel.Invalid("Choose two different columns: the one with the parents and the one they refer to.")
	}
	return nil
}

// addHierarchyField adds the self-link marked as a hierarchy.
func (s *Service) addHierarchyField(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, h *api.ImportHierarchyPlan) (tables.Table, api.Field, error) {
	name := strings.TrimSpace(h.FieldName)
	if name == "" {
		name = "Parent"
	}
	raw, err := json.Marshal(map[string]any{
		"targetTableId": t.ID.String(), "relation": "manyToMany", "deleteBehavior": "clearReference", "hierarchy": true,
	})
	if err != nil {
		return t, api.Field{}, err
	}
	return s.tables.AddFieldInTx(ctx, tx, actor, t, tables.NewField{Name: name, Type: fieldtypes.Link, Options: raw})
}

// resolveHierarchy matches the parent cells of the rows about to be written
// to their key cells. It returns the parent row of each (or -1), the rows
// whose parent is not in the file (at most maxRowErrors listed, all counted)
// and, when the parents run in a circle, the error that names its rows.
func resolveHierarchy(src ParsedSource, h *api.ImportHierarchyPlan, rows []preparedRow, rowOffset int) (parent []int, missing []api.ImportRowError, missingCount int, loop *api.ImportRowError) {
	cell := func(i, col int) string {
		r := rows[i].lineNum - rowOffset
		if r < len(src.Rows) && col < len(src.Rows[r]) {
			return src.Rows[r][col]
		}
		return ""
	}
	res := detect.ResolveParents(len(rows),
		func(i int) string { return cell(i, h.KeyColumn) }, func(i int) string { return cell(i, h.ParentColumn) })
	header := src.Headers[h.ParentColumn]
	if len(res.Loop) > 0 {
		lines := make([]string, len(res.Loop))
		for i, r := range res.Loop {
			lines[i] = fmt.Sprint(rows[r].lineNum)
		}
		return nil, nil, 0, &api.ImportRowError{
			Row: rows[res.Loop[0]].lineNum, Column: header,
			Message: "The parents run in a circle, so they cannot be a hierarchy. Rows: " + strings.Join(lines, " > ") + ". Nothing was imported.",
		}
	}
	note := func(list []int, msg string) {
		for _, r := range list {
			missingCount++
			if len(missing) < maxRowErrors {
				missing = append(missing, api.ImportRowError{Row: rows[r].lineNum, Column: header, Message: msg})
			}
		}
	}
	note(res.MissingRows, "The parent is not in the file: the record is imported without a parent.")
	note(res.AmbiguousRows, "Several rows have the parent's value: the record is imported without a parent.")
	slices.SortFunc(missing, func(a, b api.ImportRowError) int { return a.Row - b.Row })
	return res.Parent, missing, missingCount, nil
}

// writeParents sets the parent link of every record that has one.
func (s *Service) writeParents(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, field uuid.UUID, rows []preparedRow, parent []int) error {
	var patches []api.RecordPatch
	for i, p := range parent {
		if p < 0 {
			continue
		}
		patches = append(patches, api.RecordPatch{
			ID: rows[i].id, Values: map[string]any{field.String(): []string{rows[p].id.String()}},
		})
	}
	_, err := inBatches(patches, s.batchSize, func(b []api.RecordPatch) (int, error) {
		return s.records.UpdateTx(ctx, tx, actor, t, b)
	})
	return err
}
