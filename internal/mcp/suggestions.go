package mcp

// M8-P20: the open suggestions deskdb_describe_base lists, so that an agent
// can offer them. They come from table health, which gives only those the
// token's owner can act on and no field the token cannot see. A line holds
// names of tables, fields and options and counts, never a value.

import (
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/tablehealth"
)

// maxSuggestions bounds the list; the rest is counted.
const maxSuggestions = 10

type suggestionLine struct {
	Kind   string `json:"kind"`
	Table  string `json:"table"`
	Field  string `json:"field,omitempty"`
	Reason string `json:"reason"`
}

const suggestionsNote = "'suggestions' are changes DeskDB proposes: offer them to the user. A person applies one in the app " +
	"(Suggestions on the base), or, where a schema tool can make the same change, you call it with a dry run first."

// suggestionLines lists the open suggestions of the tables, and how many did
// not fit.
func suggestionLines(h tablehealth.BaseHealth, wanted map[uuid.UUID]bool) (lines []suggestionLine, more int) {
	for _, t := range h.Tables {
		if !wanted[t.TableID] {
			continue
		}
		for _, f := range t.Findings {
			if !f.Suggestion || f.Dismissed {
				continue
			}
			if len(lines) == maxSuggestions {
				more++
				continue
			}
			line := suggestionLine{Kind: f.Kind, Table: t.Name, Reason: suggestionReason(f)}
			if strings.HasPrefix(f.Kind, "automation.candidate.") {
				line.Kind = "automation.candidate"
			}
			// A page is about the table, not about one field.
			if len(f.Fields) > 0 && !strings.HasPrefix(f.Kind, "page.") {
				line.Field = f.Fields[0].Name
				// An automation is about the field it would set.
				if name, ok := f.Evidence["field"].(string); ok {
					line.Field = name
				}
			}
			lines = append(lines, line)
		}
	}
	return lines, more
}

func suggestionReason(f tablehealth.FindingView) string {
	e := func(key string) any { return f.Evidence[key] }
	if id, ok := strings.CutPrefix(f.Kind, "page."); ok {
		return fmt.Sprintf("The tables fit the built-in page %s and no page shows them that way yet.", id)
	}
	switch f.Kind {
	case "links.hierarchy_candidate":
		return fmt.Sprintf("%v links form a tree without loops: could be a hierarchy.", e("links"))
	case "links.reference_candidate":
		return fmt.Sprintf("%v of %v values (%v%%) match %v > %v: could be a link.",
			e("matched"), e("distinct"), e("percent"), e("targetTableName"), e("keyFieldName"))
	case "links.lookup_candidate":
		return fmt.Sprintf("%v of %v linked records hold the value of %v > %v: could be a lookup.",
			e("equal"), e("records"), e("linkFieldName"), e("targetFieldName"))
	case "field.type_candidate":
		return fmt.Sprintf("All %v filled values of %v records fit the type %v.", e("filled"), e("records"), e("type"))
	case "personal.candidate":
		return fmt.Sprintf("Looks like personal data (%v, by %v) and is not marked.", e("kind"), e("by"))
	case "embedding.candidate":
		return fmt.Sprintf("Long text, %v characters on average in %v records: could be searched by meaning.",
			e("averageChars"), e("records"))
	case "table.timeseries_candidate":
		return fmt.Sprintf("%v%% of changes are inserts and %v%% of queries use %v: could be a time series.",
			e("insertPercent"), e("queryPercent"), e("timeField"))
	}
	to := func(set, value string) string {
		if set == "option" {
			return fmt.Sprintf("'%v'", e(value))
		}
		return fmt.Sprint(e(set))
	}
	switch e("pattern") {
	case "followup":
		return fmt.Sprintf("%v of %v times in %v days, after %v became %s, %v was set to %s: could be an automation.",
			e("cases"), e("total"), e("days"), e("triggerField"), to(fmt.Sprint(e("triggerSet")), "triggerValue"),
			e("field"), to(fmt.Sprint(e("set")), "value"))
	case "default":
		return fmt.Sprintf("%v of %v new records got %s in %v: could be a default.",
			e("cases"), e("total"), to(fmt.Sprint(e("set")), "value"), e("field"))
	case "reminder":
		return fmt.Sprintf("%v of %v records passed %v unfinished: could be a reminder.", e("cases"), e("total"), e("dateField"))
	case "form":
		return fmt.Sprintf("%v of %v form submissions were edited within an hour by the same %v people: could notify them.",
			e("cases"), e("total"), e("people"))
	}
	return "See the app."
}
