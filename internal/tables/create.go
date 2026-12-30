package tables

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/bases"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/naming"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// CreateTx creates a table inside a transaction. It is what a new base calls
// to get its first table.
func (s *Service) CreateTx(ctx context.Context, tx pgx.Tx, seed bases.TableSeed) error {
	_, err := s.createTx(ctx, tx, seed.ID, seed.BaseID, seed.WorkspaceID, seed.SchemaName, seed.Name)
	return err
}

// createTx does the work of creating a table. The caller has checked access.
func (s *Service) createTx(ctx context.Context, tx pgx.Tx, tableID, baseID, workspaceID uuid.UUID, schemaName, rawName string) (Table, error) {
	return s.createWithFieldsTx(ctx, tx, tableID, baseID, workspaceID, schemaName, rawName, s.startFields())
}

func (s *Service) createWithFieldsTx(ctx context.Context, tx pgx.Tx, tableID, baseID, workspaceID uuid.UUID, schemaName, rawName string, initial []NewField) (Table, error) {
	return s.createTableTx(ctx, tx, tableID, baseID, workspaceID, schemaName, rawName, initial, true, standardStorage())
}

// createTableTx creates a table and its first fields. Without defaultView the
// table gets no view of its own yet: a template import adds the views of the
// template once the fields are there, since a view is checked against them.
//
// storage is the table's storage; a time series names its time and series
// fields among initial, by id.
func (s *Service) createTableTx(ctx context.Context, tx pgx.Tx, tableID, baseID, workspaceID uuid.UUID, schemaName, rawName string, initial []NewField, defaultView bool, storage Storage) (Table, error) {
	name, err := naming.Clean(rawName)
	if err != nil {
		return Table{}, err
	}

	physical := naming.TableName()

	var ordinal int
	if err := tx.QueryRow(ctx,
		`SELECT COALESCE(MAX(ordinal), -1) + 1 FROM deskdb.tables WHERE base_id = $1`, baseID).Scan(&ordinal); err != nil {
		return Table{}, fmt.Errorf("tables: next ordinal: %w", err)
	}

	table := Table{
		ID: tableID, BaseID: baseID, WorkspaceID: workspaceID, SchemaName: schemaName,
		PhysicalName: physical, Name: name, Ordinal: ordinal, Storage: storage,
	}
	if err := tx.QueryRow(ctx, `
		INSERT INTO deskdb.tables (id, base_id, physical_name, name, ordinal)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING created_at`, tableID, baseID, physical, name, ordinal).Scan(&table.CreatedAt); err != nil {
		return Table{}, fmt.Errorf("tables: create: %w", err)
	}
	table.CreatedAt = table.CreatedAt.UTC()

	if err := s.CreatePhysicalTx(ctx, tx, table, ""); err != nil {
		return Table{}, err
	}
	if err := addTouchTrigger(ctx, tx, schemaName, physical); err != nil {
		return Table{}, err
	}

	fields := []Field{}
	for _, seed := range initial {
		if fields, err = s.addFieldTx(ctx, tx, table, fields, seed); err != nil {
			return Table{}, err
		}
	}
	table.Fields = fields
	if table.IsTimeSeries() && storageComplete(table) {
		if err := s.finishTimeSeriesTx(ctx, tx, table); err != nil {
			return Table{}, err
		}
		if table.Fields, err = loadFields(ctx, tx, table.ID); err != nil {
			return Table{}, err
		}
	}
	if defaultView && s.views != nil {
		if err := s.views.CreateDefaultTx(ctx, tx, tableID); err != nil {
			return Table{}, err
		}
	}
	return table, nil
}

// NewField describes a field to add.
type NewField struct {
	ID           uuid.UUID
	Name         string
	Description  string
	Type         fieldtypes.ID
	Options      json.RawMessage
	IsPrimary    bool
	Required     bool
	Unique       bool
	DefaultValue json.RawMessage
	// PersonalData marks the new field as personal data; NotPersonal marks a
	// computed field that reads personal data as not personal itself.
	PersonalData bool
	NotPersonal  bool
}

// startFields lists the fields a new table starts with.
func (s *Service) startFields() []NewField {
	status, ok := s.types.Get(fieldtypes.SingleSelect)
	if !ok {
		panic("fieldtypes: single select is not registered")
	}
	statusOptions, err := status.ValidateOptions(json.RawMessage(`{"options":[
		{"name":"To do","color":"#a3a3a3"},
		{"name":"In progress","color":"#3b82f6"},
		{"name":"Done","color":"#22c55e"}]}`))
	if err != nil {
		panic("fieldtypes: default options were refused: " + err.Error())
	}
	return []NewField{
		{ID: kernel.NewID(), Name: "Name", Type: fieldtypes.Text, IsPrimary: true},
		{ID: kernel.NewID(), Name: "Notes", Type: fieldtypes.LongText},
		{ID: kernel.NewID(), Name: "Status", Type: fieldtypes.SingleSelect, Options: statusOptions},
		{ID: kernel.NewID(), Name: "Created", Type: fieldtypes.CreatedTime},
		{ID: kernel.NewID(), Name: "Last modified", Type: fieldtypes.LastModifiedTime},
	}
}

// Create adds a table to a base.
func (s *Service) Create(ctx context.Context, actor auth.Actor, baseID uuid.UUID, rawName string) (api.Table, error) {
	return s.CreateWithStorage(ctx, actor, baseID, rawName, nil)
}

// CreateWithStorage adds a table to a base with the storage asked for; nil
// or kind standard is an ordinary table (M7-D07).
func (s *Service) CreateWithStorage(ctx context.Context, actor auth.Actor, baseID uuid.UUID, rawName string, storage *api.NewTableStorage) (api.Table, error) {
	initial, st := s.startFields(), standardStorage()
	if storage != nil && storage.Kind == string(StorageTimeSeries) {
		var err error
		if initial, st, err = s.timeSeriesFields(*storage); err != nil {
			return api.Table{}, err
		}
	} else if storage != nil && storage.Kind != "" && storage.Kind != string(StorageStandard) {
		return api.Table{}, kernel.Invalid("A new table is standard or a time series.")
	}
	return s.createTable(ctx, actor, baseID, rawName, nil,
		func(tx pgx.Tx, tableID, workspaceID uuid.UUID, schemaName string) (Table, error) {
			return s.createTableTx(ctx, tx, tableID, baseID, workspaceID, schemaName, rawName, initial, true, st)
		})
}

// createTable runs the steps every way of making a table shares: the right
// to change the base's structure, one transaction, the audit entry and the
// event. build makes the table and its fields inside the transaction.
func (s *Service) createTable(ctx context.Context, actor auth.Actor, baseID uuid.UUID, rawName string, details map[string]any,
	build func(tx pgx.Tx, tableID, workspaceID uuid.UUID, schemaName string) (Table, error)) (api.Table, error) {
	workspaceID := mustWorkspace(ctx, s.pool, baseID)
	if workspaceID == uuid.Nil {
		return api.Table{}, kernel.NotFound("base")
	}
	if _, err := s.authorizeBase(ctx, s.pool, actor, workspaceID, baseID, authz.ActionSchemaEdit, true); err != nil {
		return api.Table{}, err
	}
	tableID := kernel.NewID()
	var out Table
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var schemaName string
		var workspaceID uuid.UUID
		err := tx.QueryRow(ctx,
			`SELECT workspace_id, schema_name FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL`, baseID).
			Scan(&workspaceID, &schemaName)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.NotFound("base")
		}
		if err != nil {
			return fmt.Errorf("tables: read base: %w", err)
		}
		if _, err := s.authorizeBase(ctx, tx, actor, workspaceID, baseID, authz.ActionSchemaEdit, true); err != nil {
			return err
		}
		if out, err = build(tx, tableID, workspaceID, schemaName); err != nil {
			return err
		}
		return noteNewTable(ctx, tx, actor, out, rawName, details)
	})
	if err != nil {
		return api.Table{}, err
	}
	s.timeSeriesCommitted(ctx, out)
	return s.fullAPI(ctx, out, actor.UserID)
}

// noteNewTable records a table that somebody made: the audit entries and the
// event.
func noteNewTable(ctx context.Context, tx pgx.Tx, actor auth.Actor, out Table, rawName string, details map[string]any) error {
	workspaceID, baseID, tableID := out.WorkspaceID, out.BaseID, out.ID
	auditDetails := map[string]any{"name": rawName, "baseId": baseID.String()}
	for k, v := range details {
		auditDetails[k] = v
	}
	if err := audit.Add(ctx, tx, audit.Entry{
		WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: audit.TableCreate,
		ObjectType: "table", ObjectID: tableID.String(),
		IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
		Details: auditDetails,
	}); err != nil {
		return err
	}
	if st := out.Storage; out.IsTimeSeries() {
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: audit.TableStorageCreated,
			ObjectType: "table", ObjectID: tableID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{
				"kind": string(st.Kind), "timeFieldId": st.TimeFieldID, "seriesFieldIds": st.SeriesFieldIDs,
				"partitionWidth": st.PartitionWidth, "historyPerRecord": st.HistoryPerRecord, "dedupe": st.Dedupe,
			},
		}); err != nil {
			return err
		}
	}
	return outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: workspaceID, Topic: outbox.TopicBase, Key: baseID, Name: outbox.EventBaseChanged,
	})
}
