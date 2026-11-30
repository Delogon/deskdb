package kernel

import (
	"bytes"
	"encoding/json"
	"errors"
)

// errTrailingData reports a body that goes on after its JSON value.
var errTrailingData = errors.New("unexpected data after the JSON value")

// Unmarshal decodes JSON without losing a digit of a number.
//
// A number that is not decoded into a value of a number type stays as it was
// written, as a json.Number, and is encoded again the same way. The standard
// library's Unmarshal would make it a float64, which silently rounds whatever
// lies past about sixteen significant digits: a long account number, or a
// decimal with many places.
//
// Use this for anything that holds a value of a record, a filter or field
// options. Data that never holds such a value can use the standard library.
func Unmarshal(data []byte, v any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(v); err != nil {
		return err
	}
	if decoder.More() {
		return errTrailingData
	}
	return nil
}
