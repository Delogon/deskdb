package tables

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func selectIDs(options json.RawMessage) []string {
	var o struct {
		Options []struct {
			ID string `json:"id"`
		} `json:"options"`
	}
	_ = json.Unmarshal(options, &o)
	ids := make([]string, 0, len(o.Options))
	for _, opt := range o.Options {
		ids = append(ids, opt.ID)
	}
	return ids
}

type selectOptionList struct {
	Options []fieldtypes.SelectOption `json:"options"`
}

func checkSelectOptions(field Field, expected json.RawMessage) error {
	if len(expected) == 0 {
		return nil
	}
	if !isSelect(field.Type) {
		return kernel.Conflict("The field is no longer a select field.")
	}
	var saved, baseline selectOptionList
	if err := json.Unmarshal(field.Options, &saved); err != nil {
		return fmt.Errorf("tables: decode select options: %w", err)
	}
	if err := json.Unmarshal(expected, &baseline); err != nil {
		return kernel.Invalid("The expected select options are invalid.")
	}
	if !slices.Equal(saved.Options, baseline.Options) {
		return kernel.Conflict("The options changed since you opened this field. Reopen the field and try again.")
	}
	return nil
}

// AddSelectOption appends one option to a select field and returns the field
// with the server-assigned id of the new option. It writes the option into the
// stored list inside the same lock as every other field change, so
// quick-creating an option while editing a cell never overwrites an option
// somebody else added at the same time.
func (s *Service) AddSelectOption(ctx context.Context, actor auth.Actor, fieldID uuid.UUID, name, color string) (api.Field, error) {
	var updated Field
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, tableOfField(ctx, tx, fieldID))
		if err != nil {
			return err
		}
		if _, err := s.authorize(ctx, tx, actor, t, authz.ActionSchemaEdit); err != nil {
			return err
		}
		field, ok := t.Field(fieldID)
		if !ok {
			return kernel.NotFound("field")
		}
		if err := refuseConverting(field); err != nil {
			return err
		}
		if !isSelect(field.Type) {
			return kernel.Invalid("Only single-select and multi-select fields have options.")
		}

		var opts selectOptionList
		if len(field.Options) > 0 {
			if err := json.Unmarshal(field.Options, &opts); err != nil {
				return fmt.Errorf("tables: decode select options: %w", err)
			}
		}
		opts.Options = append(opts.Options, fieldtypes.SelectOption{Name: name, Color: color})
		raw, err := json.Marshal(opts)
		if err != nil {
			return fmt.Errorf("tables: encode select options: %w", err)
		}
		// The type validates the list: it trims the name, refuses a duplicate,
		// checks the colour and assigns the id of the new option.
		validated, err := s.mustType(field.Type).ValidateOptions(raw)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE deskdb.fields SET options = $2 WHERE id = $1`, field.ID, validated); err != nil {
			return fmt.Errorf("tables: add select option: %w", err)
		}
		field.Options = validated
		updated = field
		return s.fieldChanged(ctx, tx, actor, t, audit.FieldAddOption, field)
	})
	if err != nil {
		return api.Field{}, err
	}
	return s.fieldsToAPI([]Field{updated})[0], nil
}

// MergeSelectOptions merges one or more select options into targetOptionID,
// atomically updating existing records (deduplicating arrays for multiSelect)
// and removing the merged source options from the field definition.
func (s *Service) MergeSelectOptions(ctx context.Context, actor auth.Actor, fieldID uuid.UUID, sourceIDs []string, targetID string, expected json.RawMessage) (api.Field, error) {
	if len(sourceIDs) == 0 {
		return api.Field{}, kernel.Invalid("Choose at least one option to merge.")
	}
	if targetID == "" {
		return api.Field{}, kernel.Invalid("Choose a target option to merge into.")
	}

	var updated Field
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, tableOfField(ctx, tx, fieldID))
		if err != nil {
			return err
		}
		if _, err := s.authorize(ctx, tx, actor, t, authz.ActionSchemaEdit); err != nil {
			return err
		}
		field, ok := t.Field(fieldID)
		if !ok {
			return kernel.NotFound("field")
		}
		if err := refuseConverting(field); err != nil {
			return err
		}
		if !isSelect(field.Type) {
			return kernel.Invalid("Only single-select and multi-select fields can merge options.")
		}

		if err := checkSelectOptions(field, expected); err != nil {
			return err
		}

		var opts selectOptionList
		if err := json.Unmarshal(field.Options, &opts); err != nil {
			return fmt.Errorf("tables: decode select options: %w", err)
		}
		known := make(map[string]bool, len(opts.Options))
		for _, o := range opts.Options {
			known[o.ID] = true
		}
		if !known[targetID] {
			return kernel.Invalid("The target option does not exist on this field.")
		}

		sourceSet := make(map[string]bool, len(sourceIDs))
		uniqueSources := make([]string, 0, len(sourceIDs))
		for _, id := range sourceIDs {
			if id == targetID {
				return kernel.Invalid("An option cannot be merged into itself.")
			}
			if !known[id] {
				return kernel.Invalid("One of the options to merge does not exist on this field.")
			}
			if !sourceSet[id] {
				sourceSet[id] = true
				uniqueSources = append(uniqueSources, id)
			}
		}

		table := sqlbuilder.New().QualIdent(t.SchemaName, t.PhysicalName).Text()
		column := sqlbuilder.New().Ident(field.PhysicalName).Text()

		if field.Type == fieldtypes.SingleSelect {
			stmt := "UPDATE " + table + " SET " + column + " = $1 WHERE " + column + " = ANY($2::text[])"
			if _, err := tx.Exec(ctx, stmt, targetID, uniqueSources); err != nil {
				if db.IsUniqueViolation(err) {
					return kernel.Conflict("Merging these options would create duplicate values in this unique field.")
				}
				return fmt.Errorf("tables: merge single-select options: %w", err)
			}
		} else {
			stmt := "UPDATE " + table + " SET " + column + " = " +
				mergedSelectArray("unnest("+column+")") + " WHERE " + column + " && $2::text[]"
			if _, err := tx.Exec(ctx, stmt, targetID, uniqueSources); err != nil {
				return fmt.Errorf("tables: merge multi-select options: %w", err)
			}
		}

		if err := mergeTrashedSelectValues(ctx, tx, t.ID, field, targetID, uniqueSources); err != nil {
			return err
		}

		kept := make([]fieldtypes.SelectOption, 0, len(opts.Options)-len(uniqueSources))
		for _, o := range opts.Options {
			if !sourceSet[o.ID] {
				kept = append(kept, o)
			}
		}
		opts.Options = kept
		newOptions, err := json.Marshal(opts)
		if err != nil {
			return fmt.Errorf("tables: encode merged options: %w", err)
		}

		// Remap defaultValue if it referenced any merged option.
		newDefault := field.DefaultValue
		if len(newDefault) > 0 && !fieldtypes.IsNull(newDefault) {
			if field.Type == fieldtypes.SingleSelect {
				var defID string
				if err := json.Unmarshal(newDefault, &defID); err == nil && sourceSet[defID] {
					newDefault, _ = json.Marshal(targetID)
				}
			} else {
				var defIDs []string
				if err := json.Unmarshal(newDefault, &defIDs); err == nil {
					seen := make(map[string]bool, len(defIDs))
					remapped := make([]string, 0, len(defIDs))
					for _, id := range defIDs {
						if sourceSet[id] {
							id = targetID
						}
						if !seen[id] {
							seen[id] = true
							remapped = append(remapped, id)
						}
					}
					newDefault, _ = json.Marshal(remapped)
				}
			}
		}

		var dbDefault any
		if len(newDefault) > 0 && !fieldtypes.IsNull(newDefault) {
			dbDefault = []byte(newDefault)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.fields SET options = $2, default_value = $3 WHERE id = $1`,
			field.ID, newOptions, dbDefault); err != nil {
			return fmt.Errorf("tables: save merged options: %w", err)
		}
		field.Options = newOptions
		field.DefaultValue = newDefault
		updated = field

		if err := s.fieldChanged(ctx, tx, actor, t, audit.FieldMergeOptions, field); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: t.WorkspaceID, Topic: outbox.TopicRecords, Key: t.ID, Name: outbox.EventRecordsChanged,
			Payload: map[string]any{"tableId": t.ID, "kind": "upsert"},
		})
	})
	if err != nil {
		return api.Field{}, err
	}
	return s.fieldsToAPI([]Field{updated})[0], nil
}

// mergedSelectArray keeps the first occurrence of each remapped value.
func mergedSelectArray(elements string) string {
	return `ARRAY(
		SELECT mapped FROM (
			SELECT CASE WHEN choice = ANY($2::text[]) THEN $1 ELSE choice END AS mapped, ord
			FROM ` + elements + ` WITH ORDINALITY AS choices(choice, ord)
		) remapped
		GROUP BY mapped
		ORDER BY min(ord)
	)`
}

func mergeTrashedSelectValues(ctx context.Context, tx pgx.Tx, tableID uuid.UUID, field Field, target string, sources []string) error {
	const path = "ARRAY['values', $4::text]"
	value := "(snapshot #> " + path + ")"
	replacement := "to_jsonb($1::text)"
	matches := value + " #>> '{}' = ANY($2::text[])"
	if field.Type == fieldtypes.MultiSelect {
		replacement = "to_jsonb(" + mergedSelectArray("jsonb_array_elements_text("+value+")") + ")"
		matches = "jsonb_typeof(" + value + ") = 'array' AND " + value + " ?| $2::text[]"
	}

	// Restore locks the trash entry before the table. Fail with a retryable
	// conflict if a restore already holds a snapshot that needs remapping.
	stmt := `WITH affected AS (
		SELECT id FROM deskdb.trash WHERE kind = 'record' AND parent_id = $3 AND ` + matches + `
		FOR UPDATE NOWAIT
	)
	UPDATE deskdb.trash SET snapshot = jsonb_set(snapshot, ` + path + `, ` + replacement + `)
	WHERE id IN (SELECT id FROM affected)`
	if _, err := tx.Exec(ctx, stmt, target, sources, tableID, field.ID.String()); err != nil {
		if db.IsLockTimeout(err) {
			return kernel.Conflict("A matching record is being changed in the trash. Try the merge again.")
		}
		return fmt.Errorf("tables: merge select options in trashed records: %w", err)
	}
	return nil
}
