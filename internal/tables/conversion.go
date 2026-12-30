package tables

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"math/big"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/detect"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
)

const conversionBatch = 500

// conversionTargets lists conversions whose value rules are defined below.
func conversionTargets(from fieldtypes.ID) []fieldtypes.ID {
	var targets []fieldtypes.ID
	switch from {
	case fieldtypes.Text, fieldtypes.LongText, fieldtypes.Email, fieldtypes.URL, fieldtypes.Phone:
		targets = []fieldtypes.ID{fieldtypes.Text, fieldtypes.LongText, fieldtypes.Email, fieldtypes.URL,
			fieldtypes.Phone, fieldtypes.Number, fieldtypes.Date, fieldtypes.DateTime,
			fieldtypes.Checkbox, fieldtypes.SingleSelect, fieldtypes.MultiSelect}
	case fieldtypes.Number, fieldtypes.Rating, fieldtypes.Checkbox, fieldtypes.Date, fieldtypes.DateTime:
		targets = []fieldtypes.ID{fieldtypes.Text, fieldtypes.LongText}
	case fieldtypes.SingleSelect:
		targets = []fieldtypes.ID{fieldtypes.MultiSelect, fieldtypes.Text, fieldtypes.LongText}
	case fieldtypes.MultiSelect:
		targets = []fieldtypes.ID{fieldtypes.SingleSelect}
	}
	return slices.DeleteFunc(targets, func(to fieldtypes.ID) bool { return to == from })
}

type conversion struct {
	field   Field
	from    fieldtypes.Type
	to      fieldtypes.Type
	options json.RawMessage
	names   map[string]string
	// M8-P18: how text is read, and the options a select target offers.
	reader  detect.FieldTypeReader
	readAs  *readAs
	choices fieldtypes.SelectOptions
	// choiceIDs has the choices by lowercase name.
	choiceIDs map[string]string
}

func (s *Service) newConversion(field Field, target fieldtypes.ID, options json.RawMessage) (conversion, error) {
	if !slices.Contains(conversionTargets(field.Type), target) {
		return conversion{}, kernel.Invalid("This field type conversion is unavailable.")
	}
	plan := conversion{field: field, from: s.mustType(field.Type), to: s.mustType(target)}
	if isSelect(field.Type) {
		source, err := fieldtypes.SelectOptionsOf(field.Options)
		if err != nil {
			return conversion{}, fmt.Errorf("tables: read options for conversion: %w", err)
		}
		plan.names = make(map[string]string, len(source))
		for _, option := range source {
			plan.names[option.ID] = option.Name
		}
		if isSelect(target) {
			// A change of selection cardinality keeps the saved option IDs and labels.
			options = field.Options
		}
	}
	plan.reader = s.reader
	if fromText(field.Type) {
		var err error
		if options, plan.readAs, err = splitReadAs(options); err != nil {
			return conversion{}, err
		}
		if (plan.readAs != nil || target == fieldtypes.Checkbox) && plan.reader == nil {
			return conversion{}, kernel.Invalid("This field type conversion is unavailable.")
		}
		if isSelect(target) {
			options = numberSelectOptions(field, options)
		}
	}
	validated, err := plan.to.ValidateOptions(options)
	if err != nil {
		return conversion{}, err
	}
	plan.options = validated
	if isSelect(target) {
		if plan.choices, err = fieldtypes.SelectOptionsOf(validated); err != nil {
			return conversion{}, fmt.Errorf("tables: read options for conversion: %w", err)
		}
		if fromText(field.Type) { // the preview shows the options' names
			plan.names = make(map[string]string, len(plan.choices))
			plan.choiceIDs = make(map[string]string, len(plan.choices))
			for _, option := range plan.choices {
				plan.names[option.ID] = option.Name
				if key := strings.ToLower(option.Name); plan.choiceIDs[key] == "" {
					plan.choiceIDs[key] = option.ID
				}
			}
		}
	}
	return plan, nil
}

var conversionNumber = regexp.MustCompile(`^([+-]?)([0-9]{1,60})(\.[0-9]{1,60})?$`)

var conversionNull = json.RawMessage("null")

func (c conversion) convert(raw json.RawMessage) (json.RawMessage, error) {
	if fieldtypes.IsNull(raw) {
		return conversionNull, nil
	}
	target := c.to.ID()
	value := raw
	read, handled, err := c.readText(raw)
	if err != nil {
		return nil, err
	}
	if handled {
		if fieldtypes.IsNull(read) {
			return conversionNull, nil
		}
		value = read
	}
	switch {
	case handled:
	case c.field.Type == fieldtypes.MultiSelect:
		var ids []json.RawMessage
		if err := json.Unmarshal(raw, &ids); err != nil {
			return nil, err
		}
		if len(ids) != 1 {
			return conversionNull, nil
		}
		value = ids[0]
	case c.field.Type == fieldtypes.SingleSelect && target == fieldtypes.MultiSelect:
		value = json.RawMessage("[" + string(raw) + "]")
	case c.field.Type == fieldtypes.SingleSelect:
		var id string
		if err := json.Unmarshal(raw, &id); err != nil {
			return nil, err
		}
		value, _ = json.Marshal(c.names[id])
	case target == fieldtypes.Number:
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, err
		}
		parts := conversionNumber.FindStringSubmatch(strings.TrimSpace(text))
		if parts == nil {
			return conversionNull, nil
		}
		whole := strings.TrimLeft(parts[2], "0")
		if whole == "" {
			whole = "0"
		}
		fraction := strings.TrimRight(parts[3], "0")
		fraction = strings.TrimSuffix(fraction, ".")
		sign := ""
		if parts[1] == "-" && (whole != "0" || fraction != "") {
			sign = "-"
		}
		value = json.RawMessage(sign + whole + fraction)
	case c.field.Type == fieldtypes.Number || c.field.Type == fieldtypes.Rating || c.field.Type == fieldtypes.Checkbox:
		value, _ = json.Marshal(string(raw))
	}
	canonical, err := c.to.ValidateValue(c.options, value)
	if err != nil {
		return conversionNull, nil
	}
	if target == fieldtypes.Number && !bytes.Equal(canonical, value) {
		input, _ := new(big.Rat).SetString(string(value))
		converted, _ := new(big.Rat).SetString(string(canonical))
		if input.Cmp(converted) != 0 {
			return conversionNull, nil
		}
	}
	return canonical, nil
}

// display formats only the bounded examples sent to the client. Conversion
// and storage always use the full canonical values.
func (c conversion) display(raw json.RawMessage, typ fieldtypes.ID) *string {
	if fieldtypes.IsNull(raw) {
		return nil
	}
	var text string
	switch typ {
	case fieldtypes.SingleSelect:
		var id string
		_ = json.Unmarshal(raw, &id)
		text = c.names[id]
	case fieldtypes.MultiSelect:
		var ids []string
		_ = json.Unmarshal(raw, &ids)
		for i, id := range ids {
			ids[i] = c.names[id]
		}
		text = strings.Join(ids, ", ")
	default:
		if json.Unmarshal(raw, &text) != nil {
			text = string(raw)
		}
	}
	runes := []rune(text)
	if len(runes) > 160 {
		text = string(runes[:160]) + "…"
	}
	return &text
}

func (s *Service) PreviewFieldConversion(ctx context.Context, actor auth.Actor, fieldID uuid.UUID, target fieldtypes.ID, options json.RawMessage) (api.FieldConversionPreview, error) {
	if target == fieldtypes.Link || target == fieldtypes.Lookup { // M8-P17
		return s.previewRelation(ctx, actor, fieldID, target, options)
	}
	preview, _, err := s.convertField(ctx, actor, fieldID, target, options, "")
	return preview, err
}

func (s *Service) ConfirmFieldConversion(ctx context.Context, actor auth.Actor, fieldID uuid.UUID, target fieldtypes.ID, options json.RawMessage, token string) (api.Field, error) {
	if token == "" {
		return api.Field{}, kernel.Invalid("Preview the field conversion before confirming it.")
	}
	if target == fieldtypes.Link || target == fieldtypes.Lookup { // M8-P17
		return s.confirmRelation(ctx, actor, fieldID, target, options, token)
	}
	_, field, err := s.convertField(ctx, actor, fieldID, target, options, token)
	return field, err
}

func (s *Service) convertField(ctx context.Context, actor auth.Actor, fieldID uuid.UUID, target fieldtypes.ID, options json.RawMessage, token string) (api.FieldConversionPreview, api.Field, error) {
	var preview api.FieldConversionPreview
	var updated api.Field
	// Before the lock: reading the options scans the whole table. What changes
	// in between changes the token, as any change since the preview does.
	options, err := s.derivedOptions(ctx, actor, fieldID, target, options) // M8-P18
	if err != nil {
		return preview, updated, err
	}
	// A preview reads one snapshot and holds no lock, so writes carry on. To
	// confirm, record writes wait: they take a shared lock before validation,
	// so what is evaluated is what is converted.
	open, mode := s.locked, pgx.TxOptions{}
	if token == "" {
		open, mode = s.unlocked, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	}
	err = pgx.BeginTxFunc(ctx, s.pool, mode, func(tx pgx.Tx) error {
		t, err := open(ctx, tx, tableOfField(ctx, tx, fieldID))
		if err != nil {
			return err
		}
		if _, err := s.authorize(ctx, tx, actor, t, authz.ActionSchemaEdit); err != nil {
			return err
		}
		field, found := t.Field(fieldID)
		if !found {
			return kernel.NotFound("field")
		}
		if err := refuseConverting(field); err != nil {
			return err
		}
		if err := refuseStorageField(t, field.ID); err != nil { // M7-D07
			return err
		}
		plan, err := s.newConversion(field, target, options)
		if err != nil {
			return err
		}
		if plan.readAs != nil { // M8-P18
			if err := tx.QueryRow(ctx, `SELECT time_zone FROM deskdb.workspaces WHERE id = $1`, t.WorkspaceID).Scan(&plan.readAs.TimeZone); err != nil {
				return fmt.Errorf("tables: read time zone: %w", err)
			}
		}
		// What reads this field must keep computing with the new type. The
		// preview reports the readers and is blocked when one cannot, and the
		// token covers them: a reader added since the preview makes the
		// confirmation fail instead of being invalidated.
		g, err := s.loadGraph(ctx, tx, t.BaseID)
		if err != nil {
			return err
		}
		impact := g.impactOf(field.ID)
		blocked := ""
		if err := s.checkReaders(g, field, plan.to.ID(), plan.options); err != nil {
			blocked = err.Error()
		}
		planDefault, err := plan.convert(field.DefaultValue)
		if err != nil {
			return fmt.Errorf("tables: convert field default: %w", err)
		}
		// Above the threshold the conversion runs in the background: the
		// token covers the schema, and the values are checked as they are
		// converted and again at the swap.
		if s.background.ready.Load() {
			large, err := rowCountOver(ctx, tx, t, s.backfillThreshold())
			if err != nil {
				return err
			}
			if large {
				schemaToken, err := plan.schemaToken(impact)
				if err != nil {
					return err
				}
				preview = api.FieldConversionPreview{Samples: []api.FieldConversionSample{}, Impact: impact,
					Background: true, Token: schemaToken, BlockedReason: blocked}
				preview.DefaultCleared = !fieldtypes.IsNull(field.DefaultValue) && fieldtypes.IsNull(planDefault)
				if token == "" {
					cleared := preview.DefaultCleared
					preview, err = plan.evaluate(ctx, tx, t, nil, impact, blocked)
					preview.Token, preview.Background, preview.DefaultCleared = schemaToken, true, cleared
					return err
				}
				if token != schemaToken {
					return kernel.Conflict("The field or its readers changed. Preview the conversion again.")
				}
				if blocked != "" {
					return kernel.Conflict(blocked)
				}
				updated, err = s.expandConversion(ctx, tx, actor, t, field, plan, planDefault)
				return err
			}
		}
		var stage pgx.Identifier
		if token != "" {
			// A fresh name keeps the driver's COPY description from reusing
			// the column type of an earlier conversion on this connection.
			name := "db_conversion_" + strings.ReplaceAll(uuid.NewString(), "-", "")
			stage = pgx.Identifier{"pg_temp", name}
			stmt := "CREATE TEMP TABLE " + sqlbuilder.Ident(name) + " (id uuid PRIMARY KEY, value " +
				plan.to.ColumnDefinition(plan.options) + ") ON COMMIT DROP"
			if _, err := tx.Exec(ctx, stmt); err != nil {
				return fmt.Errorf("tables: stage field conversion: %w", err)
			}
		}
		preview, err = plan.evaluate(ctx, tx, t, stage, impact, blocked)
		if err != nil {
			return err
		}
		preview.DefaultCleared = !fieldtypes.IsNull(field.DefaultValue) && fieldtypes.IsNull(planDefault)
		if token == "" {
			return nil
		}
		if preview.Token != token {
			return kernel.Conflict("The field or its records changed. Preview the conversion again.")
		}
		if preview.BlockedReason != "" {
			return kernel.Conflict(preview.BlockedReason)
		}
		if err := s.beforeStorageChange(ctx, tx, t.BaseID); err != nil { // M6-A15
			return err
		}
		if err := s.dropFieldIndexes(ctx, tx, t, field.ID); err != nil { // M7-D02
			return err
		}
		if err := s.lockTableOf(ctx, tx, t); err != nil {
			return err
		}
		if err := plan.apply(ctx, tx, t, stage, planDefault); err != nil {
			return err
		}
		field.Type, field.Options, field.DefaultValue = target, plan.options, planDefault
		updated = s.fieldsToAPI([]Field{field})[0]
		if err := s.fieldChanged(ctx, tx, actor, t, audit.FieldConvert, field); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: t.WorkspaceID, Topic: outbox.TopicRecords, Key: t.ID, Name: outbox.EventRecordsChanged,
			Payload: map[string]any{"tableId": t.ID, "kind": "upsert"},
		})
	})
	if token == "" && db.IsUndefined(err) {
		err = kernel.Conflict("The field changed during the preview. Preview the conversion again.")
	}
	return preview, updated, err
}

// unlocked loads a table for a preview, which refuses what a change would.
func (s *Service) unlocked(ctx context.Context, tx pgx.Tx, tableID uuid.UUID) (Table, error) {
	if err := refuseWhileRestoring(ctx, tx, tableID); err != nil {
		return Table{}, err
	}
	return loadTable(ctx, tx, tableID, "")
}

// schemaToken fingerprints the field, the target and the readers, but not the
// values: a conversion in the background keeps up with writes by itself.
func (c conversion) schemaToken(impact api.Impact) (string, error) {
	digest, err := c.fingerprint(impact)
	if err != nil {
		return "", err
	}
	digest.Write([]byte("background"))
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// fingerprint hashes what a preview is good for: the field, the target and
// the readers.
func (c conversion) fingerprint(impact api.Impact) (hash.Hash, error) {
	digest := sha256.New()
	encoder := json.NewEncoder(digest)
	if err := encoder.Encode([]any{c.field.ID, c.field.Type, c.field.Options, c.field.Required,
		c.field.Unique, c.field.DefaultValue, c.to.ID(), c.options, c.readAs}); err != nil {
		return nil, fmt.Errorf("tables: fingerprint field conversion: %w", err)
	}
	// The readers are part of the fingerprint: a preview is only good for the
	// schema it was made against.
	readers := make([]uuid.UUID, 0, impact.Total)
	for _, d := range impact.Direct {
		readers = append(readers, d.FieldID)
	}
	for _, d := range impact.Transitive {
		readers = append(readers, d.FieldID)
	}
	if err := encoder.Encode(readers); err != nil {
		return nil, fmt.Errorf("tables: fingerprint field conversion: %w", err)
	}
	return digest, nil
}

func (c conversion) evaluate(ctx context.Context, tx pgx.Tx, t Table, stage pgx.Identifier, impact api.Impact, blocked string) (api.FieldConversionPreview, error) {
	preview := api.FieldConversionPreview{Samples: []api.FieldConversionSample{}, Impact: impact}
	digest, err := c.fingerprint(impact)
	if err != nil {
		return preview, err
	}
	encoder := json.NewEncoder(digest)
	table := sqlbuilder.New().QualIdent(t.SchemaName, t.PhysicalName).Text()
	column := sqlbuilder.New().Ident(c.field.PhysicalName).Text()
	prefix := "SELECT id, " + column + " FROM " + table
	suffix := fmt.Sprintf(" ORDER BY id LIMIT %d", conversionBatch)
	var previous *uuid.UUID
	var lostSamples []api.FieldConversionSample
	var duplicate bool
	unique := make(map[[sha256.Size]byte]bool)

	for {
		query, args := prefix+suffix, []any{pgx.QueryExecModeDescribeExec}
		if previous != nil {
			query, args = prefix+" WHERE id > $1"+suffix, append(args, *previous)
		}
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return preview, fmt.Errorf("tables: read values for conversion: %w", err)
		}
		var staged [][]any
		count := 0
		for rows.Next() {
			var id uuid.UUID
			var stored any
			if err := rows.Scan(&id, &stored); err != nil {
				rows.Close()
				return preview, fmt.Errorf("tables: scan record for conversion: %w", err)
			}
			previous = &id
			count++
			before, err := c.from.Decode(c.field.Options, stored)
			if err != nil {
				rows.Close()
				return preview, fmt.Errorf("tables: decode value for conversion: %w", err)
			}
			if err := encoder.Encode([]any{id, before}); err != nil {
				rows.Close()
				return preview, fmt.Errorf("tables: fingerprint record value: %w", err)
			}
			if fieldtypes.IsNull(before) {
				preview.EmptyRows++
				continue
			}
			after, err := c.convert(before)
			if err != nil {
				rows.Close()
				return preview, fmt.Errorf("tables: convert record value: %w", err)
			}
			if fieldtypes.IsNull(after) {
				preview.LossyRows++
				if len(lostSamples) < 5 {
					lostSamples = append(lostSamples, api.FieldConversionSample{RecordID: id, Before: c.display(before, c.field.Type)})
				}
				continue
			}
			preview.ConvertedRows++
			if len(preview.Samples) < 5 {
				preview.Samples = append(preview.Samples, api.FieldConversionSample{
					RecordID: id, Before: c.display(before, c.field.Type), After: c.display(after, c.to.ID()),
				})
			}
			if c.field.Unique && !duplicate {
				key := sha256.Sum256(after)
				duplicate = unique[key]
				unique[key] = true
			}
			if len(stage) > 0 {
				param, err := c.stageParam(after)
				if err != nil {
					rows.Close()
					return preview, fmt.Errorf("tables: prepare converted value: %w", err)
				}
				staged = append(staged, []any{id, param})
			}
		}
		if err := rows.Err(); err != nil {
			return preview, fmt.Errorf("tables: scan values for conversion: %w", err)
		}
		if len(staged) > 0 {
			if _, err := tx.CopyFrom(ctx, stage, []string{"id", "value"}, pgx.CopyFromRows(staged)); err != nil {
				return preview, fmt.Errorf("tables: copy converted values: %w", err)
			}
		}
		if count < conversionBatch {
			break
		}
	}
	preview.Samples = append(preview.Samples, lostSamples...)
	preview.Token = hex.EncodeToString(digest.Sum(nil))
	if blocked != "" {
		preview.BlockedReason = blocked
	}
	switch {
	case preview.BlockedReason != "":
	case c.field.Required && (!supportsRequired(c.to) || preview.LossyRows > 0):
		preview.BlockedReason = "Turn off the required rule before converting this field."
	case c.field.Unique && (!supportsUnique(c.to) || duplicate):
		preview.BlockedReason = "Turn off the unique rule or resolve the duplicates before converting this field."
	}
	return preview, nil
}

func (c conversion) stageParam(value json.RawMessage) (any, error) {
	if c.to.ID() == fieldtypes.Number && numberFormat(c.options) != fieldtypes.FormatInteger {
		// COPY uses binary parameters. Ordinary writes send decimal strings.
		var numeric pgtype.Numeric
		return &numeric, numeric.Scan(string(value))
	}
	return c.to.Param(c.options, value)
}

func (c conversion) apply(ctx context.Context, tx pgx.Tx, t Table, stage pgx.Identifier, newDefault json.RawMessage) error {
	table := sqlbuilder.New().QualIdent(t.SchemaName, t.PhysicalName).Text()
	column := sqlbuilder.New().Ident(c.field.PhysicalName).Text()
	temp := sqlbuilder.New().Ident("_" + strings.ReplaceAll(c.field.ID.String(), "-", "")).Text()
	stmts := []string{
		"ALTER TABLE " + table + " ADD COLUMN " + temp + " " + c.to.ColumnDefinition(c.options),
		"UPDATE " + table + " AS record SET " + temp + " = stage.value FROM " + stage.Sanitize() + " AS stage WHERE record.id = stage.id",
		"ALTER TABLE " + table + " DROP COLUMN " + column,
		"ALTER TABLE " + table + " RENAME COLUMN " + temp + " TO " + column,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("tables: apply field conversion: %w", err)
		}
	}
	if c.field.Unique {
		if err := createUniqueIndex(ctx, tx, t, c.field.ID, c.field.PhysicalName); err != nil {
			return err
		}
	}
	var dbDefault any
	if !fieldtypes.IsNull(newDefault) {
		dbDefault = []byte(newDefault)
	}
	if _, err := tx.Exec(ctx, `UPDATE deskdb.fields SET type = $2, options = $3, default_value = $4 WHERE id = $1`,
		c.field.ID, string(c.to.ID()), c.options, dbDefault); err != nil {
		return fmt.Errorf("tables: save converted field: %w", err)
	}
	return nil
}
