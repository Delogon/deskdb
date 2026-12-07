package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// The attachment total skips a column that was dropped from its table, and
// reports any other failure instead of counting less than is stored.
func TestAttachmentBytesSkipsDroppedColumnsAndReportsOtherErrors(t *testing.T) {
	s := startConfigured(t, withDataDir(t))
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	table := createTable(ada, base.ID, "Tasks")
	files := addField(ada, table.ID, "Files", "attachment", nil)
	extra := addField(ada, table.ID, "More", "attachment", nil)
	records := addRecords(ada, table, "one")
	uploadAttachment(ada, url("tables", table.ID.String(), "records", records[0].ID.String(), "fields", files.ID.String(), "attachments"),
		"a.txt", []byte(strings.Repeat("a", 600))).wantStatus(http.StatusCreated)
	ctx := context.Background()
	usage := func() (int64, error) { return s.app.Quota.AttachmentBytes(ctx, ws.ID) }
	if n, err := usage(); err != nil || n != 600 {
		t.Fatalf("usage = %d, %v; want 600", n, err)
	}

	var schema, tableName, column, extraColumn string
	if err := s.owner().QueryRow(ctx, `
		SELECT b.schema_name, t.physical_name, f.physical_name, x.physical_name
		FROM deskdb.fields f JOIN deskdb.tables t ON t.id = f.table_id JOIN deskdb.bases b ON b.id = t.base_id,
		     deskdb.fields x WHERE f.id = $1 AND x.id = $2`, files.ID, extra.ID).Scan(&schema, &tableName, &column, &extraColumn); err != nil {
		t.Fatal(err)
	}
	qualified := pgx.Identifier{schema, tableName}.Sanitize()
	if _, err := s.owner().Exec(ctx, `ALTER TABLE `+qualified+` DROP COLUMN `+pgx.Identifier{extraColumn}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	if n, err := usage(); err != nil || n != 600 {
		t.Fatalf("after dropping a column: usage = %d, %v; want 600", n, err)
	}

	// A reference that cannot be read is an error, not a smaller total.
	if _, err := s.owner().Exec(ctx, `UPDATE `+qualified+` SET `+pgx.Identifier{column}.Sanitize()+` = '[{"id": "00000000-0000-4000-8000-000000000000", "size": "lots"}]'::jsonb`); err != nil {
		t.Fatal(err)
	}
	if n, err := usage(); err == nil {
		t.Fatalf("usage = %d with an unreadable reference, want an error", n)
	}
}
