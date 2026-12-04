package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
)

// P9: Limits.ImportBatchSize is wired into the import. Rows go to the record service in batches
// of that size, inside the import's one transaction: every mode still writes all rows, and a
// failure still leaves nothing behind.
func TestImportInBatchesStaysOneTransaction(t *testing.T) {
	s := startConfigured(t, func(c *kernel.Config) { c.Limits.ImportBatchSize = 2 })
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Batches")
	table := createTable(admin, base.ID, "Rows")
	name := primary(admin, table)
	code := addField(admin, table.ID, "Code", "text", nil)
	importURL := url("tables", table.ID.String(), "import")

	var sb strings.Builder
	sb.WriteString("Name\tCode\n")
	for i := 1; i <= 7; i++ {
		fmt.Fprintf(&sb, "row %d\tC-%d\n", i, i)
	}
	plan := func(mode string, match *api.ImportColumnMap) string {
		p := api.ImportPlan{
			Mode: mode, HasHeader: true,
			Columns: []api.ImportColumnMap{
				{Index: 0, Action: "map", FieldID: &name.ID},
				{Index: 1, Action: "map", FieldID: &code.ID},
			},
		}
		if match != nil {
			p.MatchField = match.FieldID
		}
		b, _ := json.Marshal(p)
		return string(b)
	}
	run := func(text, planJSON string) api.ImportResult {
		var out api.ImportResult
		res := sendMultipart(admin, importURL, map[string]string{"text": text, "plan": planJSON}, "", "", nil)
		res.wantStatus(http.StatusOK)
		res.into(&out)
		return out
	}

	if got := run(sb.String(), plan("append", nil)); !got.Applied || got.Created != 7 {
		t.Fatalf("append in batches of 2: %+v", got)
	}
	if n := len(query(admin, table.ID, api.RecordsQuery{}).Records); n != 7 {
		t.Fatalf("%d records after the append, want 7", n)
	}

	// Upsert on the code: the same 7 rows update, one new row is created.
	sb.WriteString("row 8\tC-8\n")
	got := run(sb.String(), plan("upsert", &api.ImportColumnMap{FieldID: &code.ID}))
	if !got.Applied || got.Created != 1 || got.Updated != 7 {
		t.Fatalf("upsert in batches of 2: %+v", got)
	}

	// Replace.
	got = run("Name\tCode\nonly\tX-1\nand\tX-2\nthree\tX-3\n", plan("replace", nil))
	if !got.Applied || got.Created != 3 || got.Deleted != 8 {
		t.Fatalf("replace in batches of 2: %+v", got)
	}
	if n := len(query(admin, table.ID, api.RecordsQuery{}).Records); n != 3 {
		t.Fatalf("%d records after the replace, want 3", n)
	}
}
