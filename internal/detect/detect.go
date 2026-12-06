// Package detect notices what kind of data DeskDB is being given and says so
// with reasons (M7-D17). It holds pure functions: a column's values go in,
// a suggestion with the numbers behind it comes out. There is no model call,
// no network and no clock except the one a caller hands in, so the same file
// always gives the same answer.
//
// A suggestion never carries a cell value. Its reasons are counts, shares and
// durations; the columns it names are named by index (the caller knows the
// headers). That is what lets the import dialog and the table health page
// show a suggestion about a personal column without showing the column.
package detect

// Reason is one fact behind a suggestion. Code says which fact; Values are
// its numbers. The words are written by the client, in both languages, so
// that a number is formatted for the reader.
type Reason struct {
	Code   string             `json:"code"`
	Values map[string]float64 `json:"values,omitempty"`
}

func reason(code string, kv ...any) Reason {
	r := Reason{Code: code}
	if len(kv) > 0 {
		r.Values = make(map[string]float64, len(kv)/2)
	}
	for i := 0; i+1 < len(kv); i += 2 {
		key, _ := kv[i].(string)
		switch v := kv[i+1].(type) {
		case int:
			r.Values[key] = float64(v)
		case int64:
			r.Values[key] = float64(v)
		case float64:
			r.Values[key] = v
		}
	}
	return r
}

// Kind is what the values of a column look like, as far as the caller could
// tell from its sample. The detectors never parse values themselves: the
// import knows its locale.
type Kind int

const (
	// KindOther is anything that is not one of the three below: a checkbox,
	// a long text, a link, an e-mail address, a date without a time.
	KindOther Kind = iota
	KindDateTime
	KindNumber
	KindText
)

// Column is one column of a table that is being looked at. At gives the cell
// of a row ("" when empty); it reads the caller's rows in place, so a column
// of fifty thousand cells costs nothing to hand over. Time and Number are
// set by the caller for columns of that kind and say whether a filled cell
// is one.
type Column struct {
	Index int
	Name  string
	Kind  Kind
	At    func(row int) string
	// Time parses a filled cell of a KindDateTime column to Unix
	// milliseconds.
	Time func(row int) (int64, bool)
	// Number parses a filled cell of a KindNumber column.
	Number func(row int) (float64, bool)
}
