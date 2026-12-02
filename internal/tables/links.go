package tables

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
)

// LinkConfig decodes the options of a link field. Records use it to read the
// table a link points at and the rules that come with it.
func LinkConfig(f Field) (api.LinkFieldOptions, error) {
	var cfg api.LinkFieldOptions
	if err := kernel.Unmarshal(f.Options, &cfg); err != nil {
		return api.LinkFieldOptions{}, fmt.Errorf("tables: read options of link field %s: %w", f.ID, err)
	}
	return cfg, nil
}

// isOneToMany reports a link that keeps each linked record in one list only.
func isOneToMany(cfg api.LinkFieldOptions) bool {
	return cfg.Relation == fieldtypes.RelationOneToMany
}

// qualified names a table in SQL.
func qualified(schemaName, physicalName string) string {
	return sqlbuilder.New().QualIdent(schemaName, physicalName).Text()
}

// isLink reports a link field.
func isLink(id fieldtypes.ID) bool { return id == fieldtypes.Link }

// validateLinkReferences checks the table a link field points at: it must
// exist, be live, and belong to the same base. A link may point at its own
// table, which is a self-link.
//
// The check runs inside the transaction that writes the field, so the table
// cannot be trashed between the check and the write.
func (s *Service) validateLinkReferences(ctx context.Context, q db.Querier, t Table, typ fieldtypes.Type, options json.RawMessage) (json.RawMessage, error) {
	if typ.ID() != fieldtypes.Link {
		return options, nil
	}
	var cfg api.LinkFieldOptions
	if err := kernel.Unmarshal(options, &cfg); err != nil {
		return nil, kernel.Invalid("The link options are not valid.")
	}
	var (
		baseID  uuid.UUID
		trashed bool
	)
	err := q.QueryRow(ctx, `
		SELECT t.base_id, t.deleted_at IS NOT NULL OR b.deleted_at IS NOT NULL
		FROM deskdb.tables t
		JOIN deskdb.bases b ON b.id = t.base_id
		WHERE t.id = $1`, cfg.TargetTableID).Scan(&baseID, &trashed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, kernel.Invalid("The table this field links to does not exist.")
	}
	if err != nil {
		return nil, fmt.Errorf("tables: read linked table: %w", err)
	}
	if baseID != t.BaseID {
		return nil, kernel.Invalid("A link field can only link to a table in the same base.")
	}
	if trashed {
		return nil, kernel.Invalid("The table this field links to is in the trash. Restore it first.")
	}
	return options, nil
}

// checkLinkChange refuses the two link changes that would strand stored links:
// pointing a field that already links records at another table, and making a
// link one-to-many while a linked record is claimed twice.
func (s *Service) checkLinkChange(ctx context.Context, tx pgx.Tx, t Table, field Field, newType fieldtypes.ID, options json.RawMessage) error {
	if !isLink(newType) || !isLink(field.Type) {
		return nil
	}
	before, err := LinkConfig(field)
	if err != nil {
		return err
	}
	var after api.LinkFieldOptions
	if err := kernel.Unmarshal(options, &after); err != nil {
		return kernel.Invalid("The link options are not valid.")
	}
	if before.TargetTableID == after.TargetTableID && isOneToMany(before) == isOneToMany(after) {
		return nil
	}
	var linked int64
	if err := tx.QueryRow(ctx,
		`SELECT count(*) FROM deskdb.links WHERE field_id = $1`, field.ID).Scan(&linked); err != nil {
		return fmt.Errorf("tables: count links: %w", err)
	}
	if before.TargetTableID != after.TargetTableID {
		if linked > 0 {
			return kernel.Conflict("This field already links records. Remove its links before pointing it at another table.")
		}
		return nil
	}
	if linked == 0 {
		return nil
	}
	// The relation becomes one-to-many: each linked record may now appear in a
	// single record, and the database enforces that from here on.
	if err := ClaimLinkField(ctx, tx, field.ID); err != nil {
		return err
	}
	return refuseClaimedLink(ctx, tx, field.ID)
}

// ClaimLinkField takes the lock every writer of one link field takes before it
// changes the links of a one-to-many field. It is the same lock the database
// trigger takes, so two writers cannot check the same claim at once. The lock
// lasts until the transaction ends.
func ClaimLinkField(ctx context.Context, tx pgx.Tx, fieldID uuid.UUID) error {
	if _, err := tx.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('link:' || $1::text, 0))`, fieldID); err != nil {
		return fmt.Errorf("tables: lock link field: %w", err)
	}
	return nil
}

// refuseClaimedLink refuses to make a link one-to-many while a linked record is
// already claimed by two records. Ahead of the database trigger, it names the
// mismatch so the client can fix the values instead of retrying.
func refuseClaimedLink(ctx context.Context, tx pgx.Tx, fieldID uuid.UUID) error {
	var claimed uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT target_record_id FROM deskdb.links
		WHERE field_id = $1
		GROUP BY target_record_id
		HAVING count(*) > 1
		LIMIT 1`, fieldID).Scan(&claimed)
	if err == nil {
		return kernel.Conflict(
			"Two records already link to the same record. Unlink one of them before making this a one-to-many link.")
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("tables: check linked records: %w", err)
	}
	return nil
}

// clearOrphanedLinks drops the links of a field whose source or target record
// no longer exists. A field can be in the trash while records are deleted, so
// its links are checked against the tables again when it comes back.
func clearOrphanedLinks(ctx context.Context, tx pgx.Tx, t Table, f Field) error {
	cfg, err := LinkConfig(f)
	if err != nil {
		return err
	}
	target, err := scanTable(tx.QueryRow(ctx,
		`SELECT `+tableColumns+liveTable+` AND t.id = $1`, cfg.TargetTableID))
	if err != nil {
		if !kernel.AsNotFound(err) {
			return err
		}
		// The linked table is gone, and so are the links into it.
		_, err := tx.Exec(ctx, `DELETE FROM deskdb.links WHERE field_id = $1`, f.ID)
		return err
	}
	statement := `DELETE FROM deskdb.links l WHERE l.field_id = $1 AND (
		NOT EXISTS (SELECT 1 FROM ` + qualified(t.SchemaName, t.PhysicalName) +
		` r WHERE r.id = l.source_record_id)
		OR NOT EXISTS (SELECT 1 FROM ` + qualified(target.SchemaName, target.PhysicalName) +
		` r WHERE r.id = l.target_record_id))`
	if _, err := tx.Exec(ctx, statement, f.ID); err != nil {
		return fmt.Errorf("tables: clear links of field: %w", err)
	}
	return nil
}

// linkedFieldNames lists the live fields of other tables that link to a table.
func linkedFieldNames(ctx context.Context, q db.Querier, tableID uuid.UUID) ([]string, error) {
	rows, err := q.Query(ctx, `
		SELECT t.name, f.name
		FROM deskdb.fields f
		JOIN deskdb.tables t ON t.id = f.table_id
		WHERE f.deleted_at IS NULL AND t.deleted_at IS NULL
		  AND f.type = 'link'
		  AND t.id <> $1
		  AND f.options ->> 'targetTableId' = $1::text
		ORDER BY t.name, f.name`, tableID)
	if err != nil {
		return nil, fmt.Errorf("tables: read linking fields: %w", err)
	}
	defer rows.Close()

	var names []string
	for rows.Next() {
		var tableName, fieldName string
		if err := rows.Scan(&tableName, &fieldName); err != nil {
			return nil, err
		}
		names = append(names, "\""+fieldName+"\" in \""+tableName+"\"")
	}
	return names, rows.Err()
}

// refuseLinkedTable keeps a table that other tables link to out of the trash:
// the links would point at records nobody can see, and restoring the table
// would bring them back as if nothing had happened.
func (s *Service) refuseLinkedTable(ctx context.Context, q db.Querier, t Table) error {
	names, err := linkedFieldNames(ctx, q, t.ID)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return nil
	}
	return kernel.Conflict(fmt.Sprintf(
		"The field %s links to this table. Remove that field before moving this table to the trash.",
		names[0]))
}

// linkFieldRow loads a link field by id, including one in the trash. The
// second result is false when the field is gone for good or is of another type.
func linkFieldRow(ctx context.Context, q db.Querier, fieldID uuid.UUID) (Field, bool, error) {
	f, err := scanField(q.QueryRow(ctx, `SELECT `+fieldColumns+` FROM deskdb.fields WHERE id = $1`, fieldID))
	if kernel.AsNotFound(err) {
		return Field{}, false, nil
	}
	if err != nil {
		return Field{}, false, err
	}
	if !isLink(f.Type) {
		return Field{}, false, nil
	}
	return f, true, nil
}
