// Package naming holds the rules for names a user chooses, and turns a label
// such as "First name" into the name of its column in SQL.
package naming

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"datenbank/internal/kernel"
)

// MaxNameRunes is the longest name a workspace, base, table, field or view
// may have.
const MaxNameRunes = 120

// maxPhysicalRunes is the longest generated SQL name. PostgreSQL allows 63
// bytes; the margin leaves room for a suffix that makes a name unique.
const maxPhysicalRunes = 48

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

// germanSpecials spells letters that have no plain equivalent.
var germanSpecials = strings.NewReplacer(
	"ß", "ss", "ä", "ae", "ö", "oe", "ü", "ue",
)

// Physical turns a label into a name PostgreSQL accepts: lower case, ASCII
// letters, digits and underscores, starting with a letter. "First name"
// becomes first_name and "Größe" becomes groesse.
//
// isTaken reports names already in use, among them PostgreSQL's and the names
// of system columns. A clash gets a number: first_name_2.
func Physical(label string, isTaken func(string) bool) (string, error) {
	var b strings.Builder
	for _, r := range norm.NFD.String(germanSpecials.Replace(strings.ToLower(label))) {
		switch {
		case unicode.Is(unicode.Mn, r):
			// Accent marks are dropped: é becomes e.
			continue
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}

	name := squeezeUnderscores(b.String())
	if strings.HasPrefix(name, "_") {
		name = name[1:]
	}
	if name == "" || name == "_" {
		name = "field"
	}
	if name[0] >= '0' && name[0] <= '9' {
		name = "f_" + name
	}
	name = truncateRunes(name, maxPhysicalRunes)

	if !isTaken(name) {
		return name, nil
	}
	for i := 2; i < 1000; i++ {
		candidate := truncateRunes(name, maxPhysicalRunes-len(strconv.Itoa(i))-1) + "_" + strconv.Itoa(i)
		if !isTaken(candidate) {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("naming: no free name for %q", label)
}

func squeezeUnderscores(s string) string {
	for strings.Contains(s, "__") {
		s = strings.ReplaceAll(s, "__", "_")
	}
	return strings.Trim(s, "_")
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	out := string(runes[:max])
	return strings.TrimRight(out, "_")
}
