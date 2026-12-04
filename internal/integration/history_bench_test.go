package integration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
)

var errRollBack = errors.New("roll back the benchmark's import")

// BenchmarkImportRowsWithHistory measures the write path of an import: the
// records, their history entries and the automation hook, for many rows in
// one transaction. The transaction is rolled back after each iteration, so
// every iteration starts from the same table.
//
//	DESKDB_TEST_DATABASE_URL=... go test ./internal/integration -run '^$' -bench ImportRowsWithHistory -benchmem
//
// DESKDB_HISTORY_IMPORT_ROWS sets the rows per iteration (default 20000).
func BenchmarkImportRowsWithHistory(b *testing.B) {
	if os.Getenv("DESKDB_TEST_DATABASE_URL") == "" {
		b.Skip("DESKDB_TEST_DATABASE_URL is not set")
	}
	n := 20000
	if v := os.Getenv("DESKDB_HISTORY_IMPORT_ROWS"); v != "" {
		if _, err := fmt.Sscan(v, &n); err != nil || n <= 0 {
			b.Fatalf("bad DESKDB_HISTORY_IMPORT_ROWS %q", v)
		}
	}
	s := start(b)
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

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			tbl, err := s.app.Tables.GetWithSchemaLock(ctx, tx, actor, table.ID, authz.ActionImport)
			if err != nil {
				return err
			}
			if _, err := s.app.Records.CreateTx(ctx, tx, actor, tbl, inputs); err != nil {
				return err
			}
			return errRollBack
		})
		if !errors.Is(err, errRollBack) {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(n), "ns/row")
}
