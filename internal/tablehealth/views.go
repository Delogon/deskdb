package tablehealth

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/tables"
)

// FieldRef names a field a finding is about. Names are not personal data;
// values are never part of a finding.
type FieldRef struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// ActionView is what a click on a finding does.
type ActionView struct {
	Kind string `json:"kind" doc:"What the action is, handled by the source that found the problem."`
	Auto bool   `json:"auto" doc:"DeskDB does this by itself when the matching switch is on."`
}

// FindingView is a finding as the API shows it.
type FindingView struct {
	Kind     string         `json:"kind" doc:"What was found, as <area>.<what>, such as table.bloat."`
	Severity string         `json:"severity" enum:"info,advice,attention"`
	Fields   []FieldRef     `json:"fields" nullable:"false" doc:"The fields it is about. A field the caller cannot see leaves the finding out."`
	Evidence map[string]any `json:"evidence" nullable:"false" doc:"Numbers, durations, counts and names. Never a cell value."`
	Action   *ActionView    `json:"action,omitempty"`
	// Dismissed is true when a person dismissed this kind for the table and
	// the severity has not risen since.
	Dismissed   bool       `json:"dismissed"`
	DismissedAt *time.Time `json:"dismissedAt,omitempty"`
	DismissedBy *uuid.UUID `json:"dismissedBy,omitempty"`
	// Suggestion: the finding proposes a change (docs/guide/suggestions.md).
	// Only a person who can act on it gets it.
	Suggestion   bool       `json:"suggestion,omitempty"`
	SnoozedUntil *time.Time `json:"snoozedUntil,omitempty" doc:"Set when \"Not now\" hides it: the day it comes back."`
}

// TableHealth is the health of one table.
type TableHealth struct {
	TableID uuid.UUID `json:"tableId"`
	BaseID  uuid.UUID `json:"baseId"`
	Name    string    `json:"name"`
	// Rows is an estimate from PostgreSQL's statistics, not a count.
	Rows       int64 `json:"rows"`
	Bytes      int64 `json:"bytes" doc:"The table's own storage."`
	IndexBytes int64 `json:"indexBytes"`
	ToastBytes int64 `json:"toastBytes" doc:"Out-of-line storage of long values."`
	TotalBytes int64 `json:"totalBytes" doc:"Bytes, index bytes and toast bytes together."`
	// DeadRatio is the share of dead row versions, 0 to 1.
	DeadRatio         float64 `json:"deadRatio"`
	GrowthPerDay      int64   `json:"growthPerDay" doc:"Records per day over the last 30 days, from the daily samples. 0 until two samples are a day apart."`
	BytesGrowthPerDay int64   `json:"bytesGrowthPerDay" doc:"Bytes per day over the same time."`
	Inserts           int64   `json:"inserts" doc:"Rows inserted since the first daily sample."`
	Updates           int64   `json:"updates"`
	Deletes           int64   `json:"deletes"`
	SizeClass         string  `json:"sizeClass" enum:"small,medium,large"`
	// SampledSince is the day of the first daily sample.
	SampledSince *time.Time    `json:"sampledSince,omitempty"`
	Findings     []FindingView `json:"findings" nullable:"false"`
	// Jobs are the queued and running heavy jobs on the table.
	Jobs []jobs.HeavyStatus `json:"jobs" nullable:"false"`
}

// BaseHealth is the health of the tables of one base.
type BaseHealth struct {
	Tables []TableHealth `json:"tables" nullable:"false"`
	// Jobs are the queued and running heavy jobs of the base that belong to
	// no single table.
	Jobs []jobs.HeavyStatus `json:"jobs" nullable:"false"`
	// LargeRows is storage.large_rows: from this many records a table is large.
	LargeRows int64 `json:"largeRows"`
}

// dismissal is a stored dismissal.
type dismissal struct {
	Severity Severity
	By       *uuid.UUID
	At       time.Time
}

// readDismissals reads the dismissals of the tables.
func (s *Service) readDismissals(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]map[string]dismissal, error) {
	rows, err := s.o.Pool.Query(ctx, `
		SELECT table_id, kind, severity, dismissed_by, dismissed_at
		FROM deskdb.health_dismissals WHERE table_id = ANY($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("tablehealth: read dismissals: %w", err)
	}
	defer rows.Close()
	out := map[uuid.UUID]map[string]dismissal{}
	for rows.Next() {
		var id uuid.UUID
		var kind string
		var sev int16
		var d dismissal
		if err := rows.Scan(&id, &kind, &sev, &d.By, &d.At); err != nil {
			return nil, err
		}
		d.Severity = Severity(sev)
		if out[id] == nil {
			out[id] = map[string]dismissal{}
		}
		out[id][kind] = d
	}
	return out, rows.Err()
}

// seeable reports whether the caller may see every field a finding names.
func seeable(f Finding, a *tables.Access) bool {
	for _, id := range f.FieldIDs {
		if !a.FieldVisible(id) {
			return false
		}
	}
	return true
}

// view turns an entry into the API form for a caller. access is nil for the
// system (no narrowing); findings about a field the caller cannot see are
// left out.
func view(e entry, access *tables.Access, dis map[string]dismissal, heavy []jobs.HeavyStatus) TableHealth {
	st := e.stat
	h := TableHealth{
		TableID: e.Table.ID, BaseID: e.Table.BaseID, Name: e.Table.Name,
		Rows: e.Rows, Bytes: e.Bytes, IndexBytes: e.IndexBytes, ToastBytes: e.ToastBytes, TotalBytes: st.Total(),
		DeadRatio: round3(e.DeadRatio), GrowthPerDay: e.GrowthPerDay, BytesGrowthPerDay: e.facts.BytesPerDay,
		Inserts: e.Inserts, Updates: e.Updates, Deletes: e.Deletes, SizeClass: e.Class.String(),
		Findings: []FindingView{}, Jobs: []jobs.HeavyStatus{},
	}
	if !e.facts.FirstSample.IsZero() {
		first := e.facts.FirstSample
		h.SampledSince = &first
	}
	names := map[uuid.UUID]string{}
	for _, f := range e.Table.Fields {
		names[f.ID] = f.Name
	}
	for _, f := range e.findings {
		if !seeable(f, access) {
			continue
		}
		fv := FindingView{
			Kind: f.Kind, Severity: f.Severity.String(), Evidence: f.Evidence, Fields: []FieldRef{},
			Suggestion: IsSuggestion(f.Kind),
		}
		for _, id := range f.FieldIDs {
			fv.Fields = append(fv.Fields, FieldRef{ID: id, Name: names[id]})
		}
		if f.Action != nil {
			fv.Action = &ActionView{Kind: f.Action.Kind, Auto: f.Action.Auto}
		}
		if d, until, off := hidden(f, dis, e.facts.Now); off {
			at := d.At
			fv.Dismissed, fv.DismissedAt, fv.DismissedBy, fv.SnoozedUntil = true, &at, d.By, until
		}
		h.Findings = append(h.Findings, fv)
	}
	for _, j := range heavy {
		if j.TableID != nil && *j.TableID == e.Table.ID {
			h.Jobs = append(h.Jobs, j)
		}
	}
	return h
}

// sameFields reports whether two field lists name the same fields.
func sameFields(a, b []uuid.UUID) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := slices.Clone(a), slices.Clone(b)
	cmp := func(p, q uuid.UUID) int {
		for i := range p {
			if p[i] != q[i] {
				return int(p[i]) - int(q[i])
			}
		}
		return 0
	}
	slices.SortFunc(x, cmp)
	slices.SortFunc(y, cmp)
	return slices.Equal(x, y)
}
