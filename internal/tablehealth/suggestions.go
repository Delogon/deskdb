package tablehealth

// M8-P20: suggestions are the findings that propose a change. This file says
// which findings they are, who may act on them, how a person hides one and how
// many are open in a base (docs/guide/suggestions.md).

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// suggestionKind is one kind of finding that is a suggestion.
type suggestionKind struct {
	// prefix is the finding kind; one that ends in "." stands for all below it.
	prefix string
	// needs are the rights without which nobody can act on it.
	needs []authz.Action
	// holds says whether a stored finding about the fields still fits the
	// table, from its metadata only. Nil: it does while the fields exist.
	holds func(ctx context.Context, q db.Querier, t tables.Table, fields []tables.Field) bool
}

var schemaOnly = []authz.Action{authz.ActionSchemaEdit}

// suggestionKinds is the one list of suggestions. A new source of suggestions
// adds its kinds here (and registers a Source); the health view, the count,
// the Suggestions tab and describe_base follow.
var suggestionKinds = []suggestionKind{
	{"links.hierarchy_candidate", schemaOnly, func(_ context.Context, _ db.Querier, _ tables.Table, f []tables.Field) bool {
		return len(f) > 0 && f[0].Type == fieldtypes.Link && !fieldtypes.IsHierarchy(f[0].Options)
	}},
	{"links.reference_candidate", schemaOnly, holdsRelation},
	{"links.lookup_candidate", schemaOnly, holdsRelation},
	{"field.type_candidate", schemaOnly, func(_ context.Context, _ db.Querier, _ tables.Table, f []tables.Field) bool {
		return len(f) > 0 && (f[0].Type == fieldtypes.Text || f[0].Type == fieldtypes.LongText)
	}},
	{"personal.candidate", schemaOnly, func(_ context.Context, _ db.Querier, t tables.Table, f []tables.Field) bool {
		return len(f) > 0 && !t.PersonalData && !f[0].PersonalData && !f[0].NotPersonal
	}},
	{"embedding.candidate", schemaOnly, func(ctx context.Context, q db.Querier, _ tables.Table, f []tables.Field) bool {
		if len(f) == 0 {
			return false
		}
		var done bool
		err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.embedding_fields WHERE field_id = $1)`, f[0].ID).Scan(&done)
		return err == nil && !done
	}},
	// Converting rewrites every record, so it needs what a conversion needs.
	{"table.timeseries_candidate",
		[]authz.Action{authz.ActionSchemaEdit, authz.ActionRecordDelete, authz.ActionSchemaDelete, authz.ActionTrashPurge},
		func(_ context.Context, _ db.Querier, t tables.Table, _ []tables.Field) bool {
			return t.Storage.Kind == "" || t.Storage.Kind == tables.StorageStandard
		}},
	{"automation.candidate.", []authz.Action{authz.ActionAutomationManage}, nil},
	{"page.", []authz.Action{authz.ActionPageWrite}, nil},
}

func holdsRelation(_ context.Context, _ db.Querier, _ tables.Table, f []tables.Field) bool {
	return len(f) > 0 && tables.RelationSource(f[0].Type)
}

func suggestionOf(kind string) (suggestionKind, bool) {
	for _, k := range suggestionKinds {
		if kind == k.prefix || (strings.HasSuffix(k.prefix, ".") && strings.HasPrefix(kind, k.prefix)) {
			return k, true
		}
	}
	return suggestionKind{}, false
}

// IsSuggestion reports whether findings of the kind are suggestions.
func IsSuggestion(kind string) bool {
	_, ok := suggestionOf(kind)
	return ok
}

// asDefault: a suggested default value is a schema change, not an automation.
func asDefault(f Finding) bool {
	v, _ := f.Evidence["asDefault"].(bool)
	return v
}

// mayAct reports whether the role m can act on the finding. narrowed is true
// while rules or the personal data handling narrow the member in the base,
// which refuses every structural change.
func mayAct(f Finding, m authz.Membership, narrowed bool) bool {
	if f.Needs != "" && !m.Can(f.Needs) {
		return false
	}
	k, ok := suggestionOf(f.Kind)
	if !ok {
		return true
	}
	needs := k.needs
	if asDefault(f) {
		needs = append(slices.Clone(needs), authz.ActionSchemaEdit)
	}
	for _, a := range needs {
		if !m.Can(a) || (narrowed && authz.Structural(a)) {
			return false
		}
	}
	return true
}

// narrowedOwner reports whether the member is narrowed in the base, judged
// without the request's API token: a token that may only read still reads the
// suggestions its owner can act on.
func (s *Service) narrowedOwner(ctx context.Context, baseID uuid.UUID, m authz.Membership) (bool, error) {
	a, err := s.o.Tables.AccessForMember(authz.WithGrant(ctx, nil), s.o.Pool, baseID, m)
	if err != nil {
		return false, err
	}
	return a.Narrows(), nil
}

// forRole leaves out the findings the member cannot see or act on: those that
// need a right their role does not have, and every suggestion they could not
// apply. Only the role counts, not the capabilities of an API token.
func (s *Service) forRole(ctx context.Context, baseID uuid.UUID, m authz.Membership, es []entry) error {
	narrowed, known := false, false
	for i := range es {
		if !slices.ContainsFunc(es[i].findings, func(f Finding) bool { return f.Needs != "" || IsSuggestion(f.Kind) }) {
			continue
		}
		if !known {
			var err error
			if narrowed, err = s.narrowedOwner(ctx, baseID, m); err != nil {
				return err
			}
			known = true
		}
		es[i].findings = slices.DeleteFunc(slices.Clone(es[i].findings), func(f Finding) bool { return !mayAct(f, m, narrowed) })
	}
	return nil
}

// snooze is how long "Not now" hides a suggestion.
const snooze = 30 * 24 * time.Hour

// A suggestion is hidden per field: the dismissal's kind carries the field it
// is about, after "#" for good and after "~" for a while.
func scopedKinds(kind string, fieldIDs []uuid.UUID) (never, later string) {
	field := ""
	if len(fieldIDs) > 0 {
		field = fieldIDs[0].String()
	}
	return kind + "#" + field, kind + "~" + field
}

// hidden returns the dismissal that hides the finding, if one does, and until
// when (nil: until the severity rises, or for good).
func hidden(f Finding, dis map[string]dismissal, now time.Time) (d dismissal, until *time.Time, ok bool) {
	if d, ok := dis[f.Kind]; ok && f.Severity <= d.Severity {
		return d, nil, true
	}
	if !IsSuggestion(f.Kind) {
		return dismissal{}, nil, false
	}
	never, later := scopedKinds(f.Kind, f.FieldIDs)
	if d, ok := dis[never]; ok {
		return d, nil, true
	}
	if d, ok := dis[later]; ok {
		if end := d.At.Add(snooze); now.Before(end) {
			return d, &end, true
		}
	}
	return dismissal{}, nil, false
}

// What HideSuggestion may do.
const (
	HideLater   = "later"
	HideNever   = "never"
	HideRestore = "restore"
)

// HideSuggestion hides one suggestion of a table ("later": for 30 days,
// "never": for good) or shows it again ("restore"). It takes the rights that
// acting on the suggestion takes.
func (s *Service) HideSuggestion(ctx context.Context, actor auth.Actor, baseID, tableID uuid.UUID, kind string, fieldIDs []uuid.UUID, how string) (TableHealth, error) {
	t, err := s.tableFor(ctx, actor, baseID, tableID, authz.ActionRead)
	if err != nil {
		return TableHealth{}, err
	}
	sk, ok := suggestionOf(kind)
	if !ok {
		return TableHealth{}, kernel.NotFound("suggestion")
	}
	m, err := s.o.Authz.MembershipIn(ctx, actor.UserID, t.WorkspaceID, baseID)
	if err != nil {
		return TableHealth{}, err
	}
	for _, a := range sk.needs {
		if err := m.Allow(ctx, a); err != nil {
			return TableHealth{}, err
		}
	}
	e, err := s.one(ctx, tableID)
	if err != nil {
		return TableHealth{}, err
	}
	es := []entry{e}
	if err := s.forRole(ctx, baseID, m, es); err != nil {
		return TableHealth{}, err
	}
	e = es[0]
	f, ok := findingOf(e, kind, fieldIDs)
	if !ok || !seeable(f, t.Access) {
		return TableHealth{}, kernel.NotFound("suggestion")
	}
	never, later := scopedKinds(kind, f.FieldIDs)
	err = pgx.BeginFunc(ctx, s.o.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.health_dismissals WHERE table_id = $1 AND kind = ANY($2)`,
			tableID, []string{kind, never, later}); err != nil {
			return fmt.Errorf("tablehealth: clear dismissal: %w", err)
		}
		if how != HideRestore {
			key := later
			if how == HideNever {
				key = never
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO deskdb.health_dismissals (table_id, kind, severity, dismissed_by, dismissed_at)
				VALUES ($1, $2, $3, $4, $5)`, tableID, key, int16(f.Severity), actorID(actor), s.o.Now()); err != nil {
				return fmt.Errorf("tablehealth: store dismissal: %w", err)
			}
		}
		return audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: actorID(actor), Action: audit.TableHealthDismissed,
			ObjectType: "table", ObjectID: tableID.String(),
			Details: map[string]any{"baseId": baseID, "kind": kind, "how": how, "fieldIds": f.FieldIDs},
		})
	})
	if err != nil {
		return TableHealth{}, err
	}
	return s.viewOf(ctx, e, t.Access)
}

// ---- the count of open suggestions --------------------------------------

// findingBrief is a finding as the daily sample stores it
// (deskdb.table_stats.findings): never a name or a number of the data.
type findingBrief struct {
	Kind     string      `json:"kind"`
	Severity int         `json:"severity"`
	Fields   []uuid.UUID `json:"fields,omitempty"`
	Default  bool        `json:"default,omitempty"`
}

func briefOf(f Finding) findingBrief {
	return findingBrief{Kind: f.Kind, Severity: int(f.Severity), Fields: f.FieldIDs, Default: asDefault(f)}
}

func (b findingBrief) finding() Finding {
	f := Finding{Kind: b.Kind, Severity: Severity(b.Severity), FieldIDs: b.Fields, Evidence: map[string]any{}}
	if b.Default {
		f.Evidence["asDefault"] = true
	}
	return f
}

func (b findingBrief) same(o findingBrief) bool {
	return b.Kind == o.Kind && sameFields(b.Fields, o.Fields)
}

// StoredSource is a Source whose findings are stored already, or follow from
// metadata alone, so that asking for them is cheap: the count asks it instead
// of reading the daily sample.
type StoredSource interface {
	Source
	// Stored returns those of the tables it has something for.
	Stored(ctx context.Context, tableIDs []uuid.UUID) ([]uuid.UUID, error)
}

// seenSuggestions is what the last request that looked at a table found.
type seenSuggestions struct {
	at   time.Time
	list []findingBrief
	// partial: the request ran out of time before every source had looked.
	partial bool
}

// remember keeps the suggestions a request found, so that the count follows
// what the person has just seen and does not wait for the next daily sample.
func (s *Service) remember(es []entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.seen) > 4096 {
		clear(s.seen)
	}
	for _, e := range es {
		seen := seenSuggestions{at: e.facts.Now, partial: e.partial}
		for _, f := range e.findings {
			if IsSuggestion(f.Kind) {
				seen.list = append(seen.list, briefOf(f))
			}
		}
		s.seen[e.Table.ID] = seen
	}
}

// openBriefs is what to count for a table: the daily sample, or what a later
// request saw. The sample's relationships are kept beside the latter, because
// a request does not wait for them to be worked out.
func openBriefs(stored []findingBrief, sampled time.Time, seen seenSuggestions) []findingBrief {
	if seen.at.IsZero() || seen.at.Before(sampled) {
		return append(stored, seen.list...)
	}
	out := slices.Clone(seen.list)
	for _, b := range stored {
		if seen.partial || strings.HasPrefix(b.Kind, "links.reference") || strings.HasPrefix(b.Kind, "links.lookup") {
			out = append(out, b)
		}
	}
	return out
}

// Count returns how many open suggestions of the base the actor can act on.
// It runs on every load of a base, so it reads no table: the findings the
// daily sample stored, those requests have found since, and what stored
// sources say.
func (s *Service) Count(ctx context.Context, actor auth.Actor, baseID uuid.UUID) (int, error) {
	ws, err := s.baseWorkspace(ctx, baseID)
	if err != nil {
		return 0, err
	}
	m, err := s.o.Authz.RequireIn(ctx, actor.UserID, ws, baseID, authz.ActionRead)
	if err != nil {
		return 0, err
	}
	if !slices.ContainsFunc(suggestionKinds, func(k suggestionKind) bool { return m.Can(k.needs[0]) }) {
		return 0, nil
	}
	rows, err := s.o.Pool.Query(ctx, `
		SELECT t.id, coalesce(x.findings, '[]'::jsonb), coalesce(x.sampled_at, 'epoch')
		FROM deskdb.tables t
		LEFT JOIN LATERAL (SELECT findings, sampled_at FROM deskdb.table_stats
		                   WHERE table_id = t.id ORDER BY day DESC LIMIT 1) x ON true
		WHERE t.base_id = $1 AND t.deleted_at IS NULL`, baseID)
	if err != nil {
		return 0, fmt.Errorf("tablehealth: read stored findings: %w", err)
	}
	var ids []uuid.UUID
	briefs := map[uuid.UUID][]findingBrief{}
	sampled := map[uuid.UUID]time.Time{}
	var id uuid.UUID
	var raw []byte
	var at time.Time
	if _, err := pgx.ForEachRow(rows, []any{&id, &raw, &at}, func() error {
		var list []findingBrief
		if err := json.Unmarshal(raw, &list); err != nil {
			return err
		}
		ids = append(ids, id)
		briefs[id], sampled[id] = list, at
		return nil
	}); err != nil {
		return 0, fmt.Errorf("tablehealth: read stored findings: %w", err)
	}

	var stored []StoredSource
	live := map[uuid.UUID][]StoredSource{}
	for _, src := range Sources() {
		if st, ok := src.(StoredSource); ok {
			stored = append(stored, st)
			have, err := st.Stored(ctx, ids)
			if err != nil {
				return 0, err
			}
			for _, id := range have {
				live[id] = append(live[id], st)
			}
		}
	}
	s.mu.Lock()
	for _, id := range ids {
		briefs[id] = openBriefs(briefs[id], sampled[id], s.seen[id])
	}
	s.mu.Unlock()
	for _, id := range ids {
		var list []findingBrief
		for _, b := range briefs[id] {
			area, _, _ := cut(b.Kind)
			fromStored := slices.ContainsFunc(stored, func(st StoredSource) bool { return st.Kind() == area })
			if IsSuggestion(b.Kind) && !fromStored && !slices.ContainsFunc(list, b.same) {
				list = append(list, b)
			}
		}
		briefs[id] = list
	}
	work := slices.DeleteFunc(slices.Clone(ids), func(id uuid.UUID) bool { return len(briefs[id]) == 0 && len(live[id]) == 0 })
	if len(work) == 0 {
		return 0, nil
	}

	access, err := s.o.Tables.AccessForMember(ctx, s.o.Pool, baseID, m)
	if err != nil {
		return 0, err
	}
	narrowed, err := s.narrowedOwner(ctx, baseID, m)
	if err != nil {
		return 0, err
	}
	dis, err := s.readDismissals(ctx, work)
	if err != nil {
		return 0, err
	}
	now, count := s.o.Now(), 0
	for _, id := range work {
		if !access.TableVisible(id) {
			continue
		}
		t, err := s.o.Tables.Load(ctx, id)
		if kernel.AsNotFound(err) {
			continue
		}
		if err != nil {
			return 0, err
		}
		var found []Finding
		for _, b := range briefs[id] {
			if f := b.finding(); s.holds(ctx, t, f) {
				found = append(found, f)
			}
		}
		for _, src := range live[id] {
			found = append(found, s.guarded(src.Kind(), func() []Finding { return src.Findings(ctx, Snapshot{Table: t}) })...)
		}
		for _, f := range found {
			if _, _, off := hidden(f, dis[id], now); !off && mayAct(f, m, narrowed) && seeable(f, access) {
				count++
			}
		}
	}
	return count, nil
}

// holds says whether a stored finding still fits its table.
func (s *Service) holds(ctx context.Context, t tables.Table, f Finding) bool {
	k, ok := suggestionOf(f.Kind)
	if !ok {
		return false
	}
	fields := make([]tables.Field, 0, len(f.FieldIDs))
	for _, id := range f.FieldIDs {
		field, ok := t.Field(id)
		if !ok {
			// A field of another table, such as the key a link would match.
			continue
		}
		fields = append(fields, field)
	}
	if len(f.FieldIDs) > 0 && (len(fields) == 0 || fields[0].ID != f.FieldIDs[0] || fields[0].Conversion != nil) {
		return false
	}
	return k.holds == nil || k.holds(ctx, s.o.Pool, t, fields)
}
