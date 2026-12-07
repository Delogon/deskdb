package ingest

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

// Format is the body format of a request.
type Format int

// The body formats, chosen by content type.
const (
	FormatNDJSON Format = iota + 1
	FormatCSV
	FormatJSON
)

// formatOf chooses the format from a Content-Type header; ok is false for
// one the endpoint does not read.
func formatOf(contentType string) (Format, bool) {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	switch ct {
	case "application/x-ndjson", "application/ndjson", "application/jsonl", "application/x-jsonlines", "application/jsonlines":
		return FormatNDJSON, true
	case "text/csv", "application/csv":
		return FormatCSV, true
	case "application/json":
		return FormatJSON, true
	}
	return 0, false
}

// Row is one reading as it was written: JSON values by key, or the text of
// the cells of a CSV row, in the order of the header.
type Row struct {
	// Line is the line of the body the row starts on.
	Line int
	// Keys names the values: the keys of a JSON object, or the header.
	Keys []string
	// Raw holds the JSON values (JSON formats); Text the cells (CSV).
	Raw  []json.RawMessage
	Text []string
	CSV  bool
}

// reader yields the rows of a body one by one, as a stream. Next returns
// io.EOF after the last row.
type reader interface {
	Next() (Row, error)
}

// problemError is a row (or the body) that cannot be read, with its line.
type problemError struct {
	line int
	msg  string
	// skip is set when the next row can still be read.
	skip bool
}

func (e *problemError) Error() string { return fmt.Sprintf("line %d: %s", e.line, e.msg) }

// maxLine is the longest line of an NDJSON body.
const maxLine = 1 << 20

func newReader(f Format, r io.Reader, delimiter rune) (reader, error) {
	switch f {
	case FormatNDJSON:
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64<<10), maxLine)
		return &ndjsonReader{sc: sc}, nil
	case FormatCSV:
		cr := csv.NewReader(r)
		cr.Comma = delimiter
		cr.FieldsPerRecord = -1
		cr.ReuseRecord = true
		cr.LazyQuotes = false
		return &csvReader{r: cr}, nil
	default:
		return &arrayReader{r: &lineReader{r: r}}, nil
	}
}

// ---------------------------------------------------------------- NDJSON

type ndjsonReader struct {
	sc   *bufio.Scanner
	line int
}

func (n *ndjsonReader) Next() (Row, error) {
	for n.sc.Scan() {
		n.line++
		b := bytes.TrimSpace(n.sc.Bytes())
		if len(b) == 0 {
			continue
		}
		return objectRow(n.line, b)
	}
	if err := n.sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return Row{}, &problemError{line: n.line + 1, msg: "A line is longer than 1 MB."}
		}
		return Row{}, err
	}
	return Row{}, io.EOF
}

func objectRow(line int, b []byte) (Row, error) {
	if b[0] != '{' {
		return Row{}, &problemError{line: line, msg: "A reading is a JSON object.", skip: true}
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(b, &obj); err != nil {
		return Row{}, &problemError{line: line, msg: "This is not valid JSON.", skip: true}
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	raw := make([]json.RawMessage, len(keys))
	for i, k := range keys {
		raw[i] = obj[k]
	}
	return Row{Line: line, Keys: keys, Raw: raw}, nil
}

// ---------------------------------------------------------------- CSV

type csvReader struct {
	r      *csv.Reader
	header []string
}

func (c *csvReader) Next() (Row, error) {
	for {
		rec, err := c.r.Read()
		if errors.Is(err, io.EOF) {
			return Row{}, io.EOF
		}
		line, _ := c.r.FieldPos(0)
		if err != nil {
			var pe *csv.ParseError
			if errors.As(err, &pe) {
				return Row{}, &problemError{line: pe.StartLine, msg: "This line is not valid CSV."}
			}
			return Row{}, err
		}
		if c.header == nil {
			c.header = make([]string, len(rec))
			for i, h := range rec {
				c.header[i] = strings.TrimPrefix(strings.TrimSpace(h), "\xef\xbb\xbf")
			}
			if len(c.header) == 0 || (len(c.header) == 1 && c.header[0] == "") {
				return Row{}, &problemError{line: line, msg: "The first line must name the columns."}
			}
			continue
		}
		if len(rec) == 1 && strings.TrimSpace(rec[0]) == "" {
			continue // a blank line
		}
		if len(rec) != len(c.header) {
			return Row{}, &problemError{line: line, msg: fmt.Sprintf("This line has %d values, the header has %d columns.", len(rec), len(c.header))}
		}
		return Row{Line: line, Keys: c.header, Text: rec, CSV: true}, nil
	}
}

// ---------------------------------------------------------------- JSON array

// lineReader counts the line breaks it reads, to tell the line of an offset.
type lineReader struct {
	r      io.Reader
	breaks []int64
	pos    int64
}

func (l *lineReader) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	for i := 0; i < n; i++ {
		if p[i] == '\n' {
			l.breaks = append(l.breaks, l.pos+int64(i))
		}
	}
	l.pos += int64(n)
	return n, err
}

// lineAt is the line (from 1) of a byte offset.
func (l *lineReader) lineAt(off int64) int {
	return sort.Search(len(l.breaks), func(i int) bool { return l.breaks[i] >= off }) + 1
}

type arrayReader struct {
	r     *lineReader
	dec   *json.Decoder
	begun bool
}

func (a *arrayReader) Next() (Row, error) {
	if !a.begun {
		a.dec = json.NewDecoder(a.r)
		tok, err := a.dec.Token()
		if err != nil {
			return Row{}, &problemError{line: 1, msg: "The body must be a JSON array of readings."}
		}
		if d, ok := tok.(json.Delim); !ok || d != '[' {
			return Row{}, &problemError{line: 1, msg: "The body must be a JSON array of readings."}
		}
		a.begun = true
	}
	if !a.dec.More() {
		if _, err := a.dec.Token(); err != nil {
			return Row{}, &problemError{line: a.r.lineAt(a.dec.InputOffset()), msg: "The JSON array is not closed."}
		}
		return Row{}, io.EOF
	}
	var obj map[string]json.RawMessage
	err := a.dec.Decode(&obj)
	line := a.r.lineAt(a.dec.InputOffset())
	if err != nil {
		var ute *json.UnmarshalTypeError
		if errors.As(err, &ute) {
			return Row{}, &problemError{line: line, msg: "A reading is a JSON object."}
		}
		return Row{}, &problemError{line: line, msg: "This is not valid JSON."}
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	raw := make([]json.RawMessage, len(keys))
	for i, k := range keys {
		raw[i] = obj[k]
	}
	return Row{Line: line, Keys: keys, Raw: raw}, nil
}
