package admin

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

// plain is a finding without numbers.
func plain(s string) Finding { return func([]any) string { return s } }

// format is a finding whose values come from Result.Args.
func format(layout string) Finding {
	return func(args []any) string { return fmt.Sprintf(layout, args...) }
}

func disks(args []any) []diskShare {
	if len(args) == 0 {
		return nil
	}
	d, _ := args[0].([]diskShare)
	return d
}

func diskNameDE(name string) string {
	if name == "data" {
		return "Daten"
	}
	return "Backups"
}

// decimal formats a number with a German decimal comma.
func decimal(v float64, places int) string {
	return strings.Replace(fmt.Sprintf("%.*f", places, v), ".", ",", 1)
}

// errorDE is the finding of a check that could not run (Evaluate).
var errorDE = format("Die Prüfung konnte nicht ausgeführt werden: %v")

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
			r.Detail = safeFinding(f, r.args, r.Detail)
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

// M5-S02: health checks of the database and its storage.

// num converts a finding's value to a float; anything else is zero.
func num(v any) float64 {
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

// wraparoundDE writes the age finding in German, with the hint appended.
func wraparoundDE(a []any, hint string) string {
	return fmt.Sprintf("Alter der Transaktions-ID %s Mrd., Alter der Multixacts %s Mrd. (der Stopp liegt bei etwa 2,1 Mrd.).%s",
		decimal(num(a[0])/1e9, 2), decimal(num(a[1])/1e9, 2), hint)
}
