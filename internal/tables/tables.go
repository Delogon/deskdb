// Package tables manages tables and their fields, and turns them into real
// PostgreSQL tables and columns.
//
// Every change to a table's structure runs in one transaction together with
// the change to our metadata. PostgreSQL can roll back DDL, so a crash never
// leaves a column without its field or the other way round.
package tables

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/detect"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/naming"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/secrets"
)

// systemColumnType names the system column a system field shows.
var systemColumnType = map[fieldtypes.ID]string{
	fieldtypes.CreatedTime:      ColCreatedAt,
	fieldtypes.LastModifiedTime: ColUpdatedAt,
	fieldtypes.CreatedBy:        ColCreatedBy,
	fieldtypes.LastModifiedBy:   ColUpdatedBy,
}

// maxFields bounds the columns of one table.
const maxFields = 300

// Table is a table with its base's workspace and schema.
type Table struct {
	ID           uuid.UUID
	BaseID       uuid.UUID
	WorkspaceID  uuid.UUID
	SchemaName   string
	PhysicalName string
	Name         string
	Ordinal      int
	CreatedAt    time.Time
	// PersonalData marks every field of the table as personal data, also
	// those added later (M6-A19).
	PersonalData bool
	// Storage is the table's storage kind and its settings (M7); always set.
	Storage Storage
	// WriteBlock is set while a job rewrites the table (M7 wave 3); nil:
	// writable. See CheckWritable.
	WriteBlock *WriteBlock
	// Fields holds the live fields in display order, when they were loaded.
	// A table loaded for a member (Get, GetWithSchemaLock,
	// GetForMetadataUpdate) holds only the fields the member may see.
	Fields []Field
	// Access is how granular permissions narrow the member who loaded the
	// table, or nil when nothing narrows them.
	Access *Access
	// everyField holds every live field when Fields leaves some out.
	everyField []Field
}

// Field is one column of a table.
type Field struct {
	ID           uuid.UUID
	TableID      uuid.UUID
	Name         string
	Description  string
	Type         fieldtypes.ID
	PhysicalName string
	Options      json.RawMessage
	Ordinal      int
	IsPrimary    bool
	Required     bool
	Unique       bool
	DefaultValue json.RawMessage
	// PersonalData is the field's own flag; PersonalHandling is what a member
	// without the permission gets instead of the value (only "hidden" is in
	// use). NotPersonal marks a computed field that reads personal data and
	// is not personal itself, by decision of an owner or admin (M6-A19). The
	// effective answer is Access.IsPersonal, which also follows the table's
	// flag and what the field reads.
	PersonalData     bool
	PersonalHandling string
	NotPersonal      bool
	// Conversion is the background type conversion that is running on the
	// field, or nil.
	Conversion *api.FieldConversionProgress
}

// handlingForAPI is the handling to tell a client: only a flagged field has
// one.
func (f Field) handlingForAPI() string {
	if !f.PersonalData {
		return ""
	}
	return f.PersonalHandling
}

// Views creates the first view of a new table. The views module provides it.
type Views interface {
	CreateDefaultTx(ctx context.Context, tx pgx.Tx, tableID uuid.UUID) error
	List(ctx context.Context, q db.Querier, tableID, userID uuid.UUID) ([]api.View, error)
	// DuplicateTx copies a table's views onto a duplicate of the table,
	// rewriting the field ids in their configuration through ids.
	DuplicateTx(ctx context.Context, tx pgx.Tx, sourceTableID, tableID uuid.UUID, ids CopyIDs, viewerID uuid.UUID) error
	// ImportTx installs the shared views of a template on a table that was
	// created in tx, remapped through ids and checked against its fields.
	ImportTx(ctx context.Context, tx pgx.Tx, t Table, defs []api.TemplateView, ids CopyIDs) error
}

// RecordBatch holds records to create in one table.
type RecordBatch struct {
	Table  Table
	Inputs []api.RecordInput
}

// RecordStore reads and writes the records of a table inside a transaction
// the caller runs. The records module provides it; a template import that
// carries records and a template export need it.
type RecordStore interface {
	// CreateBatchesTx inserts every batch's rows before writing any links.
	CreateBatchesTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, batches []RecordBatch) (int, error)
	// RowsTx returns every record of the table in tx, decoded.
	RowsTx(ctx context.Context, tx pgx.Tx, t Table) ([]api.Record, error)
}

// Service manages tables and fields.
type Service struct {
	pool        *pgxpool.Pool
	authz       *authz.Service
	types       *fieldtypes.Registry
	views       Views
	pages       Pages
	attachments AttachmentCopier
	records     RecordStore
	background  backgroundConversion
	// relationCreator adds missing records for a conversion into a link (M8-P17).
	relationCreator RecordCreator
	// pseudonyms holds the instance key that pseudonym codes derive from
	// (M6-A20). Nil without a secret key: a pseudonym field stays hidden.
	pseudonyms *secrets.Keyring
	// storageHooks run before a column or table is dropped (M6-A15).
	storageHooks []StorageHook
	// busyHooks run while a change waits for a table (WhenFree).
	busyHooks []BusyHook
	// indexes drops the managed indexes of a field that goes away or changes
	// type (M7-D02).
	indexes FieldIndexes
	// storage makes the partitioned parent and the indexes of a time series
	// (M7-D07).
	storage TimeSeriesHook
	// sizer says whether a table is too large to copy its records.
	sizer Sizer
	// writeBlockText words the refusal of a write to a blocked table.
	writeBlockText WriteBlockText
	// summaryHook is told when a source table or one of its fields goes away
	// (M7-D14).
	summaryHook SummaryHook
	// reader reads cells as the import does (M8-P18).
	reader detect.FieldTypeReader
}

// Options are the services and limits tables works with that need no tables
// service of their own.
type Options struct {
	// TimeSeries makes the partitioned parent and the indexes of a time
	// series (M7-D07).
	TimeSeries TimeSeriesHook
	// BackfillThreshold is the row count above which a conversion runs in
	// the background. Below 1: DefaultBackfillThreshold.
	BackfillThreshold int
	// Pseudonyms is the instance key that pseudonym codes derive from
	// (M6-A20). Nil when no secret key is configured: then a field whose
	// handling is pseudonym stays hidden.
	Pseudonyms *secrets.Keyring
}

// New creates the service. views may be set later with SetViews.
func New(pool *pgxpool.Pool, authzSvc *authz.Service, types *fieldtypes.Registry, opts Options) *Service {
	threshold := int64(opts.BackfillThreshold)
	if threshold < 1 {
		threshold = DefaultBackfillThreshold
	}
	return &Service{
		pool: pool, authz: authzSvc, types: types, storage: opts.TimeSeries, pseudonyms: opts.Pseudonyms,
		background: backgroundConversion{threshold: threshold},
	}
}

// SetViews wires the views module. It and SetRecordStore are setters because
// views and records are built on tables.
func (s *Service) SetViews(views Views) { s.views = views }

// SetRecordStore wires the records module. Without it a template export holds
// no records and a template import stores none.
func (s *Service) SetRecordStore(records RecordStore) { s.records = records }

const tableColumns = `t.id, t.base_id, b.workspace_id, b.schema_name, t.physical_name, t.name, t.ordinal, t.created_at, t.personal_data,
	t.storage_kind, t.time_field_id, t.series_field_ids, coalesce(t.partition_width, ''), t.history_per_record, t.dedupe,
	t.retention_days, t.summary_of, t.write_block`

// liveTable joins a table to its base and hides anything in the trash.
const liveTable = ` FROM deskdb.tables t
	JOIN deskdb.bases b ON b.id = t.base_id
	WHERE t.deleted_at IS NULL AND b.deleted_at IS NULL`

func scanTable(sc pgx.Row) (Table, error) {
	var t Table
	var kind string
	var block []byte
	st := &t.Storage
	err := sc.Scan(&t.ID, &t.BaseID, &t.WorkspaceID, &t.SchemaName, &t.PhysicalName, &t.Name,
		&t.Ordinal, &t.CreatedAt, &t.PersonalData,
		&kind, &st.TimeFieldID, &st.SeriesFieldIDs, &st.PartitionWidth, &st.HistoryPerRecord, &st.Dedupe,
		&st.RetentionDays, &st.SummaryOf, &block)
	if errors.Is(err, pgx.ErrNoRows) {
		return Table{}, kernel.NotFound("table")
	}
	if err != nil {
		return Table{}, fmt.Errorf("tables: read table: %w", err)
	}
	// Timestamps are sent in UTC, whatever zone the server runs in.
	t.CreatedAt = t.CreatedAt.UTC()
	if t.WriteBlock, err = scanWriteBlock(block); err != nil {
		return Table{}, err
	}
	st.Kind = StorageKind(kind)
	if st.Kind == StorageStandard {
		// A standard table has its kind and nothing else.
		t.Storage = standardStorage()
	}
	return t, nil
}

const fieldColumns = `id, table_id, name, description, type, physical_name, options, ordinal, is_primary, is_required, is_unique, default_value, personal_data, personal_handling, not_personal`

func scanField(sc pgx.Row) (Field, error) {
	return scanFieldWith(sc)
}

// scanFieldWith scans a field followed by extra columns of the same row.
func scanFieldWith(sc pgx.Row, extra ...any) (Field, error) {
	var f Field
	var typ string
	err := sc.Scan(append([]any{
		&f.ID, &f.TableID, &f.Name, &f.Description, &typ, &f.PhysicalName, &f.Options,
		&f.Ordinal, &f.IsPrimary, &f.Required, &f.Unique, &f.DefaultValue,
		&f.PersonalData, &f.PersonalHandling, &f.NotPersonal,
	}, extra...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Field{}, kernel.NotFound("field")
	}
	if err != nil {
		return Field{}, fmt.Errorf("tables: read field: %w", err)
	}
	f.Type = fieldtypes.ID(typ)
	return f, nil
}

func loadFields(ctx context.Context, q db.Querier, tableID uuid.UUID) ([]Field, error) {
	return loadFieldsOf(ctx, q, []uuid.UUID{tableID})
}

// loadFieldsOf reads the live fields of the tables, each table's in display
// order.
func loadFieldsOf(ctx context.Context, q db.Querier, tableIDs []uuid.UUID) ([]Field, error) {
	rows, err := q.Query(ctx, `
		SELECT `+fieldColumns+` FROM deskdb.fields
		WHERE table_id = ANY($1) AND deleted_at IS NULL
		ORDER BY ordinal, id`, tableIDs)
	if err != nil {
		return nil, fmt.Errorf("tables: read fields: %w", err)
	}
	defer rows.Close()

	fields := make([]Field, 0, 16)
	for rows.Next() {
		f, err := scanField(rows)
		if err != nil {
			return nil, err
		}
		fields = append(fields, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return withConversions(ctx, q, tableIDs, fields)
}

// Load returns a table and its live fields, in display order. It checks
// nothing about who asks; callers that serve a request must check membership
// of table.WorkspaceID themselves.
func (s *Service) Load(ctx context.Context, tableID uuid.UUID) (Table, error) {
	return loadTable(ctx, s.pool, tableID, "")
}

func loadTable(ctx context.Context, q db.Querier, tableID uuid.UUID, lock string) (Table, error) {
	if lock != "" {
		if err := refuseWhileRestoring(ctx, q, tableID); err != nil {
			return Table{}, err
		}
	}
	t, err := scanTable(q.QueryRow(ctx, `SELECT `+tableColumns+liveTable+` AND t.id = $1`+lock, tableID))
	if err != nil {
		return Table{}, err
	}
	t.Fields, err = loadFields(ctx, q, tableID)
	return t, err
}

// GetWithSchemaLock takes a shared metadata lock before loading the fields so
// record reads and writes can use the same schema throughout the transaction.
// The actor's role must allow the action.
func (s *Service) GetWithSchemaLock(ctx context.Context, tx pgx.Tx, actor auth.Actor, tableID uuid.UUID, action authz.Action) (Table, error) {
	t, err := s.LoadWithSchemaLock(ctx, tx, tableID)
	if err != nil {
		return Table{}, err
	}
	return s.authorize(ctx, tx, actor, t, action)
}

// LoadWithSchemaLock takes the shared metadata lock for an already authorized caller.
func (s *Service) LoadWithSchemaLock(ctx context.Context, tx pgx.Tx, tableID uuid.UUID) (Table, error) {
	return loadTable(ctx, tx, tableID, " FOR SHARE OF t")
}

// LockTablesWithFields takes the shared metadata lock on the live tables of
// a base, as LoadWithSchemaLock does for one table, and returns them in the
// order of List, with their live fields. It checks nothing about who asks;
// callers that serve a request must check membership of the tables'
// WorkspaceID themselves.
func (s *Service) LockTablesWithFields(ctx context.Context, tx pgx.Tx, baseID uuid.UUID) ([]Table, error) {
	return tablesWithFields(ctx, tx, baseID, " FOR SHARE OF t")
}

// TablesWithFields is LockTablesWithFields without the lock, for a reader that
// can live with a schema change a moment later.
func (s *Service) TablesWithFields(ctx context.Context, q db.Querier, baseID uuid.UUID) ([]Table, error) {
	return tablesWithFields(ctx, q, baseID, "")
}

func tablesWithFields(ctx context.Context, q db.Querier, baseID uuid.UUID, lock string) ([]Table, error) {
	rows, err := q.Query(ctx, `SELECT `+tableColumns+liveTable+`
		AND t.base_id = $1 ORDER BY t.ordinal, t.created_at, t.id`+lock, baseID)
	if err != nil {
		return nil, fmt.Errorf("tables: list base: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Table, error) { return scanTable(r) })
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, len(out))
	for i, t := range out {
		ids[i] = t.ID
	}
	fields, err := loadFieldsOf(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	byTable := make(map[uuid.UUID][]Field, len(out))
	for _, f := range fields {
		byTable[f.TableID] = append(byTable[f.TableID], f)
	}
	for i := range out {
		out[i].Fields = byTable[out[i].ID]
		if out[i].Fields == nil {
			out[i].Fields = []Field{}
		}
	}
	return out, nil
}

// GetForMetadataUpdate serializes edits that change a table's metadata. The
// actor's role must allow the action.
func (s *Service) GetForMetadataUpdate(ctx context.Context, tx pgx.Tx, actor auth.Actor, tableID uuid.UUID, action authz.Action) (Table, error) {
	t, err := loadTable(ctx, tx, tableID, " FOR NO KEY UPDATE OF t")
	if err != nil {
		return Table{}, err
	}
	return s.authorize(ctx, tx, actor, t, action)
}

// Get returns a table for a member of its workspace whose role allows the
// action, with the fields the member may see.
func (s *Service) Get(ctx context.Context, actor auth.Actor, tableID uuid.UUID, action authz.Action) (Table, error) {
	t, err := s.Load(ctx, tableID)
	if err != nil {
		return Table{}, err
	}
	return s.authorize(ctx, s.pool, actor, t, action)
}

// fieldsToAPI converts fields to their wire form. Options are decoded so the client
// receives them as a plain object.
func (s *Service) fieldsToAPI(fields []Field) []api.Field {
	return s.fieldsToAPIFor(nil, fields)
}

// fieldsToAPIFor converts fields for a member the Access narrows: a field
// the member may only read is marked read-only, with the access that makes
// it so.
func (s *Service) fieldsToAPIFor(a *Access, fields []Field) []api.Field {
	out := make([]api.Field, 0, len(fields))
	for _, f := range fields {
		var options any
		if len(f.Options) > 0 {
			_ = kernel.Unmarshal(f.Options, &options)
		}
		if options == nil {
			options = map[string]any{}
		}
		link, lookup := linkOptions(f), lookupOptions(f)
		if f.NotPersonal && !a.SeesPersonal() {
			// The result is shown, what it reads is not: its settings would
			// name the personal fields.
			kept := map[string]any{}
			if m, ok := options.(map[string]any); ok {
				for _, key := range []string{"resultType", "derived"} {
					if v, ok := m[key]; ok {
						kept[key] = v
					}
				}
			}
			options, link, lookup = kept, nil, nil
		}
		var defaultValue any
		if len(f.DefaultValue) > 0 && !fieldtypes.IsNull(f.DefaultValue) {
			_ = kernel.Unmarshal(f.DefaultValue, &defaultValue)
		}
		var targetNames []string
		for _, target := range conversionTargets(f.Type) {
			targetNames = append(targetNames, string(target))
		}
		typ := s.mustType(f.Type)
		var operators []string
		available, sortable := fieldtypes.OperatorsOf(typ, f.Options), fieldtypes.SortableWith(typ, f.Options)
		if handling := a.Handling(f.ID); handling != "" {
			// A reduced form allows little (M6-A20): see access_reduce.go.
			available, sortable = reducedOperators(handling), false
		}
		for _, operator := range available {
			operators = append(operators, string(operator))
		}

		out = append(out, api.Field{
			ID: f.ID, TableID: f.TableID, Name: f.Name, Type: string(f.Type),
			Options: options, Link: link, Lookup: lookup, Ordinal: f.Ordinal, IsPrimary: f.IsPrimary,
			ReadOnly: f.IsReadOnly() || !a.FieldWritable(f.ID), Access: fieldAccessOf(a, f.ID), Description: f.Description,
			Required: f.Required, Unique: f.Unique, DefaultValue: defaultValue,
			ConversionTargets: targetNames, Sortable: sortable, FilterOperators: operators,
			Virtual: typ.Virtual(), Conversion: f.Conversion,
			PersonalData: f.PersonalData, Personal: f.PersonalData || a.IsPersonal(f.ID),
			PersonalAccess: a.Personal(f.ID), NotPersonal: f.NotPersonal, PersonalHandling: f.handlingForAPI(),
		})
	}
	return out
}

func lookupOptions(f Field) *api.LookupFieldOptions {
	if f.Type != fieldtypes.Lookup {
		return nil
	}
	var cfg api.LookupFieldOptions
	if err := kernel.Unmarshal(f.Options, &cfg); err != nil {
		return nil
	}
	return &cfg
}

// linkOptions is the typed configuration of a link field, and nil for every
// other type. A link to its own table is reported as a self-link.
func linkOptions(f Field) *api.LinkFieldOptions {
	if f.Type != fieldtypes.Link {
		return nil
	}
	var cfg api.LinkFieldOptions
	if err := kernel.Unmarshal(f.Options, &cfg); err != nil {
		return nil
	}
	cfg.SelfLink = cfg.TargetTableID == f.TableID
	return &cfg
}

// HasColumn reports whether the field owns a column of the table in
// PostgreSQL. A system field shows a column every table already has, and a
// link keeps its values in the links table, so neither one has a column of its
// own to read or write.
func (f Field) HasColumn() bool { return f.PhysicalName != "" }

// IsDerived reports a field whose value comes from linked records: a lookup, a
// rollup, or a formula that reads one. It has no SQL expression over the
// record's own row, so it cannot be sorted, filtered, grouped or summarised.
func (f Field) IsDerived() bool { return fieldtypes.IsDerived(f.Type, f.Options) }

// IsReadOnly reports a field whose values come from the database or the
// server, never from a client. An attachment is read-only to a record write
// only: a client sets it by an upload.
func (f Field) IsReadOnly() bool {
	typ, ok := fieldtypes.Builtin(f.Type)
	return ok && typ.ReadOnly() && !typ.SetByUpload()
}

// ValidateMembers checks that every user id belongs to the workspace.
func (s *Service) ValidateMembers(ctx context.Context, q db.Querier, workspaceID uuid.UUID, userIDs []uuid.UUID) error {
	if len(userIDs) == 0 {
		return nil
	}
	pairs := make([]authz.Membership, 0, len(userIDs))
	seen := make(map[uuid.UUID]bool, len(userIDs))
	for _, uid := range userIDs {
		if seen[uid] {
			continue
		}
		seen[uid] = true
		pairs = append(pairs, authz.Membership{WorkspaceID: workspaceID, UserID: uid})
	}
	present, err := authz.New(q).Members(ctx, pairs)
	if err != nil {
		return err
	}
	for _, p := range pairs {
		if !present[p] {
			return kernel.Invalid("Choose a member of this workspace.")
		}
	}
	return nil
}

// Field returns the live field with the given id.
func (t Table) Field(id uuid.UUID) (Field, bool) {
	for _, f := range t.Fields {
		if f.ID == id {
			return f, true
		}
	}
	return Field{}, false
}

// FieldType returns the registered type behind a field type id.
func (s *Service) FieldType(id fieldtypes.ID) (fieldtypes.Type, bool) {
	return s.types.Get(id)
}

func (s *Service) fullAPI(ctx context.Context, t Table, userID uuid.UUID) (api.Table, error) {
	res := s.tableToAPI(t)
	if s.views != nil {
		var err error
		if res.Views, err = s.views.List(ctx, s.pool, t.ID, userID); err != nil {
			return api.Table{}, err
		}
	}
	return res, nil
}

// mustWorkspace returns the workspace of a base, or a zero id when the base
// does not exist. A zero id matches no membership, so access is refused.
func mustWorkspace(ctx context.Context, q db.Querier, baseID uuid.UUID) uuid.UUID {
	var workspaceID uuid.UUID
	_ = q.QueryRow(ctx,
		`SELECT workspace_id FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL`, baseID).Scan(&workspaceID)
	return workspaceID
}

func (s *Service) tableToAPI(t Table) api.Table {
	return api.Table{
		ID: t.ID, BaseID: t.BaseID, Name: t.Name, Ordinal: t.Ordinal,
		Fields: s.fieldsToAPIFor(t.Access, t.ListedFields()), CreatedAt: t.CreatedAt,
		PersonalData: t.PersonalData, HiddenPersonalFields: t.Access.HiddenPersonalCount(t),
		Storage: storageToAPI(t.Storage),
	}
}

func summaryToAPI(t Table) api.TableSummary {
	return api.TableSummary{ID: t.ID, BaseID: t.BaseID, Name: t.Name, Ordinal: t.Ordinal, CreatedAt: t.CreatedAt, PersonalData: t.PersonalData,
		StorageKind: string(t.Storage.Kind)}
}

// List returns the tables of a base, in order.
func (s *Service) List(ctx context.Context, actor auth.Actor, baseID uuid.UUID) ([]api.TableSummary, error) {
	workspaceID := mustWorkspace(ctx, s.pool, baseID)
	if workspaceID == uuid.Nil {
		return nil, kernel.NotFound("base")
	}
	access, err := s.authorizeBase(ctx, s.pool, actor, workspaceID, baseID, authz.ActionRead, false)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+tableColumns+liveTable+` AND t.base_id = $1 ORDER BY t.ordinal, t.created_at`, baseID)
	if err != nil {
		return nil, fmt.Errorf("tables: list: %w", err)
	}
	defer rows.Close()

	out := make([]api.TableSummary, 0, 8)
	for rows.Next() {
		t, err := scanTable(rows)
		if err != nil {
			return nil, err
		}
		if access.TableVisible(t.ID) {
			out = append(out, summaryToAPI(t))
		}
	}
	return out, rows.Err()
}

// Rename gives a table a new name.
func (s *Service) Rename(ctx context.Context, actor auth.Actor, tableID uuid.UUID, rawName string) (api.Table, error) {
	name, err := naming.Clean(rawName)
	if err != nil {
		return api.Table{}, err
	}
	var out Table
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, tableID)
		if err != nil {
			return err
		}
		if _, err := s.authorize(ctx, tx, actor, t, authz.ActionSchemaEdit); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE deskdb.tables SET name = $2, updated_at = now() WHERE id = $1`, tableID, name); err != nil {
			return fmt.Errorf("tables: rename: %w", err)
		}
		t.Name = name
		out = t
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: audit.TableRename,
			ObjectType: "table", ObjectID: tableID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{"name": name},
		}); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: t.WorkspaceID, Topic: outbox.TopicBase, Key: t.BaseID, Name: outbox.EventBaseChanged,
		})
	})
	if err != nil {
		return api.Table{}, err
	}
	return s.fullAPI(ctx, out, actor.UserID)
}

// Reorder sets the order of a base's tables. ids must name every live table
// of the base exactly once.
func (s *Service) Reorder(ctx context.Context, actor auth.Actor, baseID uuid.UUID, ids []uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		workspaceID := mustWorkspace(ctx, tx, baseID)
		if _, err := s.authorizeBase(ctx, tx, actor, workspaceID, baseID, authz.ActionSchemaEdit, true); err != nil {
			return err
		}
		if err := reorder(ctx, tx, "deskdb.tables", "base_id", baseID, ids); err != nil {
			return fmt.Errorf("tables: reorder: %w", err)
		}
		if err := audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: audit.TableReorder,
			ObjectType: "base", ObjectID: baseID.String(),
		}); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: workspaceID, Topic: outbox.TopicBase, Key: baseID, Name: outbox.EventBaseChanged,
		})
	})
}

// reorder stores a new order for the rows of a parent. It refuses an order
// that leaves out a row or names one twice.
func reorder(ctx context.Context, tx pgx.Tx, table, parentColumn string, parentID uuid.UUID, ids []uuid.UUID) error {
	rows, err := tx.Query(ctx,
		`SELECT id FROM `+table+` WHERE `+parentColumn+` = $1 AND deleted_at IS NULL`, parentID)
	if err != nil {
		return err
	}
	live := map[uuid.UUID]bool{}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		live[id] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}

	if len(ids) != len(live) {
		return kernel.Invalid("The order must contain every item exactly once.")
	}
	seen := make(map[uuid.UUID]bool, len(ids))
	for i, id := range ids {
		if !live[id] || seen[id] {
			return kernel.Invalid("The order must contain every item exactly once.")
		}
		seen[id] = true
		if _, err := tx.Exec(ctx,
			`UPDATE `+table+` SET ordinal = $3 WHERE id = $1 AND `+parentColumn+` = $2`, id, parentID, i); err != nil {
			return err
		}
	}
	return nil
}

// locked loads a table and locks its metadata row for the transaction. The
// base schema lock comes first, before any row: a dependency crosses tables,
// so a schema change is serialised per base (docs/DEPENDENCIES.md §2), and
// every path takes the locks in this order.
func (s *Service) locked(ctx context.Context, tx pgx.Tx, tableID uuid.UUID) (Table, error) {
	baseID, err := baseOfTable(ctx, tx, tableID)
	if err != nil {
		return Table{}, err
	}
	if err := refuseWhileRestoring(ctx, tx, tableID); err != nil {
		return Table{}, err
	}
	if err := lockBase(ctx, tx, baseID); err != nil {
		return Table{}, err
	}
	t, err := scanTable(tx.QueryRow(ctx,
		`SELECT `+tableColumns+liveTable+` AND t.id = $1 FOR UPDATE OF t`, tableID))
	if err != nil {
		return Table{}, err
	}
	// Changes to a table's structure are serialised per table.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"table:"+tableID.String()); err != nil {
		return Table{}, fmt.Errorf("tables: lock: %w", err)
	}
	t.Fields, err = loadFields(ctx, tx, tableID)
	return t, err
}
