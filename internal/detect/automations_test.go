package detect

import (
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
)

var (
	automationNow = time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC)
	automationAda = uuid.MustParse("00000000-0000-0000-0000-00000000000a")
	automationBob = uuid.MustParse("00000000-0000-0000-0000-00000000000b")
	automationEve = uuid.MustParse("00000000-0000-0000-0000-00000000000e")
)

// Fields: 0 status (select), 1 completed (date), 2 owner (collaborator),
// 3 checked (checkbox), 4 at (date and time).
var automationKinds = []AutomationFieldKind{
	AutomationSelect, AutomationDate, AutomationCollaborator, AutomationCheckbox, AutomationDateTime,
}

func automationWrite(record int, actor uuid.UUID, at time.Time, create bool, changes ...AutomationChange) AutomationEvent {
	return AutomationEvent{
		Record: uuid.NewSHA1(uuid.Nil, []byte(strconv.Itoa(record))), Actor: actor, At: at, Create: create, Changes: changes,
	}
}

func automationDate(at time.Time) string { return strconv.Quote(at.Format(time.DateOnly)) }

// automationDone is a history of records set to done, followed (when then is
// not nil) by a second write.
func automationDone(n int, then func(i int, at time.Time) *AutomationEvent) []AutomationEvent {
	var out []AutomationEvent
	for i := range n {
		at := automationNow.Add(-time.Duration(n-i) * time.Hour)
		out = append(out, automationWrite(i, automationAda, at, false, AutomationChange{0, `"done"`}))
		if then != nil {
			if e := then(i, at); e != nil {
				out = append(out, *e)
			}
		}
	}
	return out
}

func TestFollowUpEdits(t *testing.T) {
	today := func(upTo int, delay time.Duration, actor uuid.UUID) func(int, time.Time) *AutomationEvent {
		return func(i int, at time.Time) *AutomationEvent {
			if i >= upTo {
				return nil
			}
			e := automationWrite(i, actor, at.Add(delay), false, AutomationChange{1, automationDate(at.Add(delay))})
			return &e
		}
	}
	got := FollowUpEdits(automationKinds, automationDone(44, today(41, time.Minute, automationAda)), automationNow)
	if len(got) != 1 || got[0].Set != SetToday || got[0].Field != 1 || got[0].Cases != 41 || got[0].Total != 44 {
		t.Fatalf("today: %+v", got)
	}
	if got[0].Recent != 44 || len(got[0].RecentRecords) != 44 {
		t.Errorf("recent: %d %d", got[0].Recent, len(got[0].RecentRecords))
	}
	// Below the share, below the count, too late, and by somebody else.
	for name, events := range map[string][]AutomationEvent{
		"share":  automationDone(44, today(34, time.Minute, automationAda)),
		"count":  automationDone(9, today(9, time.Minute, automationAda)),
		"late":   automationDone(20, today(20, 11*time.Minute, automationAda)),
		"person": automationDone(20, today(20, time.Minute, automationBob)),
	} {
		if got := FollowUpEdits(automationKinds, events, automationNow); len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// "Myself" is preferred to the fixed member they are.
	got = FollowUpEdits(automationKinds, automationDone(12, func(i int, at time.Time) *AutomationEvent {
		e := automationWrite(i, automationAda, at, false, AutomationChange{2, strconv.Quote(automationAda.String())})
		return &e
	}), automationNow)
	if len(got) != 1 || got[0].Set != SetActor || got[0].Value != "" {
		t.Fatalf("actor: %+v", got)
	}
	// Now, and a fixed value set in the same save (one direction only).
	got = FollowUpEdits(automationKinds, automationDone(12, func(i int, at time.Time) *AutomationEvent {
		e := automationWrite(i, automationAda, at.Add(time.Second), false,
			AutomationChange{4, strconv.Quote(at.Format(time.RFC3339Nano))}, AutomationChange{3, "true"})
		return &e
	}), automationNow)
	if len(got) != 2 || got[0].Set != SetValue || got[0].Field != 3 || got[0].TriggerField != 0 || got[1].Set != SetNow {
		t.Fatalf("now and checkbox: %+v", got)
	}
}

func TestDefaultsOnCreate(t *testing.T) {
	history := func(n, filled int, value func(at time.Time) AutomationChange) []AutomationEvent {
		var out []AutomationEvent
		for i := range n {
			at := automationNow.Add(-time.Duration(n-i) * time.Hour)
			out = append(out, automationWrite(i, automationAda, at, true))
			if i < filled {
				out = append(out, automationWrite(i, automationAda, at.Add(time.Minute), false, value(at)))
			}
		}
		return out
	}
	creator := func(time.Time) AutomationChange {
		return AutomationChange{2, strconv.Quote(automationAda.String())}
	}
	got := DefaultsOnCreate(automationKinds, history(20, 16, creator), automationNow)
	if len(got) != 1 || got[0].Set != SetCreator || got[0].Cases != 16 || got[0].Total != 20 {
		t.Fatalf("creator: %+v", got)
	}
	got = DefaultsOnCreate(automationKinds, history(25, 25, func(time.Time) AutomationChange {
		return AutomationChange{0, `"todo"`}
	}), automationNow)
	if len(got) != 1 || got[0].Set != SetValue || got[0].Value != `"todo"` {
		t.Fatalf("fixed: %+v", got)
	}
	got = DefaultsOnCreate(automationKinds, history(20, 20, func(at time.Time) AutomationChange {
		return AutomationChange{1, automationDate(at)}
	}), automationNow)
	if len(got) != 1 || got[0].Set != SetToday {
		t.Fatalf("today: %+v", got)
	}
	for name, events := range map[string][]AutomationEvent{
		"share":     history(20, 15, creator),
		"count":     history(19, 19, creator),
		"unchecked": history(25, 25, func(time.Time) AutomationChange { return AutomationChange{3, "false"} }),
	} {
		if got := DefaultsOnCreate(automationKinds, events, automationNow); len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestFormFollowUp(t *testing.T) {
	history := func(n, edited int, delay time.Duration, editor func(i int) uuid.UUID) []AutomationEvent {
		var out []AutomationEvent
		for i := range n {
			at := automationNow.Add(-time.Duration(n-i) * 3 * time.Hour)
			e := automationWrite(i, uuid.Nil, at, true)
			e.Form = true
			out = append(out, e)
			if i < edited {
				out = append(out, automationWrite(i, editor(i), at.Add(delay), false, AutomationChange{0, `"seen"`}))
			}
		}
		return out
	}
	two := func(i int) uuid.UUID { return []uuid.UUID{automationAda, automationBob}[i%2] }
	got := FormFollowUp(history(10, 7, 30*time.Minute, two), automationNow)
	if got == nil || got.Cases != 7 || got.Total != 10 || len(got.Recipients) != 2 || got.Recipients[0] != automationAda {
		t.Fatalf("form: %+v", got)
	}
	// Too few edited, too late, too few submissions, too many hands.
	many := func(i int) uuid.UUID { return uuid.NewSHA1(automationEve, []byte(strconv.Itoa(i))) }
	for name, events := range map[string][]AutomationEvent{
		"share":   history(10, 6, time.Minute, two),
		"late":    history(10, 10, 2*time.Hour, two),
		"count":   history(9, 9, time.Minute, two),
		"editors": history(10, 10, time.Minute, many),
	} {
		if got := FormFollowUp(events, automationNow); got != nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestOverdueAndNames(t *testing.T) {
	if !OftenOverdue(10, 33) || OftenOverdue(9, 9) || OftenOverdue(10, 34) {
		t.Error("overdue thresholds")
	}
	if !IsFinalStatus("Done ✅") || !IsFinalStatus("Erledigt") || IsFinalStatus("In progress") || IsFinalStatus("Not done") {
		t.Error("final status")
	}
	if DueDateRank("Due date") != 2 || DueDateRank("Fällig am") != 2 || DueDateRank("Date") != 1 || DueDateRank("Start date") != 0 {
		t.Error("due date names")
	}
}
