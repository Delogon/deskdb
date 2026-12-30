package templates

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

// Fit is how one template goes with the tables of a base.
type Fit struct {
	// Template is the template's id, such as "task_tracker".
	Template string
	// Complete says that every table the template needs was found.
	Complete bool
	// Tables maps a slot, such as "tasks", to the table chosen for it.
	Tables map[string]uuid.UUID
	// Fields maps "slot.field", such as "tasks.due", to a field.
	Fields map[string]uuid.UUID
	// Missing are the slots no table fits.
	Missing []string
	// Score ranks fits: names that say what a table or field is count more.
	Score int
	// Meant says that the fit is complete and good enough to be suggested
	// unasked. A table with a status, an address or a number alone is not.
	Meant bool
}

// Match reports, for every template that can be chosen and in the order they
// are offered, which of the tables fit it and how. It reads names, types,
// select options and storage only, and changes nothing. Pass the tables with
// the fields that the person may see.
func Match(list []tables.Table) []Fit {
	var out []Fit
	for _, t := range all {
		if !t.hidden {
			out = append(out, matchTemplate(t, list, nil))
		}
	}
	return out
}

// matchTemplate fills the slots of one template. pinned names the table of a
// slot; no other table is then tried for it.
func matchTemplate(t template, list []tables.Table, pinned map[string]uuid.UUID) Fit {
	out := Fit{Template: t.id, Tables: map[string]uuid.UUID{}, Fields: map[string]uuid.UUID{}}
	taken := map[uuid.UUID]bool{}
	for _, id := range pinned {
		taken[id] = true
	}
	for _, s := range t.slots {
		var best tables.Table
		var bestFields map[string]uuid.UUID
		bestScore := 0
		for _, table := range list {
			if id, ok := pinned[s.key]; ok && id != table.ID || !ok && taken[table.ID] {
				continue
			}
			fields, score, ok := matchSlot(s, table, out.Tables)
			if ok && score > bestScore {
				best, bestFields, bestScore = table, fields, score
			}
		}
		if bestScore == 0 {
			out.Missing = append(out.Missing, s.key)
			continue
		}
		taken[best.ID] = true
		out.Tables[s.key], out.Score = best.ID, out.Score+bestScore
		for key, id := range bestFields {
			out.Fields[s.key+"."+key] = id
		}
	}
	out.Complete = len(out.Missing) == 0
	out.Meant = out.Complete && out.Score >= t.minScore &&
		(!t.byName || slices.ContainsFunc(list, func(x tables.Table) bool {
			return x.ID == out.Tables[t.slots[0].key] && named(x.Name, t.slots[0].hints)
		}))
	return out
}

// matchSlot says which fields of the table fill the slot. found are the
// tables of the slots before it, for links.
func matchSlot(s slot, t tables.Table, found map[string]uuid.UUID) (map[string]uuid.UUID, int, bool) {
	if s.timeSeries != t.IsTimeSeries() || t.Storage.Kind == tables.StorageSummary {
		return nil, 0, false
	}
	out, used, score := map[string]uuid.UUID{}, map[uuid.UUID]bool{}, 1
	if named(t.Name, s.hints) {
		score += 20
	}
	for _, want := range s.fields {
		var pick uuid.UUID
		best := 0
		for _, f := range t.Fields {
			if used[f.ID] {
				continue
			}
			if got := fieldScore(s, want, t, f, found); got > best {
				pick, best = f.ID, got
			}
		}
		if best == 0 {
			if want.optional {
				continue
			}
			return nil, 0, false
		}
		out[want.key], used[pick], score = pick, true, score+best
	}
	return out, score, true
}

// fieldScore is how well a field fills a placeholder; 0 is not at all.
func fieldScore(s slot, want fieldSlot, t tables.Table, f tables.Field, found map[string]uuid.UUID) int {
	if s.timeSeries {
		series := slices.Contains(t.Storage.SeriesFieldIDs, f.ID)
		isTime := t.IsTimeField(f.ID)
		switch want.key {
		case "time":
			return score(isTime, 1)
		case "series":
			return score(series && (f.Type == fieldtypes.Text || f.Type == fieldtypes.SingleSelect), 1)
		default:
			return score(!series && !isTime && f.Type == fieldtypes.Number, 1)
		}
	}
	if want.primary {
		return score(f.IsPrimary, 1)
	}
	if f.Type != want.typ && !slices.Contains(want.also, f.Type) {
		return 0
	}
	options, _ := fieldtypes.SelectOptionsOf(f.Options)
	if want.typ == fieldtypes.SingleSelect && f.Type == fieldtypes.SingleSelect && len(options) < 2 {
		return 0
	}
	if want.link != "" && linkTarget(f) != found[want.link] {
		return 0
	}
	switch {
	case named(f.Name, want.hints):
		return 10
	// A field of the very type wanted, such as an email field, says itself
	// what it is.
	case want.needsHint && want.alsoWithout != nil && f.Type == want.typ && want.typ == fieldtypes.Email:
		return 5
	case want.needsHint && (want.alsoWithout == nil || !want.alsoWithout(options)):
		return 0
	}
	return 2
}

func score(ok bool, n int) int {
	if ok {
		return n
	}
	return 0
}

func named(name string, hints []string) bool {
	name = strings.ToLower(name)
	return slices.ContainsFunc(hints, func(h string) bool { return strings.Contains(name, h) })
}

// linkTarget is the table a link field points at, or the nil id.
func linkTarget(f tables.Field) uuid.UUID {
	var o struct {
		TargetTableID uuid.UUID `json:"targetTableId"`
	}
	_ = json.Unmarshal(f.Options, &o)
	return o.TargetTableID
}
