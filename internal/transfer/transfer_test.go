package transfer

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xuri/excelize/v2"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

func TestGermanCSVLocaleAndExactNumbers(t *testing.T) {
	csvData := append([]byte{}, utf8BOM...)
	csvData = append(csvData, []byte(
		"Name;Betrag;Exakt;Datum;Aktiv;PLZ\r\n"+
			"Müller;1.234,56 €;12345678901234567890,123456789;02.12.2026;ja;01067\r\n"+
			"Bäcker;-42,50 €;99999999999999999999,000000001;25.03.2026;nein;04109\r\n",
	)...)

	src, err := parseSource(csvData, ParseOptions{Filename: "daten.csv"})
	if err != nil {
		t.Fatalf("parseSource: %v", err)
	}
	if src.Delimiter != ";" {
		t.Fatalf("delimiter = %q, want ';'", src.Delimiter)
	}
	if src.Locale.Locale != "de" || src.Locale.DecimalSeparator != "," || src.Locale.DateOrder != "dmy" {
		t.Fatalf("locale = %+v, want de / ',' / dmy", src.Locale)
	}
	if len(src.Rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(src.Rows))
	}

	// Verify exact number parsing without float64 precision loss.
	exact, err := parseLocaleNumber(src.Rows[0][2], src.Locale)
	if err != nil {
		t.Fatalf("parseLocaleNumber exact: %v", err)
	}
	if exact.Canonical != "12345678901234567890.123456789" {
		t.Fatalf("exact canonical = %q, want 12345678901234567890.123456789", exact.Canonical)
	}

	// Verify European currency number.
	amount, err := parseLocaleNumber(src.Rows[0][1], src.Locale)
	if err != nil {
		t.Fatalf("parseLocaleNumber amount: %v", err)
	}
	if amount.Canonical != "1234.56" || amount.CurrencyCode != "EUR" {
		t.Fatalf("amount = %+v", amount)
	}

	// Verify inferred types across columns.
	colValues := func(idx int) []string {
		out := make([]string, len(src.Rows))
		for i, r := range src.Rows {
			out[i] = r[idx]
		}
		return out
	}
	if typ, opts := inferColumn(colValues(1), src.Locale); typ != fieldtypes.Number || opts["format"] != fieldtypes.FormatCurrency || opts["currency"] != "EUR" {
		t.Fatalf("col 1 inferred = %s %+v", typ, opts)
	}
	if typ, opts := inferColumn(colValues(2), src.Locale); typ != fieldtypes.Number || opts["format"] != fieldtypes.FormatDecimal || opts["precision"] != 9 {
		t.Fatalf("col 2 inferred = %s %+v", typ, opts)
	}
	if typ, _ := inferColumn(colValues(3), src.Locale); typ != fieldtypes.Date {
		t.Fatalf("col 3 inferred = %s, want date", typ)
	}
	if typ, _ := inferColumn(colValues(4), src.Locale); typ != fieldtypes.Checkbox {
		t.Fatalf("col 4 inferred = %s, want checkbox", typ)
	}
	// Postal codes with leading zero must stay text so zeros aren't lost.
	if typ, _ := inferColumn(colValues(5), src.Locale); typ != fieldtypes.Text {
		t.Fatalf("col 5 (PLZ) inferred = %s, want text", typ)
	}
}

func TestDateOrderDisambiguationAndValidation(t *testing.T) {
	enLoc := LocaleSettings{Locale: "en", DecimalSeparator: ".", DateOrder: "mdy"}
	deLoc := LocaleSettings{Locale: "de", DecimalSeparator: ",", DateOrder: "dmy"}

	if got, err := parseLocaleDate("02/03/2026", deLoc); err != nil || got != "2026-03-02" {
		t.Fatalf("dmy 02/03/2026 = %q, %v", got, err)
	}
	if got, err := parseLocaleDate("02/03/2026", enLoc); err != nil || got != "2026-02-03" {
		t.Fatalf("mdy 02/03/2026 = %q, %v", got, err)
	}
	if got, err := parseLocaleDate("25.12.2026", enLoc); err != nil || got != "2026-12-25" {
		t.Fatalf("dot date 25.12.2026 = %q, %v", got, err)
	}
	if _, err := parseLocaleDate("31.02.2026", deLoc); err == nil {
		t.Fatalf("expected error for invalid calendar date 31.02.2026")
	}
	if got, hasTime, err := parseLocaleDateTime("02.12.2026 14:30:15", deLoc); err != nil || !hasTime || got != "2026-12-02T14:30:15Z" {
		t.Fatalf("de datetime = %q, %v, %v", got, hasTime, err)
	}
	if got, err := exactScientificToDecimal("1.25E+4"); err != nil || got != "12500" {
		t.Fatalf("scientific = %q, %v", got, err)
	}
}

func TestXLSXRoundTripPreservesExactNumbersAndDates(t *testing.T) {
	fName := tables.Field{ID: uuid.New(), Name: "Name", Type: fieldtypes.Text}
	fExact := tables.Field{
		ID:      uuid.New(),
		Name:    "Exact",
		Type:    fieldtypes.Number,
		Options: json.RawMessage(`{"format":"decimal","precision":5}`),
	}
	fDate := tables.Field{ID: uuid.New(), Name: "Due", Type: fieldtypes.Date}
	fDone := tables.Field{ID: uuid.New(), Name: "Done", Type: fieldtypes.Checkbox}
	fields := []tables.Field{fName, fExact, fDate, fDone}

	recs := []api.Record{{
		ID: uuid.New(),
		Values: map[string]any{
			fName.ID.String():  "Projekt ÄÖÜ",
			fExact.ID.String(): json.Number("12345678901234567890.12345"),
			fDate.ID.String():  "2026-12-02",
			fDone.ID.String():  true,
		},
	}}

	xlsxBytes, err := renderXLSX("Projekte", fields, recs, "de", nil)
	if err != nil {
		t.Fatalf("renderXLSX: %v", err)
	}

	parsed, err := parseSource(xlsxBytes, ParseOptions{Filename: "projekte.xlsx"})
	if err != nil {
		t.Fatalf("parseSource xlsx: %v", err)
	}
	if parsed.Format != "xlsx" || len(parsed.Rows) != 1 {
		t.Fatalf("parsed xlsx = %+v", parsed)
	}
	row := parsed.Rows[0]
	if row[0] != "Projekt ÄÖÜ" {
		t.Fatalf("name = %q", row[0])
	}
	if row[1] != "12345678901234567890.12345" {
		t.Fatalf("exact number lost precision in xlsx: got %q", row[1])
	}
	if row[2] != "2026-12-02" {
		t.Fatalf("date = %q, want 2026-12-02", row[2])
	}
	if row[3] != "true" {
		t.Fatalf("checkbox = %q, want true", row[3])
	}

	// Verify an externally created Excel workbook with a built-in German date serial parses cleanly.
	ext := excelize.NewFile()
	defer func() { _ = ext.Close() }()
	_ = ext.SetCellValue("Sheet1", "A1", "Termin")
	_ = ext.SetCellValue("Sheet1", "A2", time.Date(2026, 3, 25, 0, 0, 0, 0, time.UTC))
	fmtCode := "dd.mm.yyyy"
	style, _ := ext.NewStyle(&excelize.Style{CustomNumFmt: &fmtCode})
	_ = ext.SetCellStyle("Sheet1", "A2", "A2", style)
	var buf bytes.Buffer
	if _, err := ext.WriteTo(&buf); err != nil {
		t.Fatal(err)
	}
	extParsed, err := parseSource(buf.Bytes(), ParseOptions{Filename: "dates.xlsx"})
	if err != nil {
		t.Fatal(err)
	}
	if len(extParsed.Rows) != 1 || extParsed.Rows[0][0] != "2026-03-25" {
		t.Fatalf("external xlsx date = %+v", extParsed.Rows)
	}
}
