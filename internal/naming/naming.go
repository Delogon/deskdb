// Package naming holds the rules for names a user chooses, and the names
// under which tables and columns are stored in PostgreSQL (random ids, never
// derived from what a user calls things).
package naming

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Delogon/deskdb/internal/kernel"
)

// MaxNameRunes is the longest name a workspace, base, table, field or view
// may have.
const MaxNameRunes = 120

// Clean trims a name and checks that it is usable: not empty, not only
// spaces, free of control characters, and not too long.
func Clean(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", kernel.Invalid("The name must not be empty.")
	}
	if utf8.RuneCountInString(name) > MaxNameRunes {
		return "", kernel.Invalid(fmt.Sprintf("The name must have at most %d characters.", MaxNameRunes))
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return "", kernel.Invalid("The name must not contain control characters.")
	}
	return name, nil
}

// IsColor reports whether s is empty or a colour written as #rrggbb.
func IsColor(s string) bool {
	if s == "" {
		return true
	}
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for _, c := range s[1:] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// Storage names. A table or a column in PostgreSQL carries no meaning: the
// catalog (pg_class, pg_attribute) is readable by every database role, so a
// name there must not tell what the data is. What people call a table or a
// field lives in deskdb.tables.name and deskdb.fields.name only, and a rename
// never touches PostgreSQL.
const (
	tablePrefix  = "t_"
	columnPrefix = "f_"
	// randomHexLen is the number of hex digits after the prefix.
	randomHexLen = 16
)

// TableName returns a new storage name for a table: t_ and 16 random
// lower-case hex digits.
func TableName() string { return tablePrefix + randomHex() }

// ColumnName returns a new storage name for a column: f_ and 16 random
// lower-case hex digits.
func ColumnName() string { return columnPrefix + randomHex() }

// IsStorageName reports whether name already has the id form of a table or a
// column (t_ or f_ followed by 16 lower-case hex digits).
func IsStorageName(name string) bool {
	if len(name) != 2+randomHexLen || (name[:2] != tablePrefix && name[:2] != columnPrefix) {
		return false
	}
	for _, c := range name[2:] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func randomHex() string {
	var b [randomHexLen / 2]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("naming: no randomness: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}
