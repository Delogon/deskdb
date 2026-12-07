package manage

// M7-D14: the flags of a summary's columns follow its source's fields
// (contracts section 15): hidden rules and personal data marks, the time
// field's and the table's own mark included, are copied when the summary is
// defined and again whenever permissions or fields of the base change. Rules
// are only added or made stricter: what is set on the summary itself stays.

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
	var sourceTime *uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT s.definition, s.source_id, b.workspace_id, b.id, src.time_field_id
		FROM deskdb.summaries s JOIN deskdb.tables t ON t.id = s.table_id JOIN deskdb.bases b ON b.id = t.base_id
		JOIN deskdb.tables src ON src.id = s.source_id
		WHERE s.table_id = $1`, summaryID).Scan(&raw, &sourceID, &workspaceID, &baseID, &sourceTime)
	if err != nil {
		return false, err
	}
	var def Definition
	if err := json.Unmarshal(raw, &def); err != nil {
		return false, err
	}
	var dst, src []uuid.UUID
	if sourceTime != nil && def.TimeField != uuid.Nil {
		dst, src = append(dst, def.TimeField), append(src, *sourceTime)
	}
	for _, c := range def.Series {
		dst, src = append(dst, c.Field), append(src, c.Source)
	}
	for _, v := range def.Values {
		for _, id := range v.Cols {
			dst, src = append(dst, id), append(src, v.Source)
		}
	}
	// The source's mark of the whole table covers every column of the
	// summary too, the bucket times and the counts included.
	tag, err := tx.Exec(ctx, `
		UPDATE deskdb.tables st SET personal_data = src.personal_data FROM deskdb.tables src
		WHERE st.id = $1 AND src.id = $2 AND st.personal_data IS DISTINCT FROM src.personal_data`, summaryID, sourceID)
	if err != nil {
		return false, err
	}
	changed := tag.RowsAffected()
	if len(dst) > 0 {
		tag, err := tx.Exec(ctx, `
			UPDATE deskdb.fields sf SET personal_data = f.personal_data, personal_handling = f.personal_handling
			FROM unnest($1::uuid[], $2::uuid[]) m(dst, src) JOIN deskdb.fields f ON f.id = m.src
			WHERE sf.id = m.dst AND (sf.personal_data, sf.personal_handling) IS DISTINCT FROM (f.personal_data, f.personal_handling)`, dst, src)
		if err != nil {
			return false, err
		}
		changed += tag.RowsAffected()
		// Rules only ever get stricter here: a rule set on the summary itself
		// stays, and so does a copied one whose source rule was taken off
		// (the summary's own permissions take it off).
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
	tag, err = tx.Exec(ctx, `
		INSERT INTO deskdb.table_access (table_id, role, access)
		SELECT $1, o.role, o.access FROM deskdb.table_access o WHERE o.table_id = $2 AND o.access = 'hide'
		ON CONFLICT (table_id, role) DO UPDATE SET access = 'hide' WHERE deskdb.table_access.access <> 'hide'`, summaryID, sourceID)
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
