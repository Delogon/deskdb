package integration

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

// otherDay is a time zone in which today is another day than in UTC, whatever
// the time is.
func otherDay(t *testing.T) *time.Location {
	t.Helper()
	name := "Pacific/Pago_Pago" // UTC-11
	if time.Now().UTC().Hour() >= 11 {
		name = "Pacific/Kiritimati" // UTC+14
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func (f *suggestFixture) zone(loc *time.Location) {
	f.t.Helper()
	if _, err := f.s.pool.Exec(context.Background(), `UPDATE deskdb.workspaces SET time_zone = $2 WHERE id = $1`, f.ws.ID, loc.String()); err != nil {
		f.t.Fatal(err)
	}
}

// Somebody who writes today's date writes the date where they are, and the
// automation that takes it over has to write the same.
func TestSuggestedAutomationsInTheWorkspacesTimeZone(t *testing.T) {
	f := newSuggestFixture(t)
	loc := otherDay(t)
	f.zone(loc)
	today := time.Now().In(loc).Format(time.DateOnly)
	var inputs []api.RecordInput
	for range 12 {
		inputs = append(inputs, api.RecordInput{Values: map[string]any{f.title.ID.String(): "Task", f.status.ID.String(): f.todo}})
	}
	records := addRecordsWith(f.ada, f.tasks.ID, inputs)
	f.clearHistory()
	for _, r := range records {
		f.entry(r.ID, f.adaID, 40*time.Second, "update", "web", map[*api.Field]any{&f.status: f.done})
		f.entry(r.ID, f.adaID, 20*time.Second, "update", "web", map[*api.Field]any{
			&f.completed: time.Now().Add(-20 * time.Second).In(loc).Format(time.DateOnly)})
	}
	f.run()
	follow, ok := f.suggested(f.ada)["followup Completed on"]
	if !ok || follow.Evidence["set"] != "today" {
		t.Fatalf("suggestions: %+v", f.suggested(f.ada))
	}
	accepted := f.accept(f.ada, follow)
	f.ada.ok(http.MethodPatch, url("automations", accepted.AutomationID.String()), api.AutomationPatch{Enabled: ptr(true)}, nil)
	updateRecords(f.ada, f.tasks.ID, api.RecordPatch{ID: records[0].ID, Values: map[string]any{f.status.ID.String(): f.done}})
	runs := waitRuns(f.ada, *accepted.AutomationID, 1)
	if runs[0].Status != "succeeded" || runs[0].Trigger["firedOn"] != today {
		t.Fatalf("run: %+v, want firedOn %s", runs[0], today)
	}
	if got := f.record(records[0].ID).Values[f.completed.ID.String()]; got != today {
		t.Errorf("completed on %v, want %s", got, today)
	}
	var run api.AutomationRun
	f.ada.ok(http.MethodPost, url("automations", accepted.AutomationID.String(), "test"), api.AutomationTestInput{}, &run)
	if run.Trigger["firedOn"] != today {
		t.Errorf("test run: %+v, want firedOn %s", run.Trigger, today)
	}
}

// A task that was finished on its day is not overdue, also when that day is
// not over, or over for long, in UTC.
func TestOverdueCountsDaysInTheWorkspacesTimeZone(t *testing.T) {
	for _, name := range []string{"Pacific/Kiritimati", "Pacific/Pago_Pago"} {
		t.Run(name, func(t *testing.T) {
			f := newSuggestFixture(t)
			loc, err := time.LoadLocation(name)
			if err != nil {
				t.Fatal(err)
			}
			f.zone(loc)
			// Three days ago, at the start and at the end of the day there.
			y, m, d := time.Now().In(loc).AddDate(0, 0, -3).Date()
			day := time.Date(y, m, d, 0, 0, 0, 0, loc)
			finish := func(at time.Time) {
				t.Helper()
				var inputs []api.RecordInput
				for range 10 {
					inputs = append(inputs, api.RecordInput{Values: map[string]any{
						f.title.ID.String(): "Task", f.status.ID.String(): f.done, f.due.ID.String(): day.Format(time.DateOnly)}})
				}
				records := addRecordsWith(f.ada, f.tasks.ID, inputs)
				if _, err := f.s.pool.Exec(context.Background(), `DELETE FROM deskdb.record_history WHERE table_id = $1 AND record_id = ANY($2::uuid[])`,
					f.tasks.ID, recordIDs(records)); err != nil {
					t.Fatal(err)
				}
				for _, r := range records {
					f.entry(r.ID, f.adaID, time.Since(at), "update", "web", map[*api.Field]any{&f.status: f.done})
				}
			}
			finish(day.Add(time.Hour))
			finish(day.Add(23 * time.Hour))
			f.run()
			if _, ok := f.suggested(f.ada)["reminder"]; ok {
				t.Error("tasks finished on their day count as overdue")
			}
			finish(day.Add(25 * time.Hour))
			f.run()
			reminder, ok := f.suggested(f.ada)["reminder"]
			if !ok || reminder.Evidence["cases"] != float64(10) || reminder.Evidence["total"] != float64(30) {
				t.Fatalf("reminder: %+v", f.suggested(f.ada))
			}
			var a api.Automation
			f.ada.ok(http.MethodGet, url("automations", f.accept(f.ada, reminder).AutomationID.String()), nil, &a)
			if a.Trigger.Schedule == nil || a.Trigger.Schedule.TimeZone != name {
				t.Errorf("schedule: %+v", a.Trigger.Schedule)
			}
		})
	}
}

// The job is cut off after 30 minutes: it has to go on where it stopped, not
// begin with the same bases each day.
func TestSuggestionsBeginWithTheBaseLeftLongest(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	var bases []uuid.UUID
	for _, name := range []string{"A", "B", "C"} {
		bases = append(bases, createBase(ada, ws.ID, name).ID)
	}
	run := func() {
		t.Helper()
		if _, err := s.app.AutomationSuggestions.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	order := func() []uuid.UUID {
		t.Helper()
		rows, err := s.pool.Query(context.Background(), `SELECT right(name, 36)::uuid FROM deskdb.instance_flags
			WHERE name LIKE 'automation_suggestions.%' ORDER BY set_at`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []uuid.UUID
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			if slices.Contains(bases, id) {
				out = append(out, id)
			}
		}
		return out
	}
	run()
	// As if the last run had been cut off: the last base is the oldest.
	if _, err := s.pool.Exec(context.Background(), `UPDATE deskdb.instance_flags SET set_at = now() - interval '2 days' WHERE name = $1`,
		"automation_suggestions."+bases[2].String()); err != nil {
		t.Fatal(err)
	}
	bases = append(bases, createBase(ada, ws.ID, "New").ID)
	run()
	if got, want := order(), []uuid.UUID{bases[3], bases[2], bases[0], bases[1]}; !slices.Equal(got, want) {
		t.Errorf("looked at %v, want %v", got, want)
	}
	if _, err := s.pool.Exec(context.Background(), `DELETE FROM deskdb.bases WHERE id = $1`, bases[1]); err != nil {
		t.Fatal(err)
	}
	run()
	if got := order(); slices.Contains(got, bases[1]) || len(got) != 3 {
		t.Errorf("a deleted base is remembered: %v", got)
	}
}
