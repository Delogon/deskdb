// M8-P19: patterns in a table's record history that an automation or a
// default value would save somebody the work of. Pure functions, like the
// rest of the package: the events go in, counts come out.

package detect

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// The thresholds of the patterns.
const (
	// FollowUpWindow is how soon after a change (or a creation) the second
	// value is set for it to count.
	FollowUpWindow = 10 * time.Minute
	// FollowUpMinCases and FollowUpShare: a follow-up edit was made at least
	// this often, and in at least this share of the changes.
	FollowUpMinCases = 10
	FollowUpShare    = 0.8
	// DefaultMinRecords and DefaultShare: the new records it takes, and the
	// share of them that got the value.
	DefaultMinRecords = 20
	DefaultShare      = 0.8
	// Form follow-up: at least FormMinSubmissions submissions, at least
	// FormShare of them edited within FormWindow by at most FormMaxEditors
	// people, each of whom edited at least FormEditorShare of all.
	FormWindow         = time.Hour
	FormMinSubmissions = 10
	FormShare          = 0.7
	FormMaxEditors     = 3
	FormEditorShare    = 0.2
	// Overdue: at least OverdueMinRecords records, and OverdueShare of those
	// whose date passed, were not finished by then.
	OverdueMinRecords = 10
	OverdueShare      = 0.3
	// AutomationsRecent is the time the dry run looks back over, and
	// automationsMaxRecent the records of it that are kept.
	AutomationsRecent    = 30 * 24 * time.Hour
	automationsMaxRecent = 200
	// nowSlack is how far a date-and-time value may be from the change that
	// set it to count as "now".
	automationsNowSlack = 2 * time.Minute
)

// AutomationFieldKind is what a field of the history is.
type AutomationFieldKind int

// The kinds of field the patterns look at.
const (
	AutomationSelect AutomationFieldKind = iota
	AutomationCheckbox
	AutomationDate
	AutomationDateTime
	AutomationCollaborator
)

// AutomationChange is one value a write set: the index of the field and the
// value in canonical JSON, empty when the field was cleared.
type AutomationChange struct {
	Field int
	Value string
}

// AutomationEvent is one history entry of a record, made by a person.
type AutomationEvent struct {
	Record uuid.UUID
	// Actor is who wrote; zero for an anonymous form submission.
	Actor uuid.UUID
	// At is when, in the time zone whose days the dates of the table count.
	At     time.Time
	Create bool
	// Form is a record submitted through a form.
	Form    bool
	Changes []AutomationChange
}

// What a suggested value is.
const (
	SetToday   = "today"   // the date of the change
	SetNow     = "now"     // the time of the change
	SetActor   = "actor"   // the person who made the change
	SetCreator = "creator" // the person who created the record
	SetValue   = "value"   // Value, as it is
)

// The patterns.
const (
	PatternFollowUp = "followup"
	PatternDefault  = "default"
	PatternReminder = "reminder"
	PatternForm     = "form"
)

// AutomationPattern is one thing people repeat.
type AutomationPattern struct {
	Pattern string
	// TriggerField and TriggerValue: "when this field becomes that value"
	// (follow-up only; TriggerField is -1 otherwise).
	TriggerField int
	TriggerValue string
	// Field is the field that gets set, -1 when none.
	Field int
	Set   string
	Value string
	// Cases of Total: how often it happened.
	Cases, Total int
	// Recent is how often the automation would have run in the last 30
	// days, and RecentRecords which records, newest first.
	Recent        int
	RecentRecords []uuid.UUID
	// Recipients are who to notify (form follow-up).
	Recipients []uuid.UUID
}

type automationKey struct {
	a     int
	v     string
	b     int
	set   string
	value string
}

type automationRecent struct {
	n       int
	records []uuid.UUID // oldest first
}

func (r *automationRecent) add(now, at time.Time, record uuid.UUID) {
	if at.Before(now.Add(-AutomationsRecent)) {
		return
	}
	r.n++
	r.records = append(r.records, record)
}

func (r *automationRecent) newest() []uuid.UUID {
	seen := map[uuid.UUID]bool{}
	var out []uuid.UUID
	for i := len(r.records) - 1; i >= 0 && len(out) < automationsMaxRecent; i-- {
		if !seen[r.records[i]] {
			seen[r.records[i]] = true
			out = append(out, r.records[i])
		}
	}
	return out
}

// automationByRecord groups events (oldest first) by record, records in the
// order of their first event.
func automationByRecord(events []AutomationEvent) [][]*AutomationEvent {
	at := map[uuid.UUID]int{}
	var out [][]*AutomationEvent
	for i := range events {
		e := &events[i]
		n, ok := at[e.Record]
		if !ok {
			n = len(out)
			at[e.Record] = n
			out = append(out, nil)
		}
		out[n] = append(out[n], e)
	}
	return out
}

// automationSets are the ways the value of a change can be described: a date
// is today when it is the day of at in the time zone of at. at and person are those of the change: who counts as "me".
func automationSets(kind AutomationFieldKind, value string, at time.Time, person uuid.UUID, me string) [][2]string {
	if value == "" {
		return nil
	}
	switch kind {
	case AutomationDate:
		if value == strconv.Quote(at.Format(time.DateOnly)) {
			return [][2]string{{SetToday, ""}}
		}
	case AutomationDateTime:
		t, err := time.Parse(time.RFC3339Nano, strings.Trim(value, `"`))
		if err == nil && t.Sub(at).Abs() <= automationsNowSlack {
			return [][2]string{{SetNow, ""}}
		}
	case AutomationCollaborator:
		out := [][2]string{{SetValue, value}}
		if person != uuid.Nil && value == strconv.Quote(person.String()) {
			out = append(out, [2]string{me, ""})
		}
		return out
	default:
		return [][2]string{{SetValue, value}}
	}
	return nil
}

// automationBest picks, for each target (a, v, b), the description that
// holds most often; "me", today and now win over a fixed value on a tie.
func automationBest(counts map[automationKey]int) []automationKey {
	best := map[automationKey]automationKey{}
	for k, n := range counts {
		t := automationKey{a: k.a, v: k.v, b: k.b}
		old, ok := best[t]
		switch {
		case !ok || n > counts[old]:
			best[t] = k
		case n == counts[old] && (old.set == SetValue && k.set != SetValue || k.set == old.set && k.value < old.value):
			best[t] = k
		}
	}
	out := make([]automationKey, 0, len(best))
	for _, k := range best {
		out = append(out, k)
	}
	slices.SortFunc(out, func(x, y automationKey) int {
		if x.a != y.a {
			return x.a - y.a
		}
		if x.v != y.v {
			return strings.Compare(x.v, y.v)
		}
		return x.b - y.b
	})
	return out
}

// FollowUpEdits finds "A became v, and the same person then set B": events
// are oldest first, kinds names the fields.
func FollowUpEdits(kinds []AutomationFieldKind, events []AutomationEvent, now time.Time) []AutomationPattern {
	type trigger struct {
		a int
		v string
	}
	total := map[trigger]int{}
	recent := map[trigger]*automationRecent{}
	counts := map[automationKey]int{}
	for _, rec := range automationByRecord(events) {
		for i, e := range rec {
			if e.Create || e.Actor == uuid.Nil {
				continue
			}
			for _, c := range e.Changes {
				if c.Value == "" || (kinds[c.Field] != AutomationSelect && kinds[c.Field] != AutomationCheckbox) {
					continue
				}
				tr := trigger{c.Field, c.Value}
				total[tr]++
				if recent[tr] == nil {
					recent[tr] = &automationRecent{}
				}
				recent[tr].add(now, e.At, e.Record)
				done := map[int]bool{c.Field: true}
				for _, f := range rec[i:] {
					if f.At.Sub(e.At) > FollowUpWindow {
						break
					}
					if f.Actor != e.Actor {
						continue
					}
					for _, d := range f.Changes {
						if done[d.Field] || d.Value == "" {
							continue
						}
						done[d.Field] = true
						for _, s := range automationSets(kinds[d.Field], d.Value, f.At, e.Actor, SetActor) {
							counts[automationKey{c.Field, c.Value, d.Field, s[0], s[1]}]++
						}
					}
				}
			}
		}
	}
	var out []AutomationPattern
	for _, k := range automationBest(counts) {
		tr := trigger{k.a, k.v}
		n, all := counts[k], total[tr]
		if n < FollowUpMinCases || float64(n) < FollowUpShare*float64(all) {
			continue
		}
		out = append(out, AutomationPattern{
			Pattern: PatternFollowUp, TriggerField: k.a, TriggerValue: k.v, Field: k.b, Set: k.set, Value: k.value,
			Cases: n, Total: all, Recent: recent[tr].n, RecentRecords: recent[tr].newest(),
		})
	}
	return automationDirect(automationOneWay(out))
}

// automationDirect drops "when B, set C" where B is itself what "when A"
// sets along with C: A is the change people make.
func automationDirect(in []AutomationPattern) []AutomationPattern {
	follows := func(p AutomationPattern) bool {
		for _, q := range in {
			if q.Field != p.TriggerField || q.Set != SetValue || q.Value != p.TriggerValue {
				continue
			}
			for _, r := range in {
				if r.TriggerField == q.TriggerField && r.TriggerValue == q.TriggerValue && r.Field == p.Field && r.Set == p.Set && r.Value == p.Value {
					return true
				}
			}
		}
		return false
	}
	out := in[:0:0]
	for _, p := range in {
		if !follows(p) {
			out = append(out, p)
		}
	}
	return out
}

// automationOneWay drops the mirror image of a pattern: two values saved
// together are "A then B" and "B then A" alike. The stronger stays.
func automationOneWay(in []AutomationPattern) []AutomationPattern {
	mirrors := func(a, b AutomationPattern) bool {
		return a.TriggerField == b.Field && a.Field == b.TriggerField &&
			a.Set == SetValue && b.Set == SetValue && a.TriggerValue == b.Value && a.Value == b.TriggerValue
	}
	out := in[:0:0]
	for i, p := range in {
		beaten := false
		for j, q := range in {
			if i != j && mirrors(p, q) && (q.Cases > p.Cases || q.Cases == p.Cases && j < i) {
				beaten = true
			}
		}
		if !beaten {
			out = append(out, p)
		}
	}
	return out
}

// DefaultsOnCreate finds a field that new records nearly always get the same
// value in: the creator, today, now or a fixed value, within FollowUpWindow
// of their creation.
func DefaultsOnCreate(kinds []AutomationFieldKind, events []AutomationEvent, now time.Time) []AutomationPattern {
	total := 0
	recent := &automationRecent{}
	counts := map[automationKey]int{}
	for _, rec := range automationByRecord(events) {
		first := rec[0]
		if !first.Create {
			continue
		}
		total++
		recent.add(now, first.At, first.Record)
		// The value each field had at the end of the window.
		last := map[int]*AutomationEvent{}
		values := map[int]string{}
		for _, e := range rec {
			if e.At.Sub(first.At) > FollowUpWindow {
				break
			}
			for _, c := range e.Changes {
				last[c.Field], values[c.Field] = e, c.Value
			}
		}
		for field, v := range values {
			if kinds[field] == AutomationCheckbox && v == "false" {
				continue // unchecked is what a checkbox is anyway
			}
			for _, s := range automationSets(kinds[field], v, last[field].At, first.Actor, SetCreator) {
				counts[automationKey{a: -1, b: field, set: s[0], value: s[1]}]++
			}
		}
	}
	if total < DefaultMinRecords {
		return nil
	}
	var out []AutomationPattern
	for _, k := range automationBest(counts) {
		if n := counts[k]; float64(n) >= DefaultShare*float64(total) {
			out = append(out, AutomationPattern{
				Pattern: PatternDefault, TriggerField: -1, Field: k.b, Set: k.set, Value: k.value,
				Cases: n, Total: total, Recent: recent.n, RecentRecords: recent.newest(),
			})
		}
	}
	return out
}

// FormFollowUp finds a form whose new records the same few people edit soon
// after. The events are those of the one table the form fills.
func FormFollowUp(events []AutomationEvent, now time.Time) *AutomationPattern {
	total := 0
	recent := &automationRecent{}
	var edited []map[uuid.UUID]bool
	records := map[uuid.UUID]int{} // editor to the records they edited
	for _, rec := range automationByRecord(events) {
		first := rec[0]
		if !first.Create || !first.Form {
			continue
		}
		total++
		recent.add(now, first.At, first.Record)
		editors := map[uuid.UUID]bool{}
		for _, e := range rec[1:] {
			if e.At.Sub(first.At) > FormWindow {
				break
			}
			if e.Actor != uuid.Nil && e.Actor != first.Actor && !editors[e.Actor] {
				editors[e.Actor] = true
				records[e.Actor]++
			}
		}
		edited = append(edited, editors)
	}
	if total < FormMinSubmissions {
		return nil
	}
	var people []uuid.UUID
	for id, n := range records {
		if float64(n) >= FormEditorShare*float64(total) {
			people = append(people, id)
		}
	}
	slices.SortFunc(people, func(a, b uuid.UUID) int {
		if records[a] != records[b] {
			return records[b] - records[a]
		}
		return strings.Compare(a.String(), b.String())
	})
	people = people[:min(len(people), FormMaxEditors)]
	covered := 0
	for _, editors := range edited {
		if slices.ContainsFunc(people, func(id uuid.UUID) bool { return editors[id] }) {
			covered++
		}
	}
	if len(people) == 0 || float64(covered) < FormShare*float64(total) {
		return nil
	}
	return &AutomationPattern{
		Pattern: PatternForm, TriggerField: -1, Field: -1, Cases: covered, Total: total,
		Recent: recent.n, RecentRecords: recent.newest(), Recipients: people,
	}
}

// OftenOverdue reports whether late of passed records is often.
func OftenOverdue(late, passed int) bool {
	return late >= OverdueMinRecords && float64(late) >= OverdueShare*float64(passed)
}

var automationDoneWords = map[string]bool{
	"done": true, "completed": true, "complete": true, "closed": true, "finished": true, "resolved": true,
	"cancelled": true, "canceled": true, "archived": true, "shipped": true, "paid": true, "rejected": true,
	"erledigt": true, "fertig": true, "abgeschlossen": true, "geschlossen": true, "abgebrochen": true,
	"storniert": true, "bezahlt": true, "archiviert": true, "abgelehnt": true,
}

// IsFinalStatus reports whether a select option's name says that nothing is
// left to do.
func IsFinalStatus(name string) bool {
	return automationDoneWords[strings.ToLower(strings.Trim(name, " \t.!✓✔✅"))]
}

var (
	automationDueWords    = []string{"due", "deadline", "fällig", "faellig", "frist", "until", "end date", "enddatum", "termin"}
	automationNotDueWords = []string{"start", "begin", "creat", "erstellt", "angelegt", "birth", "geburt", "done", "completed", "erledigt", "abgeschlossen"}
)

// DueDateRank ranks a date field as the date something is due: 2 by its
// name, 1 when the name says nothing, 0 when it names another date.
func DueDateRank(name string) int {
	n := strings.ToLower(name)
	has := func(words []string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(n, w) })
	}
	switch {
	case has(automationNotDueWords):
		return 0
	case has(automationDueWords):
		return 2
	}
	return 1
}
