// Package page holds the one page-cursor format and limit rule of the list
// endpoints. A cursor is opaque to clients: base64url of a small JSON value
// the list defines for itself.
package page

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/Delogon/deskdb/internal/kernel"
)

// maxCursorBytes caps the text of a cursor a client sends back.
const maxCursorBytes = 8192

// Encode writes v as a cursor. A value that cannot be marshalled gives "",
// which reads as the last page; list cursors are plain data and always
// marshal.
func Encode[T any](v T) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// Decode reads a cursor written by Encode. Any text that is not one, or is
// too long, is a kernel.Invalid with one message.
func Decode[T any](s string) (T, error) {
	var v T
	if len(s) > maxCursorBytes {
		return v, errInvalid()
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return v, errInvalid()
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		var zero T
		return zero, errInvalid()
	}
	return v, nil
}

func errInvalid() error { return kernel.Invalid("The cursor is not valid.") }

// Limit returns the page size for a requested n: def when n is not positive,
// and at most max.
func Limit(n, def, max int) int {
	switch {
	case n <= 0:
		return def
	case n > max:
		return max
	}
	return n
}
