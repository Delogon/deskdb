package transfer

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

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
	maxRowErrors = 100
	// exportPage is how many records an export reads at a time: the export
	// streams page after page to the writer and keeps none of them (M7-D08).
	exportPage = 500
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
		Suggestions:      s.suggest(ctx, actor, t, src, cols, time.Now()), // M7-D17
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
	id       uuid.UUID // set when the import fills a hierarchy (M7-D17)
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
	// M7-D17: a time series is a new table; the rest of the import runs on it.
	if plan.TimeSeries != nil {
		return s.importAsTimeSeries(ctx, actor, tableID, data, opts, plan, src)
	}
	if err := checkHierarchyPlan(plan, src); err != nil {
		return api.ImportResult{}, err
	}
	shape, err := validatePlan(plan, src)
	if err != nil {
		return api.ImportResult{}, err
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
		t, err := s.lockImportTable(ctx, tx, actor, tableID, plan.Mode, shape)
		if err != nil {
			return err
		}
		members, err := s.workspaces.MembersOf(ctx, t.WorkspaceID)
		if err != nil {
			return err
		}
		t, mappings, createdFields, err := s.resolveMappings(ctx, tx, actor, t, plan, src, shape.activeCount)
		if err != nil {
			return err
		}
		// M7-D17: the self-link marked as a hierarchy that holds the parents.
		var hierField uuid.UUID
		if plan.Hierarchy != nil {
			var hf api.Field
			if t, hf, err = s.addHierarchyField(ctx, tx, actor, t, plan.Hierarchy); err != nil {
				return err
			}
			hierField = hf.ID
			createdFields = append(createdFields, hf)
		}
		matchField, existingByKey, err := s.checkMatchField(ctx, tx, t, plan, mappings)
		if err != nil {
			return err
		}

		// Parse and validate every data row before mutating records.
		validRows, rowErrors, skipped := prepareRows(rowPrep{
			t: t, src: src, plan: plan, mappings: mappings, matchField: matchField,
			existingByKey: existingByKey, members: members,
			fieldType: s.tables.FieldType, writable: func(f tables.Field) bool { return s.fieldWritable(t, f) },
		})

		// M7-D17: resolve the parents among the rows that will be written.
		var missing []api.ImportRowError
		missingCount := 0
		var parentOf []int
		if plan.Hierarchy != nil {
			var loopErr *api.ImportRowError
			parentOf, missing, missingCount, loopErr = resolveHierarchy(src, plan.Hierarchy, validRows, firstDataRow(src))
			if loopErr != nil {
				result = api.ImportResult{Applied: false, Skipped: len(src.Rows), Errors: append(rowErrors, *loopErr)}
				return errImportAborted
			}
			for i := range validRows {
				validRows[i].id = kernel.NewID()
			}
		}

		if len(rowErrors) > 0 && !plan.SkipInvalid {
			result = api.ImportResult{Applied: false, Skipped: len(src.Rows), Errors: rowErrors}
			return errImportAborted
		}

		created, updated, deleted, err := s.writeRows(ctx, tx, actor, t, plan.Mode, validRows, existingByKey)
		if err != nil {
			return err
		}
		if hierField != uuid.Nil {
			if err := s.writeParents(ctx, tx, actor, t, hierField, validRows, parentOf); err != nil {
				return err
			}
		}

		if err := audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: audit.RecordsImport,
			ObjectType: "table", ObjectID: t.ID.String(),
			Details: map[string]any{
				"table": t.Name, "mode": plan.Mode, "file": opts.Filename,
				"created": created, "updated": updated, "deleted": deleted,
				"skipped": skipped, "createdFields": len(createdFields),
			},
		}); err != nil {
			return err
		}
		result = api.ImportResult{
			Applied:        true,
			Created:        created,
			Updated:        updated,
			Deleted:        deleted,
			Skipped:        skipped,
			CreatedFields:  createdFields,
			Errors:         rowErrors,
			MissingParents: missing, MissingParentCount: missingCount,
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
