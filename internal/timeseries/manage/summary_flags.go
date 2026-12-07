package manage

// M7-D14: the flags of a summary's columns follow its source's fields
// (contracts section 15): hidden rules and personal data marks are copied
// when the summary is defined and again whenever permissions or fields of the
// base change.

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/timeseries"
)

func timeOfID(id uuid.UUID) time.Time { return timeseries.TimeOf(id) }

// syncFlagsTx copies the flags and reports whether anything changed.
func syncFlagsChangedTx(ctx context.Context, tx pgx.Tx, summaryID uuid.UUID) (bool, error) {
	var raw []byte
	var sourceID uuid.UUID
	var workspaceID, baseID uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT s.definition, s.source_id, b.workspace_id, b.id
		FROM deskdb.summaries s JOIN deskdb.tables t ON t.id = s.table_id JOIN deskdb.bases b ON b.id = t.base_id
		WHERE s.table_id = $1`, summaryID).Scan(&raw, &sourceID, &workspaceID, &baseID)
	if err != nil {
		return false, err
	}
	var def Definition
	if err := json.Unmarshal(raw, &def); err != nil {
		return false, err
	}
	var dst, src []uuid.UUID
	for _, c := range def.Series {
		dst, src = append(dst, c.Field), append(src, c.Source)
	}
	for _, v := range def.Values {
		for _, id := range v.Cols {
			dst, src = append(dst, id), append(src, v.Source)
		}
	}
	changed := int64(0)
	if len(dst) > 0 {
		tag, err := tx.Exec(ctx, `
			UPDATE deskdb.fields sf SET personal_data = f.personal_data, personal_handling = f.personal_handling
			FROM unnest($1::uuid[], $2::uuid[]) m(dst, src) JOIN deskdb.fields f ON f.id = m.src
			WHERE sf.id = m.dst AND (sf.personal_data, sf.personal_handling) IS DISTINCT FROM (f.personal_data, f.personal_handling)`, dst, src)
		if err != nil {
			return false, err
		}
		changed += tag.RowsAffected()
		tag, err = tx.Exec(ctx, `
			DELETE FROM deskdb.field_access fa USING unnest($1::uuid[], $2::uuid[]) m(dst, src)
			WHERE fa.field_id = m.dst AND NOT EXISTS (
				SELECT 1 FROM deskdb.field_access o WHERE o.field_id = m.src AND o.role = fa.role AND o.access = 'hide')`, dst, src)
		if err != nil {
			return false, err
		}
		changed += tag.RowsAffected()
		tag, err = tx.Exec(ctx, `
			INSERT INTO deskdb.field_access (field_id, role, access)
			SELECT m.dst, o.role, 'hide' FROM unnest($1::uuid[], $2::uuid[]) m(dst, src)
			JOIN deskdb.field_access o ON o.field_id = m.src AND o.access = 'hide'
			ON CONFLICT (field_id, role) DO UPDATE SET access = 'hide' WHERE deskdb.field_access.access <> 'hide'`, dst, src)
		if err != nil {
			return false, err
		}
		changed += tag.RowsAffected()
	}
	tag, err := tx.Exec(ctx, `
		DELETE FROM deskdb.table_access ta WHERE ta.table_id = $1
		AND NOT EXISTS (SELECT 1 FROM deskdb.table_access o WHERE o.table_id = $2 AND o.role = ta.role)`, summaryID, sourceID)
	if err != nil {
		return false, err
	}
	changed += tag.RowsAffected()
	tag, err = tx.Exec(ctx, `
		INSERT INTO deskdb.table_access (table_id, role, access)
		SELECT $1, o.role, o.access FROM deskdb.table_access o WHERE o.table_id = $2
		ON CONFLICT (table_id, role) DO NOTHING`, summaryID, sourceID)
	if err != nil {
		return false, err
	}
	changed += tag.RowsAffected()
	if changed == 0 {
		return false, nil
	}
	return true, outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: workspaceID, Topic: outbox.TopicBase, Key: baseID, Name: outbox.EventPermissionsChanged,
	})
}

func syncFlagsTx(ctx context.Context, tx pgx.Tx, summaryID uuid.UUID) error {
	_, err := syncFlagsChangedTx(ctx, tx, summaryID)
	return err
}
