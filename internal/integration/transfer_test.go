package integration

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/testutil"
)

func sendMultipart(c *client, path string, fields map[string]string, fileField, fileName string, fileBytes []byte) response {
	c.t.Helper()
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	for k, v := range fields {
		if err := m.WriteField(k, v); err != nil {
			c.t.Fatal(err)
		}
	}
	if fileField != "" && fileBytes != nil {
		part, err := m.CreateFormFile(fileField, fileName)
		if err != nil {
			c.t.Fatal(err)
		}
		if _, err := part.Write(fileBytes); err != nil {
			c.t.Fatal(err)
		}
	}
	if err := m.Close(); err != nil {
		c.t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, c.base+path, &body)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", m.FormDataContentType())
	req.Header.Set("Origin", testutil.PublicOrigin)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return response{t: c.t, status: res.StatusCode, header: res.Header, body: data}
}

func TestImportExportRoundTripLocalesAndModes(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Finance")
	table := createTable(admin, base.ID, "Invoices")
	nameField := primary(admin, table)
	codeField := addField(admin, table.ID, "Code", "text", nil)
	amountField := addField(admin, table.ID, "Amount", "number", map[string]any{
		"format": "decimal", "precision": 5,
	})
	dueField := addField(admin, table.ID, "Due", "date", nil)

	previewURL := url("tables", table.ID.String(), "import", "preview")
	importURL := url("tables", table.ID.String(), "import")
	exportURL := url("tables", table.ID.String(), "export")

	// 1. German/European Excel CSV with UTF-8 BOM, ';' delimiter, decimal comma,
	//    exact >16-digit decimal, DD.MM.YYYY date, and a new column to create.
	deCSV := append([]byte{0xEF, 0xBB, 0xBF}, []byte(
		"Code;Name;Amount;Due;Paid\r\n"+
			"INV-1;Bäckerei Müller;12345678901234567890,12345;02.12.2026;ja\r\n"+
			"INV-2;Straße GmbH;1.234,50;25/12/2026;nein\r\n",
	)...)

	var prev api.ImportPreview
	res := sendMultipart(admin, previewURL, nil, "file", "rechnungen.csv", deCSV)
	res.wantStatus(http.StatusOK)
	res.into(&prev)
	if prev.Locale != "de" || prev.Delimiter != ";" || prev.DecimalSeparator != "," || prev.DateOrder != "dmy" {
		t.Fatalf("unexpected German CSV preview: %+v", prev)
	}
	if prev.TotalRows != 2 || len(prev.Columns) != 5 {
		t.Fatalf("unexpected rows/cols: %+v", prev)
	}
	if prev.Columns[4].SuggestedAction != "create" || prev.Columns[4].InferredType != "checkbox" {
		t.Fatalf("expected Paid column to suggest create checkbox, got %+v", prev.Columns[4])
	}

	// 2. Import with append mode, mapping existing fields and creating Paid field.
	planJSON, _ := json.Marshal(api.ImportPlan{
		Mode:      "append",
		HasHeader: true,
		Columns: []api.ImportColumnMap{
			{Index: 0, Action: "map", FieldID: &codeField.ID},
			{Index: 1, Action: "map", FieldID: &nameField.ID},
			{Index: 2, Action: "map", FieldID: &amountField.ID},
			{Index: 3, Action: "map", FieldID: &dueField.ID},
			{Index: 4, Action: "create", FieldName: "Paid", FieldType: "checkbox"},
		},
	})
	var imported api.ImportResult
	res = sendMultipart(admin, importURL, map[string]string{"plan": string(planJSON)}, "file", "rechnungen.csv", deCSV)
	res.wantStatus(http.StatusOK)
	res.into(&imported)
	if !imported.Applied || imported.Created != 2 || len(imported.CreatedFields) != 1 {
		t.Fatalf("append import result = %+v", imported)
	}
	paidField := imported.CreatedFields[0]

	// Verify exact numeric string persisted in Postgres without float loss.
	queryRes := admin.send(http.MethodPost, url("tables", table.ID.String(), "records", "query"), api.RecordsQuery{
		Sorts: []api.Sort{{FieldID: codeField.ID, Direction: "asc"}},
	})
	queryRes.wantStatus(http.StatusOK)
	if !strings.Contains(string(queryRes.body), "12345678901234567890.12345") {
		t.Fatalf("query response did not preserve exact number: %s", string(queryRes.body))
	}
	var page api.RecordsPage
	queryRes.into(&page)
	if len(page.Records) != 2 {
		t.Fatalf("records count = %d, want 2", len(page.Records))
	}
	if got := page.Records[0].Values[dueField.ID.String()]; got != "2026-12-02" {
		t.Fatalf("due[0] = %#v, want 2026-12-02", got)
	}
	if got := page.Records[1].Values[dueField.ID.String()]; got != "2026-12-25" {
		t.Fatalf("due[1] = %#v, want 2026-12-25", got)
	}
	if got := page.Records[0].Values[paidField.ID.String()]; got != true {
		t.Fatalf("paid[0] = %#v, want true", got)
	}

	// 3. Row-level validation errors: abort atomically when skipInvalid is false,
	//    then import valid rows when skipInvalid is true.
	badPaste := "Code\tName\tAmount\tDue\nINV-3\tGood\t99.50\t2026-11-01\nINV-4\tBad\tnot-a-number\t31.02.2026\n"
	badPlan, _ := json.Marshal(api.ImportPlan{
		Mode:        "append",
		HasHeader:   true,
		SkipInvalid: false,
		Columns: []api.ImportColumnMap{
			{Index: 0, Action: "map", FieldID: &codeField.ID},
			{Index: 1, Action: "map", FieldID: &nameField.ID},
			{Index: 2, Action: "map", FieldID: &amountField.ID},
			{Index: 3, Action: "map", FieldID: &dueField.ID},
		},
	})
	var aborted api.ImportResult
	res = sendMultipart(admin, importURL, map[string]string{"text": badPaste, "plan": string(badPlan)}, "", "", nil)
	res.wantStatus(http.StatusOK)
	res.into(&aborted)
	if aborted.Applied || len(aborted.Errors) < 2 {
		t.Fatalf("expected atomic abort with row errors, got %+v", aborted)
	}
	if got := len(query(admin, table.ID, api.RecordsQuery{}).Records); got != 2 {
		t.Fatalf("aborted import mutated table: %d rows", got)
	}

	skipPlan, _ := json.Marshal(api.ImportPlan{
		Mode:        "append",
		HasHeader:   true,
		SkipInvalid: true,
		Columns: []api.ImportColumnMap{
			{Index: 0, Action: "map", FieldID: &codeField.ID},
			{Index: 1, Action: "map", FieldID: &nameField.ID},
			{Index: 2, Action: "map", FieldID: &amountField.ID},
			{Index: 3, Action: "map", FieldID: &dueField.ID},
		},
	})
	var partial api.ImportResult
	res = sendMultipart(admin, importURL, map[string]string{"text": badPaste, "plan": string(skipPlan)}, "", "", nil)
	res.wantStatus(http.StatusOK)
	res.into(&partial)
	if !partial.Applied || partial.Created != 1 || partial.Skipped != 1 || len(partial.Errors) < 2 {
		t.Fatalf("partial import result = %+v", partial)
	}

	// 4. Upsert mode: updates INV-2 and inserts INV-5 by Code match field.
	upsertTSV := "Code\tName\tAmount\nINV-2\tStraße Aktualisiert\t2.500,75\nINV-5\tNeu GmbH\t10,00\n"
	upsertPlan, _ := json.Marshal(api.ImportPlan{
		Mode:       "upsert",
		MatchField: &codeField.ID,
		HasHeader:  true,
		Locale:     "de",
		Columns: []api.ImportColumnMap{
			{Index: 0, Action: "map", FieldID: &codeField.ID},
			{Index: 1, Action: "map", FieldID: &nameField.ID},
			{Index: 2, Action: "map", FieldID: &amountField.ID},
		},
	})
	var upserted api.ImportResult
	res = sendMultipart(admin, importURL, map[string]string{"text": upsertTSV, "plan": string(upsertPlan)}, "", "", nil)
	res.wantStatus(http.StatusOK)
	res.into(&upserted)
	if !upserted.Applied || upserted.Updated != 1 || upserted.Created != 1 {
		t.Fatalf("upsert result = %+v", upserted)
	}

	// 5. Export filtered & sorted view to German CSV, JSON, and XLSX.
	filter := &api.Filter{
		FieldID:  &paidField.ID,
		Operator: "eq",
		Value:    true,
	}
	csvRes := admin.send(http.MethodPost, exportURL, api.ExportRequest{
		Format:   "csv",
		Locale:   "de",
		FieldIDs: []uuid.UUID{codeField.ID, nameField.ID, amountField.ID, dueField.ID},
		Filter:   filter,
	})
	csvRes.wantStatus(http.StatusOK)
	if !bytes.HasPrefix(csvRes.body, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("German CSV export missing UTF-8 BOM")
	}
	csvText := string(bytes.TrimPrefix(csvRes.body, []byte{0xEF, 0xBB, 0xBF}))
	if !strings.Contains(csvText, "Code;Name;Amount;Due") ||
		!strings.Contains(csvText, "INV-1;Bäckerei Müller;12345678901234567890,12345;02.12.2026") ||
		strings.Contains(csvText, "INV-2") {
		t.Fatalf("unexpected filtered German CSV:\n%s", csvText)
	}

	// JSON export keeps exact numeric literal without float rounding.
	jsonRes := admin.send(http.MethodPost, exportURL, api.ExportRequest{
		Format:   "json",
		FieldIDs: []uuid.UUID{codeField.ID, amountField.ID},
		Filter:   filter,
	})
	jsonRes.wantStatus(http.StatusOK)
	if !strings.Contains(string(jsonRes.body), `"Amount":12345678901234567890.12345`) {
		t.Fatalf("JSON export did not preserve exact number: %s", string(jsonRes.body))
	}

	// XLSX export -> re-import into a second table with Replace mode!
	xlsxRes := admin.send(http.MethodPost, exportURL, api.ExportRequest{
		Format:   "xlsx",
		Locale:   "de",
		FieldIDs: []uuid.UUID{codeField.ID, nameField.ID, amountField.ID, dueField.ID},
		Sorts:    []api.Sort{{FieldID: codeField.ID, Direction: "asc"}},
	})
	xlsxRes.wantStatus(http.StatusOK)

	table2 := createTable(admin, base.ID, "Archive")
	addRecords(admin, table2, "Old Row To Replace")
	t2Name := primary(admin, table2)
	replacePlan, _ := json.Marshal(api.ImportPlan{
		Mode:      "replace",
		HasHeader: true,
		Columns: []api.ImportColumnMap{
			{Index: 0, Action: "create", FieldName: "Code", FieldType: "text"},
			{Index: 1, Action: "map", FieldID: &t2Name.ID},
			{Index: 2, Action: "create", FieldName: "Amount", FieldType: "number", FieldOptions: map[string]any{"format": "decimal", "precision": 5}},
			{Index: 3, Action: "create", FieldName: "Due", FieldType: "date"},
		},
	})
	var replaced api.ImportResult
	res = sendMultipart(admin, url("tables", table2.ID.String(), "import"),
		map[string]string{"plan": string(replacePlan)}, "file", "invoices.xlsx", xlsxRes.body)
	res.wantStatus(http.StatusOK)
	res.into(&replaced)
	if !replaced.Applied || replaced.Deleted != 1 || replaced.Created != 4 {
		t.Fatalf("xlsx replace result = %+v", replaced)
	}
	t2QueryRes := admin.send(http.MethodPost, url("tables", table2.ID.String(), "records", "query"), api.RecordsQuery{
		Sorts: []api.Sort{{FieldID: replaced.CreatedFields[0].ID, Direction: "asc"}},
	})
	t2QueryRes.wantStatus(http.StatusOK)
	if !strings.Contains(string(t2QueryRes.body), "12345678901234567890.12345") {
		t.Fatalf("xlsx round-trip exact number failed: %s", string(t2QueryRes.body))
	}
	var t2Rows api.RecordsPage
	t2QueryRes.into(&t2Rows)
	if len(t2Rows.Records) != 4 {
		t.Fatalf("xlsx round-trip row count = %d, want 4", len(t2Rows.Records))
	}

	// Verify replaced row was moved safely to Trash.
	var trashItems []api.TrashItem
	admin.ok(http.MethodGet, url("workspaces", ws.ID.String(), "trash"), nil, &trashItems)
	foundTrashed := false
	for _, item := range trashItems {
		if item.Kind == "record" && item.Label == "Old Row To Replace" {
			foundTrashed = true
			break
		}
	}
	if !foundTrashed {
		t.Fatalf("expected replaced record in trash, got %+v", trashItems)
	}

	// 6. Cross-tenant isolation: stranger gets 404.
	stranger := s.stranger("outsider@example.org", "Outsider")
	sendMultipart(stranger, previewURL, map[string]string{"text": "A\n1\n"}, "", "", nil).wantStatus(http.StatusNotFound)
	stranger.send(http.MethodPost, exportURL, api.ExportRequest{Format: "csv"}).wantStatus(http.StatusNotFound)
}
