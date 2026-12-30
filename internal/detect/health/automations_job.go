package health

// M8-P19: suggested automations. A daily job reads the record history of
// every base, looks for the patterns of internal/detect (automations.go) and
// stores what it found; table health shows it as "automation.candidate"
// findings (docs/AUTOMATIONS.md, "Suggested automations").

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/automations"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/detect"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/workspaces"
)

const (
	// AutomationsKind is the daily job.
	AutomationsKind = "detect.automations"

	// The history entries read per base and run, newest first.
	automationsHistory   = 200_000
	automationsHistoryPi = 50_000
	// automationsDays is how far back the job reads.
	automationsDays = 90
	// automationsDueRows bounds the records the overdue check reads per table.
	automationsDueRows = 20_000
)

// AutomationsDeps are what suggested automations need.
type AutomationsDeps struct {
	Pool        *pgxpool.Pool
	Tables      *tables.Service
	Records     *records.Service
	Authz       *authz.Service
	Automations *automations.Service
	Profile     kernel.Profile
	// Queue runs the daily job. Nil: none.
	Queue *jobs.Queue
	Log   *slog.Logger
}

// Automations is the job, the table health source and the endpoints of
// suggested automations.
type Automations struct {
	d   AutomationsDeps
	max int
}

type automationsArgs struct{}

// NewAutomations creates the service, adds its table health source and, with
// a queue, registers its daily job.
func NewAutomations(d AutomationsDeps) (*Automations, error) {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	s := &Automations{d: d, max: automationsHistory}
	if d.Profile == kernel.ProfilePi {
		s.max = automationsHistoryPi
	}
	tablehealth.Register(&automationSource{s})
	if d.Queue != nil {
		job := jobs.Register(d.Queue, AutomationsKind, jobs.KindOptions{
			MaxAttempts: 2, Timeout: 30 * time.Minute, Priority: -10, MaxConcurrent: 1,
		}, func(ctx context.Context, _ jobs.Job[automationsArgs]) error {
			_, err := s.Run(ctx)
			return err
		})
		if err := job.Every("detect-automations-daily", "40 3 * * *", automationsArgs{}); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// lookedAt begins the names of the marks that say when the job last looked at
// a base; the id of the base follows. They stand in deskdb.instance_flags,
// because a base without a suggestion leaves nothing else behind.
const lookedAt = "automation_suggestions."

// Run looks at every base and returns the history entries it read per base.
// It begins with the bases it has not looked at for the longest time, so that
// a run that is cut off by its time limit goes on with the rest the next day.
// A base that fails is logged and left as it was.
func (s *Automations) Run(ctx context.Context) (map[uuid.UUID]int, error) {
	if _, err := s.d.Pool.Exec(ctx, `
		DELETE FROM deskdb.instance_flags f WHERE starts_with(f.name, $1)
		AND NOT EXISTS (SELECT 1 FROM deskdb.bases b WHERE f.name = $1 || b.id::text)`, lookedAt); err != nil {
		return nil, fmt.Errorf("automation suggestions: forget bases: %w", err)
	}
	rows, err := s.d.Pool.Query(ctx, `
		SELECT b.id FROM deskdb.bases b LEFT JOIN deskdb.instance_flags f ON f.name = $1 || b.id::text
		WHERE b.deleted_at IS NULL ORDER BY f.set_at NULLS FIRST, b.id`, lookedAt)
	if err != nil {
		return nil, fmt.Errorf("automation suggestions: list bases: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("automation suggestions: list bases: %w", err)
	}
	read := map[uuid.UUID]int{}
	for _, id := range ids {
		// Marked before the work: a base that takes all the time there is must
		// not be the first again tomorrow.
		if _, err := s.d.Pool.Exec(ctx, `INSERT INTO deskdb.instance_flags (name, set_at) VALUES ($1, clock_timestamp())
			ON CONFLICT (name) DO UPDATE SET set_at = EXCLUDED.set_at`, lookedAt+id.String()); err != nil {
			return read, fmt.Errorf("automation suggestions: mark a base: %w", err)
		}
		n, err := s.RunBase(ctx, id)
		if ctx.Err() != nil {
			return read, ctx.Err()
		}
		if err != nil {
			s.d.Log.Warn("automation suggestions", "base", id, "err", err)
			continue
		}
		read[id] = n
	}
	return read, nil
}

// automationFound is what one suggestion keeps (the data column).
type automationFound struct {
	Pattern      string      `json:"pattern"`
	TriggerField *uuid.UUID  `json:"triggerField,omitempty"`
	TriggerValue string      `json:"triggerValue,omitempty"` // canonical JSON
	Field        *uuid.UUID  `json:"field,omitempty"`
	Set          string      `json:"set,omitempty"`
	Value        string      `json:"value,omitempty"` // canonical JSON
	Cases        int         `json:"cases"`
	Total        int         `json:"total"`
	Recent       int         `json:"recent"`
	Records      []uuid.UUID `json:"records,omitempty"`
	Recipients   []uuid.UUID `json:"recipients,omitempty"`
	ViewID       *uuid.UUID  `json:"viewId,omitempty"`
	// Reminder: the date, the status and its final options, and who to tell.
	DateField   *uuid.UUID `json:"dateField,omitempty"`
	StatusField *uuid.UUID `json:"statusField,omitempty"`
	Done        []string   `json:"done,omitempty"`
	Assignee    *uuid.UUID `json:"assignee,omitempty"`
}

// fields are the fields a suggestion is about: a person who cannot see one of
// them does not get it.
func (f automationFound) fields() []uuid.UUID {
	var out []uuid.UUID
	for _, id := range []*uuid.UUID{f.TriggerField, f.Field, f.DateField, f.StatusField, f.Assignee} {
		if id != nil {
			out = append(out, *id)
		}
	}
	return out
}

// key names the pattern, so that dismissing it holds for the next runs.
func (f automationFound) key() string {
	parts := []string{f.Pattern, f.Set, f.TriggerValue, f.Value}
	for _, id := range f.fields() {
		parts = append(parts, id.String())
	}
	if f.ViewID != nil {
		parts = append(parts, f.ViewID.String())
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:8])
}

// automationFields are the fields of a table the patterns look at. Personal
// data is never looked at.
func automationFields(t tables.Table) ([]tables.Field, []detect.AutomationFieldKind) {
	var fields []tables.Field
	var kinds []detect.AutomationFieldKind
	for _, f := range t.Fields {
		if isPersonal(t, f) {
			continue
		}
		var k detect.AutomationFieldKind
		switch f.Type {
		case fieldtypes.SingleSelect:
			k = detect.AutomationSelect
		case fieldtypes.Checkbox:
			k = detect.AutomationCheckbox
		case fieldtypes.Date:
			k = detect.AutomationDate
		case fieldtypes.DateTime:
			k = detect.AutomationDateTime
		case fieldtypes.Collaborator:
			k = detect.AutomationCollaborator
		default:
			continue
		}
		fields, kinds = append(fields, f), append(kinds, k)
	}
	return fields, kinds
}

// RunBase looks at one base and returns how many history entries it read.
func (s *Automations) RunBase(ctx context.Context, baseID uuid.UUID) (int, error) {
	rows, err := s.d.Pool.Query(ctx, `SELECT id FROM deskdb.tables WHERE base_id = $1 AND deleted_at IS NULL ORDER BY id`, baseID)
	if err != nil {
		return 0, fmt.Errorf("list tables: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	loc, err := s.location(ctx, baseID)
	if err != nil {
		return 0, err
	}
	// Dates are those of the workspace's time zone, as in the automations.
	now := time.Now().In(loc)
	since := now.AddDate(0, 0, -automationsDays)
	// The bound of the base: entries older than the max-th newest are left.
	var fromAt time.Time
	var fromID int64
	err = s.d.Pool.QueryRow(ctx, `
		SELECT created_at, id FROM deskdb.record_history
		WHERE table_id = ANY($1) AND created_at >= $2
		ORDER BY created_at DESC, id DESC OFFSET $3 LIMIT 1`, ids, since, s.max-1).Scan(&fromAt, &fromID)
	if errors.Is(err, pgx.ErrNoRows) {
		fromAt, fromID = since, 0
	} else if err != nil {
		return 0, fmt.Errorf("bound the history: %w", err)
	}
	read := 0
	found := map[uuid.UUID][]automationFound{}
	for _, id := range ids {
		t, err := s.d.Tables.Load(ctx, id)
		if kernel.AsNotFound(err) {
			continue
		}
		if err != nil {
			return read, err
		}
		if t.PersonalData {
			continue
		}
		fields, kinds := automationFields(t)
		events, n, err := s.events(ctx, t.ID, fields, fromAt, fromID, loc)
		if err != nil {
			return read, err
		}
		read += n
		var out []automationFound
		for _, p := range slices.Concat(detect.FollowUpEdits(kinds, events, now), detect.DefaultsOnCreate(kinds, events, now)) {
			f := automationFound{
				Pattern: p.Pattern, Set: p.Set, Value: p.Value, TriggerValue: p.TriggerValue,
				Cases: p.Cases, Total: p.Total, Recent: p.Recent, Records: p.RecentRecords,
			}
			field := fields[p.Field]
			f.Field = &field.ID
			if p.TriggerField >= 0 {
				f.TriggerField = &fields[p.TriggerField].ID
			}
			// A field that has a default needs no other.
			if p.Pattern == detect.PatternDefault && len(field.DefaultValue) > 0 {
				continue
			}
			out = append(out, f)
		}
		reminder, err := s.overdue(ctx, t, fields, events, now)
		if err != nil {
			return read, err
		}
		if reminder != nil {
			out = append(out, *reminder)
		}
		form, err := s.formFollowUp(ctx, t, events, now)
		if err != nil {
			return read, err
		}
		if form != nil {
			out = append(out, *form)
		}
		found[t.ID] = out
	}
	err = pgx.BeginFunc(ctx, s.d.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.automation_suggestions WHERE table_id = ANY($1)`, ids); err != nil {
			return err
		}
		for table, list := range found {
			for _, f := range list {
				raw, err := json.Marshal(f)
				if err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `INSERT INTO deskdb.automation_suggestions (table_id, key, pattern, data)
					VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`, table, f.key(), f.Pattern, raw); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return read, fmt.Errorf("store: %w", err)
	}
	return read, nil
}

// location is the time zone of the base's workspace. A zone that the server
// does not know, which only PostgreSQL may, counts as UTC.
func (s *Automations) location(ctx context.Context, baseID uuid.UUID) (*time.Location, error) {
	var zone string
	if err := s.d.Pool.QueryRow(ctx, `SELECT w.time_zone FROM deskdb.bases b JOIN deskdb.workspaces w ON w.id = b.workspace_id
		WHERE b.id = $1`, baseID).Scan(&zone); err != nil {
		return nil, fmt.Errorf("read time zone: %w", err)
	}
	loc, err := workspaces.Location(zone)
	if err != nil {
		s.d.Log.Warn("automation suggestions: unknown time zone, using UTC", "zone", zone)
		return time.UTC, nil
	}
	return loc, nil
}

// events reads the history of one table from the base's bound on, oldest
// first, and keeps what people did: writes by automations, imports, tokens
// and agents are not their habits. n counts every entry read.
func (s *Automations) events(ctx context.Context, tableID uuid.UUID, fields []tables.Field, fromAt time.Time, fromID int64, loc *time.Location) ([]detect.AutomationEvent, int, error) {
	index := make(map[uuid.UUID]int, len(fields))
	for i, f := range fields {
		index[f.ID] = i
	}
	rows, err := s.d.Pool.Query(ctx, `
		SELECT record_id, actor_id, created_at, action, source,
		       CASE WHEN source IN ('web', 'page', 'form') THEN changes ELSE '[]'::jsonb END
		FROM deskdb.record_history
		WHERE table_id = $1 AND created_at >= $2 AND (created_at, id) >= ($2, $3)
		ORDER BY created_at, id`, tableID, fromAt, fromID)
	if err != nil {
		return nil, 0, fmt.Errorf("read history: %w", err)
	}
	defer rows.Close()
	var out []detect.AutomationEvent
	// Values repeat: one string each.
	values := map[string]string{}
	n := 0
	for rows.Next() {
		var e detect.AutomationEvent
		var actor *uuid.UUID
		var action, source string
		var raw []byte
		if err := rows.Scan(&e.Record, &actor, &e.At, &action, &source, &raw); err != nil {
			return nil, 0, fmt.Errorf("read history: %w", err)
		}
		n++
		e.At = e.At.In(loc)
		if (source != "web" && source != "page" && source != "form") || (action != "create" && action != "update") {
			continue
		}
		if actor != nil {
			e.Actor = *actor
		}
		e.Create, e.Form = action == "create", source == "form"
		var changes []struct {
			F uuid.UUID       `json:"f"`
			N json.RawMessage `json:"n"`
		}
		if err := json.Unmarshal(raw, &changes); err != nil {
			return nil, 0, fmt.Errorf("read history: %w", err)
		}
		for _, c := range changes {
			i, ok := index[c.F]
			if !ok {
				continue
			}
			v, ok := values[string(c.N)]
			if !ok {
				v = string(c.N)
				values[v] = v
			}
			e.Changes = append(e.Changes, detect.AutomationChange{Field: i, Value: v})
		}
		out = append(out, e)
	}
	return out, n, rows.Err()
}

// automationDone are the options of a status field that finish a record, and
// whether it has others.
func automationDone(f tables.Field) (done []string, ok bool) {
	opts, err := fieldtypes.SelectOptionsOf(f.Options)
	if err != nil {
		return nil, false
	}
	for _, o := range opts {
		if detect.IsFinalStatus(o.Name) {
			done = append(done, o.ID)
		}
	}
	return done, len(done) > 0 && len(done) < len(opts)
}

// overdue looks whether records of the table often pass their date without
// being finished. Days are those of now's time zone.
func (s *Automations) overdue(ctx context.Context, t tables.Table, fields []tables.Field, events []detect.AutomationEvent, now time.Time) (*automationFound, error) {
	var date, status, assignee *tables.Field
	var done []string
	rank, dates := 0, 0
	// Of several status fields, the one people change.
	used := map[int]int{}
	for _, e := range events {
		for _, c := range e.Changes {
			used[c.Field]++
		}
	}
	best := -1
	for i := range fields {
		f := &fields[i]
		switch f.Type {
		case fieldtypes.Date, fieldtypes.DateTime:
			if r := detect.DueDateRank(f.Name); r > 0 {
				dates++
				if r > rank {
					date, rank = f, r
				}
			}
		case fieldtypes.SingleSelect:
			if d, ok := automationDone(*f); ok && used[i] > best {
				status, done, best = f, d, used[i]
			}
		case fieldtypes.Collaborator:
			if assignee == nil {
				assignee = f
			}
		}
	}
	// A date whose name says nothing is taken only when it is the only one.
	if date == nil || status == nil || (rank < 2 && dates > 1) || date.PhysicalName == "" || status.PhysicalName == "" {
		return nil, nil
	}
	// When each record was last finished, from the history.
	statusIndex := slices.IndexFunc(fields, func(f tables.Field) bool { return f.ID == status.ID })
	finished := map[uuid.UUID]time.Time{}
	for _, e := range events {
		for _, c := range e.Changes {
			if c.Field == statusIndex && slices.Contains(done, strings.Trim(c.Value, `"`)) {
				finished[e.Record] = e.At
			}
		}
	}
	loc := now.Location()
	midnight := func(at time.Time, days int) time.Time {
		y, m, d := at.Date()
		return time.Date(y, m, d+days, 0, 0, 0, 0, loc)
	}
	// A date is compared as a date, and a date and time with midnight.
	bound := func(days int) any {
		at := midnight(now, days)
		if date.Type == fieldtypes.DateTime {
			return at
		}
		return at.Format(time.DateOnly)
	}
	b := sqlbuilder.New()
	b.SQL("SELECT ").Ident(tables.ColID).SQL(", ").Ident(date.PhysicalName).SQL(", ").Ident(status.PhysicalName).SQL("::text FROM ").
		QualIdent(t.SchemaName, t.PhysicalName).SQL(" WHERE ").Ident(date.PhysicalName).SQL(" >= ").Param(bound(-automationsDays)).
		SQL(" AND ").Ident(date.PhysicalName).SQL(" < ").Param(bound(0)).
		SQL(" ORDER BY ").Ident(date.PhysicalName).SQL(" DESC LIMIT ").Param(automationsDueRows)
	sql, args := b.Build()
	rows, err := s.d.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("read due records: %w", err)
	}
	defer rows.Close()
	var passed, late, recent int
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		var due time.Time
		var st *string
		if err := rows.Scan(&id, &due, &st); err != nil {
			return nil, fmt.Errorf("read due records: %w", err)
		}
		if date.Type == fieldtypes.DateTime {
			due = due.In(loc)
		} else {
			due = midnight(due, 0) // a date is read as midnight UTC
		}
		passed++
		if st != nil && slices.Contains(done, *st) {
			at, ok := finished[id]
			// Finished without history, or by the end of the day it was due.
			if !ok || at.Before(midnight(due, 1)) {
				continue
			}
		}
		late++
		if !due.Before(now.Add(-detect.AutomationsRecent)) {
			recent++
			if len(ids) < 200 {
				ids = append(ids, id)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read due records: %w", err)
	}
	if !detect.OftenOverdue(late, passed) {
		return nil, nil
	}
	out := &automationFound{
		Pattern: detect.PatternReminder, DateField: &date.ID, StatusField: &status.ID, Done: done,
		Cases: late, Total: passed, Recent: recent, Records: ids,
	}
	if assignee != nil {
		out.Assignee = &assignee.ID
	}
	return out, nil
}

// formFollowUp: a table with exactly one shared form (the history does not
// say which form a record came through).
func (s *Automations) formFollowUp(ctx context.Context, t tables.Table, events []detect.AutomationEvent, now time.Time) (*automationFound, error) {
	if !slices.ContainsFunc(events, func(e detect.AutomationEvent) bool { return e.Form }) {
		return nil, nil
	}
	rows, err := s.d.Pool.Query(ctx, `SELECT id FROM deskdb.views WHERE table_id = $1 AND kind = 'form' AND owner_user_id IS NULL AND deleted_at IS NULL`, t.ID)
	if err != nil {
		return nil, fmt.Errorf("list forms: %w", err)
	}
	forms, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil || len(forms) != 1 {
		return nil, err
	}
	p := detect.FormFollowUp(events, now)
	if p == nil {
		return nil, nil
	}
	return &automationFound{
		Pattern: p.Pattern, ViewID: &forms[0], Recipients: p.Recipients,
		Cases: p.Cases, Total: p.Total, Recent: p.Recent, Records: p.RecentRecords,
	}, nil
}
