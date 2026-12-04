package integration

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
)

// TestImportOverheadOfHistory times the import write path for 100,000 rows.
// It is a measurement, not a check, so it runs only when asked:
//
//	DESKDB_HISTORY_IMPORT_ROWS=100000 go test ./internal/integration -run TestImportOverheadOfHistory -v
//
// docs/ARCHITECTURE.md records what it measured with and without history.
func TestImportOverheadOfHistory(t *testing.T) {
	n := 0
	if _, err := fmt.Sscan(os.Getenv("DESKDB_HISTORY_IMPORT_ROWS"), &n); err != nil || n <= 0 {
		t.Skip("set DESKDB_HISTORY_IMPORT_ROWS to measure")
	}
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Bench")
	table := createTable(admin, base.ID, "Rows")
	name := primary(admin, table)
	amount := addField(admin, table.ID, "Amount", "number", nil)
	done := addField(admin, table.ID, "Done", "checkbox", nil)
	note := addField(admin, table.ID, "Note", "longText", nil)

	inputs := make([]api.RecordInput, n)
	for i := range inputs {
		inputs[i] = api.RecordInput{Values: map[string]any{
			name.ID.String():   fmt.Sprintf("Row %d", i),
			amount.ID.String(): i,
			done.ID.String():   i%2 == 0,
			note.ID.String():   "Imported from a spreadsheet with a few words in it",
		}}
	}
	actor := auth.Actor{UserID: admin.session().User.ID}
	ctx := context.Background()
	started := time.Now()
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tbl, err := s.app.Tables.GetWithSchemaLock(ctx, tx, actor, table.ID, authz.ActionImport)
		if err != nil {
			return err
		}
		// The import hands every row over in one call, as here.
		_, err = s.app.Records.CreateTx(ctx, tx, actor, tbl, inputs)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("imported %d rows in %s", n, time.Since(started).Round(time.Millisecond))
}
