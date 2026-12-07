package scorecard

import (
	"fmt"
	"strings"

	"github.com/Delogon/deskdb/internal/kernel"
)

// The scorecard's sentences are written in English and German on each Check
// (TitleDE, WhyDE, FindingsDE by the finding's code). A check without German
// keeps its English text. German is the one translation; adding another
// language is one more set of fields, see docs/TRANSLATING.md.

// Finding writes a finding from the values in Result.Args.
type Finding func(args []any) string

// Plain is a finding without numbers.
func Plain(s string) Finding { return func([]any) string { return s } }

// Format is a finding whose values come from Result.Args.
func Format(layout string) Finding {
	return func(args []any) string { return fmt.Sprintf(layout, args...) }
}

// Decimal formats a number with a German decimal comma.
func Decimal(v float64, places int) string {
	return strings.Replace(fmt.Sprintf("%.*f", places, v), ".", ",", 1)
}

// Num converts a finding's value to a float; anything else is zero.
func Num(v any) float64 {
	switch n := v.(type) {
	case int64:
		return float64(n)
	case int:
		return float64(n)
	case float64:
		return n
	}
	return 0
}

// errorDE is the finding of a check that could not run (Evaluate).
var errorDE = Format("Die Prüfung konnte nicht ausgeführt werden: %v")

// Localize returns the rows written in the language the request asked for
// (an Accept-Language value or a language tag). Anything without a
// translation stays English.
func (s *Scorecard) Localize(rows []ScorecardRow, acceptLanguage string) []ScorecardRow {
	if kernel.LangFromAccept(acceptLanguage) != "de" {
		return rows
	}
	byID := map[string]Check{}
	for _, c := range s.Checks() {
		byID[c.ID] = c
	}
	out := make([]ScorecardRow, len(rows))
	for i, r := range rows {
		c := byID[r.ID]
		if c.TitleDE != "" {
			r.Title, r.Why = c.TitleDE, c.WhyDE
		}
		f, ok := c.FindingsDE[r.Code]
		if !ok && r.Code == "error" {
			f, ok = errorDE, true
		}
		if ok {
			r.Detail = safeFinding(f, r.Args, r.Detail)
		}
		out[i] = r
	}
	return out
}

// safeFinding keeps the English sentence if a translation does not fit the
// values (a check changed its arguments without the table following).
func safeFinding(f Finding, args []any, english string) (out string) {
	defer func() {
		if recover() != nil || strings.Contains(out, "%!") {
			out = english
		}
	}()
	return f(args)
}
