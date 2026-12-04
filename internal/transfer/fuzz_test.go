package transfer

import (
	"bytes"
	"testing"
)

// FuzzParseCSV feeds the import parser whatever a user uploads or pastes as
// CSV, TSV or spreadsheet text. It must not panic, a parsed source is
// rectangular and within the limits, and what the parser hands on to the
// type detection and the locale-aware readers does not panic either.
//
// `go test -fuzz FuzzParseCSV ./internal/transfer` explores beyond the seeds.
func FuzzParseCSV(f *testing.F) {
	for _, seed := range []struct {
		data      string
		delimiter string
		locale    string
		paste     bool
	}{
		{"name,age\nAda,36\nGrace,45\n", "", "", false},
		{"name;betrag\nAda;1.234,50\n", ";", "de", false},
		{"a\tb\n1\t2\n", "tab", "auto", true},
		{"\xef\xbb\xbf\"quoted \"\"x\"\"\",b\r\n\"multi\nline\",2\r\n", "", "", false},
		{"a,b\n\"unterminated,1\n", ",", "", false},
		{"d\n2024-02-30\n31.12.2024\n12/31/2024 23:59\n1e400\n-.5%\n$1,2,3\n", "", "auto", false},
		{"\xff\xfe", "", "", false},
		{",,,,\n,,,,\n", "", "", true},
		{"", "", "", false},
	} {
		f.Add([]byte(seed.data), seed.delimiter, seed.locale, seed.paste)
	}
	f.Fuzz(func(t *testing.T, data []byte, delimiter, locale string, paste bool) {
		if !paste && bytes.HasPrefix(data, []byte("PK\x03\x04")) {
			return // a spreadsheet file, which is the XLSX reader's and not CSV's
		}
		src, err := parseSource(data, ParseOptions{Filename: "data.csv", Delimiter: delimiter, Locale: locale, IsPaste: paste})
		if err != nil {
			return
		}
		if len(src.Headers) == 0 || len(src.Headers) > maxImportCols || len(src.Rows) > maxImportRows {
			t.Fatalf("a parsed source of %d columns and %d rows is outside the limits", len(src.Headers), len(src.Rows))
		}
		for i, row := range src.Rows {
			if len(row) != len(src.Headers) {
				t.Fatalf("row %d has %d cells for %d columns", i, len(row), len(src.Headers))
			}
		}
		for c := range src.Headers {
			column := make([]string, 0, len(src.Rows))
			for _, row := range src.Rows {
				column = append(column, row[c])
				_, _ = parseLocaleNumber(row[c], src.Locale)
				_, _ = parseLocaleDate(row[c], src.Locale)
				_, _, _ = parseLocaleDateTime(row[c], src.Locale)
				_, _ = parseBoolean(row[c], false)
			}
			inferColumn(column, src.Locale)
		}
	})
}
