package ingest

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func rowsOf(t *testing.T, f Format, body string) ([]Row, error) {
	t.Helper()
	r, err := newReader(f, strings.NewReader(body), ',')
	if err != nil {
		t.Fatal(err)
	}
	var out []Row
	for {
		row, err := r.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		var pe *problemError
		if errors.As(err, &pe) && pe.skip {
			continue
		}
		if err != nil {
			return out, err
		}
		out = append(out, row)
	}
}

func TestFormatOf(t *testing.T) {
	for ct, want := range map[string]Format{
		"application/x-ndjson": FormatNDJSON, "application/jsonl; charset=utf-8": FormatNDJSON,
		"text/csv": FormatCSV, "TEXT/CSV; charset=utf-8": FormatCSV, "application/json": FormatJSON,
	} {
		if got, ok := formatOf(ct); !ok || got != want {
			t.Errorf("%q: %v %v", ct, got, ok)
		}
	}
	if _, ok := formatOf("text/plain"); ok {
		t.Error("text/plain is not read")
	}
}

func TestNDJSONRowsKeepTheirLines(t *testing.T) {
	rows, err := rowsOf(t, FormatNDJSON, "{\"a\":1}\n\n{broken\n{\"a\":2.50,\"b\":\"x\"}\r\n")
	if err != nil || len(rows) != 2 || rows[0].Line != 1 || rows[1].Line != 4 {
		t.Fatalf("%+v %v", rows, err)
	}
	if string(rows[1].Raw[0]) != "2.50" { // a number keeps its digits
		t.Fatalf("%s", rows[1].Raw[0])
	}
}

func TestCSVRows(t *testing.T) {
	rows, err := rowsOf(t, FormatCSV, "\xef\xbb\xbfAt,Device\n\n2026-01-01T00:00:00Z,\"a,b\"\n")
	if err != nil || len(rows) != 1 || rows[0].Line != 3 || rows[0].Keys[0] != "At" || rows[0].Text[1] != "a,b" {
		t.Fatalf("%+v %v", rows, err)
	}
	if _, err := rowsOf(t, FormatCSV, "a,b\n1\n"); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("a short line: %v", err)
	}
}

func TestJSONArrayRowsKnowTheirLines(t *testing.T) {
	rows, err := rowsOf(t, FormatJSON, "[\n{\"a\":1},\n{\"a\":2}\n]")
	if err != nil || len(rows) != 2 || rows[0].Line != 2 || rows[1].Line != 3 {
		t.Fatalf("%+v %v", rows, err)
	}
	if _, err := rowsOf(t, FormatJSON, `{"a":1}`); err == nil {
		t.Fatal("an object is not an array")
	}
	if _, err := rowsOf(t, FormatJSON, `[{"a":1}`); err == nil {
		t.Fatal("an unclosed array")
	}
}

func TestParseUnix(t *testing.T) {
	for _, c := range []struct {
		in   string
		ms   bool
		want time.Time
		ok   bool
	}{
		{"1700000000", false, time.Unix(1700000000, 0).UTC(), true},
		{"1700000000.5", false, time.Unix(1700000000, 500_000_000).UTC(), true},
		{"1700000000123", true, time.UnixMilli(1700000000123).UTC(), true},
		{"1700000000123.5", true, time.Unix(0, 1700000000123_500_000).UTC(), true},
		{"abc", false, time.Time{}, false},
		{"-5", false, time.Time{}, false},
	} {
		got, ok := parseUnix(c.in, c.ms)
		if ok != c.ok || (ok && !got.Equal(c.want)) {
			t.Errorf("%q: %v %v, want %v %v", c.in, got, ok, c.want, c.ok)
		}
	}
}
