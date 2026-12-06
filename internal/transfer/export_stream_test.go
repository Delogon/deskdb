package transfer

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

func streamFixture(n int) ([]tables.Field, []api.Record) {
	name := tables.Field{ID: uuid.New(), Name: "Name", Type: fieldtypes.Text}
	amount := tables.Field{ID: uuid.New(), Name: "Amount", Type: fieldtypes.Number}
	recs := make([]api.Record, n)
	for i := range recs {
		recs[i] = api.Record{ID: uuid.New(), Values: map[string]any{
			name.ID.String(): fmt.Sprintf("row, %d \"quoted\"", i), amount.ID.String(): json.Number(fmt.Sprint(i)),
		}}
	}
	return []tables.Field{name, amount}, recs
}

// The CSV and JSON sinks write every record; nothing caps them.
func TestSinksWriteEveryRecordWithoutACap(t *testing.T) {
	fields, recs := streamFixture(150000)
	data, err := renderCSV(fields, recs, "en", "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil || len(rows) != 150001 {
		t.Fatalf("csv has %d rows, %v", len(rows), err)
	}
	if rows[150000][0] != `row, 149999 "quoted"` || rows[150000][1] != "149999" {
		t.Fatalf("last csv row = %q", rows[150000])
	}
	js, err := renderJSON(fields, recs[:1000], nil)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(js, &decoded); err != nil || len(decoded) != 1000 {
		t.Fatalf("json has %d records, %v", len(decoded), err)
	}
}

// A spreadsheet that fills up says where it ends, inside the file.
func TestSpreadsheetSinkSaysWhereItWasCut(t *testing.T) {
	old := spreadsheetRows
	spreadsheetRows = 3
	defer func() { spreadsheetRows = old }()
	fields, recs := streamFixture(10)
	var buf bytes.Buffer
	sink, err := newXLSXSink("Data", fields, "en", nil, &buf)
	if err != nil {
		t.Fatal(err)
	}
	var full bool
	for _, rec := range recs {
		if err := sink.Row(rec); err == errSpreadsheetFull {
			full = true
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if !full {
		t.Fatal("the sink never said it was full")
	}
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}
	parsed, err := parseSource(buf.Bytes(), ParseOptions{Filename: "x.xlsx"})
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Rows) != 4 || !strings.Contains(strings.Join(parsed.Rows[3], " "), "export stops here") {
		t.Fatalf("rows = %v", parsed.Rows)
	}
}
