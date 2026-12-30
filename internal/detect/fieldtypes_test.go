package detect_test

import (
	"encoding/csv"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/detect"
	"github.com/Delogon/deskdb/internal/transfer"
)

func fieldTypesRepeat(n int, values ...string) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = values[i%len(values)]
	}
	return out
}

func fieldTypesGot(values []string, decimal string) string {
	s := detect.FieldTypeOf(values, decimal, transfer.FieldTypeReader{})
	if s == nil {
		return "none"
	}
	return s.Type
}

// Every column of the corpus names what it should become in its header.
func TestFieldTypesCorpus(t *testing.T) {
	file, err := os.Open("testdata/fieldtypes_office.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	rows, err := csv.NewReader(file).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	for c, header := range rows[0] {
		want, name, _ := strings.Cut(header, ":")
		var values []string
		for _, row := range rows[1:] {
			values = append(values, row[c])
		}
		if got := fieldTypesGot(values, ","); got != want {
			t.Errorf("%s: got %s, want %s", name, got, want)
		}
	}
}

func TestFieldTypeRules(t *testing.T) {
	unique := func(n int, format string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf(format, i+10)
		}
		return out
	}
	thirtyOne := make([]string, 62)
	for i := range thirtyOne {
		thirtyOne[i] = fmt.Sprintf("v%d", i%31)
	}
	cases := []struct {
		name, decimal, want string
		values              []string
	}{
		{name: "english yes/no", want: "checkbox", values: fieldTypesRepeat(6, "yes", "No")},
		{name: "true/false", want: "checkbox", values: fieldTypesRepeat(6, "true", "false")},
		{name: "german yes/no", want: "checkbox", values: fieldTypesRepeat(6, "Ja", "nein")},
		{name: "x or empty", want: "checkbox", values: fieldTypesRepeat(6, "x", "")},
		{name: "x everywhere", want: "none", values: fieldTypesRepeat(6, "x")},
		{name: "ones and zeros are numbers", want: "number", values: fieldTypesRepeat(6, "1", "0")},
		{name: "iso dates", want: "date", values: unique(6, "2026-01-%02d")},
		{name: "day first by value", want: "date", values: []string{"13/01/2026", "02/03/2026", "04/05/2026", "1/2/2026", "3/3/2026"}},
		{name: "ambiguous dates", want: "none", values: fieldTypesRepeat(40, "01/02/2026", "03/04/2026")},
		{name: "both orders", want: "none", values: fieldTypesRepeat(40, "13/01/2026", "01/13/2026")},
		{name: "no such day", want: "none", values: fieldTypesRepeat(6, "31.02.2026", "01.02.2026")},
		{name: "two-digit years", want: "none", values: fieldTypesRepeat(40, "01.02.26", "13.02.26")},
		{name: "one stray word", want: "none", values: append(unique(6, "2026-01-%02d"), "soon")},
		{name: "1.234 without a locale", want: "none", values: unique(6, "1.2%d")},
		{name: "thousands or decimals by locale", decimal: ",", want: "number", values: fieldTypesRepeat(6, "1.234", "5.000")},
		{name: "codes with a leading zero", want: "none", values: unique(30, "000%d")},
		{name: "two currencies", want: "none", values: fieldTypesRepeat(30, "5 €", "$5")},
		{name: "few records for a select", want: "none", values: fieldTypesRepeat(19, "a", "b")},
		{name: "select", want: "singleSelect", values: fieldTypesRepeat(20, "a", "b")},
		{name: "a value used once", want: "none", values: append(fieldTypesRepeat(20, "a", "b"), "c")},
		{name: "31 values", want: "none", values: thirtyOne},
		{name: "lists", want: "multiSelect", values: fieldTypesRepeat(20, "a, b", "c", "a, c", "b")},
		{name: "one comma is no list", want: "none", values: append(fieldTypesRepeat(20, "a", "b"), "a, b")},
		{name: "free text", want: "none", values: unique(30, "We talked about item %d, then left")},
		{name: "one value", want: "none", values: fieldTypesRepeat(30, "a")},
	}
	for _, c := range cases {
		if got := fieldTypesGot(c.values, c.decimal); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

func TestFieldTypeReaderTimeZone(t *testing.T) {
	r := transfer.FieldTypeReader{}
	iso, hasTime, ok := r.DateTime("01.07.2026 12:00", "dmy", "Europe/Berlin")
	if !ok || !hasTime || iso != "2026-07-01T10:00:00Z" {
		t.Fatalf("got %q %v %v", iso, hasTime, ok)
	}
	if iso, _, _ := r.DateTime("2026-07-01T12:00:00Z", "", "Europe/Berlin"); iso != "2026-07-01T12:00:00Z" {
		t.Fatalf("a value with a zone moved: %q", iso)
	}
	if _, ok := r.Date("01/02/2026", ""); ok {
		t.Fatal("guessed the order of day and month")
	}
}
