package tables

import (
	"bytes"
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
)

// This file applies granular permissions (docs/PERMISSIONS.md, "Granular
// permissions") to tables and fields. authz reads the rules; here they are
// resolved against the base's dependency graph, because hiding a field must
// also hide everything computed from it.

// Access is what one role may see and change in one base, as far as table
// and field rules narrow it. A nil *Access narrows nothing: every method
// answers as for an owner.
type Access struct {
	Role authz.Role
	// rules are the role's rules in the base, as stored.
	rules authz.Rules
	// hiddenTables and hiddenFields are what the role may not see: what the
	// rules hide, and every field that reads something hidden.
	hiddenTables map[uuid.UUID]bool
	hiddenFields map[uuid.UUID]bool
	// readOnly are the visible fields whose values the role may not change.
	readOnly map[uuid.UUID]bool

	// Personal data (access_personal.go). personal holds every field that is
	// personal data, whoever asks. When personalHide is set the requester
	// does not see personal data in clear: those fields are in hiddenFields
	// too, and personalOnly holds the ones no rule hides. creatable are the
	// personal fields a visitor of a published form may still fill in, and
	// public marks that Access: a member or token never sets a value it
	// cannot read back (Creatable).
	personal     map[uuid.UUID]bool
	personalHide bool
	personalOnly map[uuid.UUID]bool
	creatable    map[uuid.UUID]bool
	public       bool
	// tokenOnly is set when the member sees personal data and only the
	// request's API token lacks the capability, to name the cause.
	tokenOnly bool
	// reduced are the personal fields the requester gets in a reduced form
	// instead of hidden (access_reduce.go). They are in hiddenFields too, so
	// every path that knows nothing of reduced forms still leaves them out.
	reduced map[uuid.UUID]*reduction
}

// TableVisible reports whether the role may see the table.
func (a *Access) TableVisible(id uuid.UUID) bool { return a == nil || !a.hiddenTables[id] }

// FieldVisible reports whether the role may see the field and its values.
// A field of a hidden table is hidden with it.
func (a *Access) FieldVisible(id uuid.UUID) bool { return a == nil || !a.hiddenFields[id] }

// FieldWritable reports whether the role's rules let it change the field's
// values. The role itself must allow records.write as well.
func (a *Access) FieldWritable(id uuid.UUID) bool {
	return a == nil || (!a.hiddenFields[id] && !a.readOnly[id])
}

// Narrows reports whether any rule applies to the role in the base, or
// personal data is kept from the requester.
func (a *Access) Narrows() bool {
	return a != nil && (!a.rules.Empty() || len(a.personalOnly) > 0)
}

// narrowedError is the refusal of a structural change while the access
// Narrows: when only personal data narrows it, the refusal says whether the
// token lacks the capability or the member the permission (docs/PERMISSIONS.md).
func (a *Access) narrowedError(ctx context.Context, m authz.Membership) error {
	if a.rules.Empty() && len(a.personalOnly) > 0 {
		return authz.PersonalStructureForbidden(ctx, m)
	}
	return authz.RestrictedForbidden()
}

// NarrowsTable reports whether a rule keeps any field of the table from the
// role, or makes one read-only, or hides the table.
func (a *Access) NarrowsTable(t Table) bool {
	if a == nil {
		return false
	}
	if a.hiddenTables[t.ID] {
		return true
	}
	for _, f := range t.all() {
		if a.hiddenFields[f.ID] || a.readOnly[f.ID] {
			return true
		}
	}
	return false
}

// HiddenTables lists the tables the role may not see.
func (a *Access) HiddenTables() []uuid.UUID {
	if a == nil {
		return nil
	}
	out := make([]uuid.UUID, 0, len(a.hiddenTables))
	for id := range a.hiddenTables {
		out = append(out, id)
	}
	slices.SortFunc(out, func(x, y uuid.UUID) int { return compareIDs(x, y) })
	return out
}

// HiddenFields lists the live fields the role may not see, and the fields in
// the trash a rule hides.
func (a *Access) HiddenFields() []uuid.UUID {
	if a == nil {
		return nil
	}
	seen := make(map[uuid.UUID]bool, len(a.hiddenFields)+len(a.rules.Fields))
	out := make([]uuid.UUID, 0, len(a.hiddenFields))
	add := func(id uuid.UUID) {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for id := range a.hiddenFields {
		add(id)
	}
	for id, access := range a.rules.Fields {
		if access == authz.FieldHide || a.hiddenTables[a.rules.FieldTables[id]] {
			add(id)
		}
	}
	slices.SortFunc(out, func(x, y uuid.UUID) int { return compareIDs(x, y) })
	return out
}

// Values drops the values of hidden fields from a record's values, keyed by
// field id. It returns the map it was given when nothing is hidden.
func (a *Access) Values(values map[string]any) map[string]any {
	if a == nil || len(a.hiddenFields) == 0 {
		return values
	}
	out := make(map[string]any, len(values))
	for key, value := range values {
		if id, err := uuid.Parse(key); err == nil && a.hiddenFields[id] {
			if r := a.reduced[id]; r != nil {
				if reduced, ok := r.value(value); ok {
					out[key] = reduced
				}
			}
			continue
		}
		out[key] = value
	}
	return out
}

func compareIDs(x, y uuid.UUID) int { return bytes.Compare(x[:], y[:]) }

// all returns every live field of the table, hidden or not.
func (t Table) all() []Field {
	if t.everyField != nil {
		return t.everyField
	}
	return t.Fields
}

// Unrestricted returns the table with every live field, also those its
// Access hides. Code that writes records uses it to keep what the member
// cannot see intact: a record in the trash keeps every value, and a new
// record gets every default. Never send what it reads to the member.
func (t Table) Unrestricted() Table {
	t.Fields = t.all()
	t.everyField = nil
	return t
}

// narrow returns the table as the role sees it: the hidden fields are left
// out of Fields.
func (a *Access) narrow(t Table) Table {
	t.Access = a
	if a == nil {
		return t
	}
	every := t.all()
	visible := make([]Field, 0, len(every))
	for _, f := range every {
		if !a.hiddenFields[f.ID] {
			visible = append(visible, f)
		}
	}
	if len(visible) != len(every) {
		t.everyField = every
	}
	t.Fields = visible
	return t
}

// publicAccess resolves the rules of a role in a base for a requester who is
// no member and sees no personal data: the visitor of a published view or
// form. q must see the base's tables and fields as the caller's transaction
// does. It returns nil when nothing narrows the role and the base has no
// personal data.
func (s *Service) publicAccess(ctx context.Context, q db.Querier, baseID uuid.UUID, role authz.Role) (*Access, error) {
	rules, err := rulesFor(ctx, q, baseID, role)
	if err != nil {
		return nil, err
	}
	flagged, err := hasPersonal(ctx, q, baseID)
	if err != nil {
		return nil, err
	}
	if rules.Empty() && !flagged {
		return nil, nil
	}
	g, err := s.loadGraph(ctx, q, baseID)
	if err != nil {
		return nil, err
	}
	return resolveAccess(g, role, rules, true), nil
}

// resolveAccess hides what the rules hide and everything that reads it:
//
//   - every field of a hidden table;
//   - a link to a hidden table, or to a table whose primary field is hidden,
//     because a link shows the primary values of the records it links to;
//   - a lookup or rollup through a hidden link or of a hidden field;
//   - a formula that reads a hidden field.
//
// Hiding spreads until nothing more changes, so a formula over a lookup of a
// hidden field is hidden too. Its result and its errors could tell what the
// hidden field holds.
func resolveAccess(g *Graph, role authz.Role, rules authz.Rules, hidePersonal bool) *Access {
	a := &Access{
		Role: role, rules: rules,
		hiddenTables: map[uuid.UUID]bool{}, hiddenFields: map[uuid.UUID]bool{}, readOnly: map[uuid.UUID]bool{},
	}
	for id, access := range rules.Tables {
		if access == authz.TableHide {
			a.hiddenTables[id] = true
		}
	}
	primaries := map[uuid.UUID]uuid.UUID{}
	for _, id := range g.fields {
		f := g.nodes[id].field
		if f.IsPrimary {
			primaries[f.TableID] = id
		}
		if a.hiddenTables[f.TableID] || rules.Fields[id] == authz.FieldHide {
			a.hiddenFields[id] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, id := range g.fields {
			if a.hiddenFields[id] {
				continue
			}
			for _, e := range g.reads[id] {
				hidden := a.hiddenFields[e.DependsOn]
				if e.Table {
					primary, ok := primaries[e.DependsOn]
					hidden = a.hiddenTables[e.DependsOn] || (ok && a.hiddenFields[primary])
				}
				if hidden {
					a.hiddenFields[id] = true
					changed = true
					break
				}
			}
		}
	}
	for id, access := range rules.Fields {
		if access == authz.FieldReadOnly && !a.hiddenFields[id] {
			a.readOnly[id] = true
		}
	}
	a.applyPersonal(g, hidePersonal)
	return a
}

// authorize checks that the actor's role in the table's base allows the
// action, and returns the table as that role sees it. A table the role may
// not see is not found, the same as one that does not exist, whatever the
// action. A change to the structure of the table, to its shared views or
// share links is refused while any rule narrows the role in the base: what
// the member cannot see must not be changed, copied or named back to them
// through a schema change.
func (s *Service) authorize(ctx context.Context, q db.Querier, actor auth.Actor, t Table, action authz.Action) (Table, error) {
	m, err := authz.New(q).MembershipIn(ctx, actor.UserID, t.WorkspaceID, t.BaseID)
	if err != nil {
		return Table{}, err
	}
	a, err := s.AccessForMember(ctx, q, t.BaseID, m)
	if err != nil {
		return Table{}, err
	}
	if !a.TableVisible(t.ID) {
		return Table{}, kernel.NotFound("table")
	}
	if err := m.Allow(ctx, action); err != nil {
		return Table{}, err
	}
	if blocksWrites(action) {
		if err := s.CheckWritable(ctx, t); err != nil {
			return Table{}, err
		}
	}
	if authz.Structural(action) && a.Narrows() {
		return Table{}, a.narrowedError(ctx, m)
	}
	return a.narrow(t), nil
}

// authorizeBase checks that the actor's role in the base allows the action,
// and returns the role's Access there. whole is for an action that reaches
// every table of the base at once, such as moving it to the trash: it is
// refused while any rule narrows the role in the base.
func (s *Service) authorizeBase(ctx context.Context, q db.Querier, actor auth.Actor, workspaceID, baseID uuid.UUID, action authz.Action, whole bool) (*Access, error) {
	m, err := authz.New(q).RequireIn(ctx, actor.UserID, workspaceID, baseID, action)
	if err != nil {
		return nil, err
	}
	a, err := s.AccessForMember(ctx, q, baseID, m)
	if err != nil {
		return nil, err
	}
	if whole && a.Narrows() {
		return nil, a.narrowedError(ctx, m)
	}
	return a, nil
}

// Visibility is what one member may see of one table. Webhooks,
// notifications and the realtime API call Service.Visibility before they
// send anything about a table's records to a member.
type Visibility struct {
	// Table is false when the member may not see the table at all: not a
	// member of its workspace, or the table is hidden from their role.
	Table  bool
	access *Access
	// primary is the table's primary field, whose value labels a record.
	primary uuid.UUID
}

// LabelVisible reports whether the member may see what labels a record of
// the table: its primary value. It is false when the primary field is
// personal data they may not see, and then a title, a link or a notification
// says "a record" or the table's name instead.
func (v Visibility) LabelVisible() bool {
	return v.Table && (v.primary == uuid.Nil || v.access.FieldVisible(v.primary))
}

// Field reports whether the member may see the field's values.
func (v Visibility) Field(id uuid.UUID) bool { return v.Table && v.access.FieldVisible(id) }

// Personal reports whether the field is personal data, whether or not the
// member sees it.
func (v Visibility) Personal(id uuid.UUID) bool { return v.Table && v.access.IsPersonal(id) }

// Narrows reports whether a rule narrows the member in the table's base.
func (v Visibility) Narrows() bool { return v.access.Narrows() }

// Writable reports whether table and field rules let the member change the
// field's values. The member's role must allow records.write as well.
func (v Visibility) Writable(id uuid.UUID) bool { return v.Table && v.access.FieldWritable(id) }

// Values keeps only the values the member may see, of a record keyed by
// field id. A member who may not see the table gets nothing.
func (v Visibility) Values(values map[string]any) map[string]any {
	if !v.Table {
		return map[string]any{}
	}
	return v.access.Values(values)
}

// Visibility answers what the user may see of the table: whether they may see
// it at all, and which of its fields. A user who is not a member of the
// table's workspace, or a table that does not exist, sees nothing; that is
// an answer, not an error. q may be the pool or a transaction.
func (s *Service) Visibility(ctx context.Context, q db.Querier, userID, tableID uuid.UUID) (Visibility, error) {
	t, err := loadTable(ctx, q, tableID, "")
	if kernel.AsNotFound(err) {
		return Visibility{}, nil
	}
	if err != nil {
		return Visibility{}, err
	}
	m, err := authz.New(q).MembershipIn(ctx, userID, t.WorkspaceID, t.BaseID)
	if kernel.AsNotFound(err) {
		return Visibility{}, nil
	}
	if err != nil {
		return Visibility{}, err
	}
	a, err := s.AccessForMember(ctx, q, t.BaseID, m)
	if err != nil {
		return Visibility{}, err
	}
	if !a.TableVisible(t.ID) {
		return Visibility{}, nil
	}
	v := Visibility{Table: true, access: a}
	for _, f := range t.Fields {
		if f.IsPrimary {
			v.primary = f.ID
		}
	}
	return v, nil
}

// AccessOf is AccessFor for a member: their role in the base decides. A user
// who is not a member gets a NotFound.
func (s *Service) AccessOf(ctx context.Context, q db.Querier, userID, workspaceID, baseID uuid.UUID) (*Access, error) {
	m, err := authz.New(q).MembershipIn(ctx, userID, workspaceID, baseID)
	if err != nil {
		return nil, err
	}
	return s.AccessForMember(ctx, q, baseID, m)
}

// PublicAccess is what a visitor of a published view link or form may see
// in a base: what the Viewer role sees. Read-only rules do not apply to a
// published form: it exists so that people outside add records, and it asks
// only the questions its editor chose.
func (s *Service) PublicAccess(ctx context.Context, q db.Querier, baseID uuid.UUID) (*Access, error) {
	a, err := s.publicAccess(ctx, q, baseID, authz.RoleViewer)
	if err != nil {
		return nil, fmt.Errorf("tables: public access: %w", err)
	}
	if a != nil {
		public := *a
		public.readOnly = map[uuid.UUID]bool{}
		public.public = true
		a = &public
	}
	return a, nil
}

// Public narrows a table loaded without a member to what a visitor of a
// published view or form may see. A table hidden from the Viewer role is
// not found.
func (s *Service) Public(ctx context.Context, q db.Querier, t Table) (Table, error) {
	a, err := s.PublicAccess(ctx, q, t.BaseID)
	if err != nil {
		return Table{}, err
	}
	if !a.TableVisible(t.ID) {
		return Table{}, kernel.NotFound("table")
	}
	return a.narrow(t), nil
}

// Narrow returns the table as the Access sees it, for a caller that loaded
// the table itself, such as a published view.
func (a *Access) Narrow(t Table) Table { return a.narrow(t) }

// impact leaves out of a dependency preview every field the role may not
// see, and every path that passes through one.
func (a *Access) impact(in api.Impact) api.Impact {
	if a == nil {
		return in
	}
	keep := func(items []api.DependencyImpact) []api.DependencyImpact {
		out := make([]api.DependencyImpact, 0, len(items))
		for _, item := range items {
			visible := a.FieldVisible(item.FieldID) && a.FieldVisible(item.Via) && a.TableVisible(item.Via)
			for _, id := range item.Path {
				visible = visible && a.FieldVisible(id)
			}
			if visible {
				out = append(out, item)
			}
		}
		return out
	}
	in.Direct, in.Transitive = keep(in.Direct), keep(in.Transitive)
	in.Total = len(in.Direct) + len(in.Transitive)
	return in
}

// fieldAccessOf is the access a rule gives the role to a visible field, as
// the API reports it: empty when no rule narrows it.
func fieldAccessOf(a *Access, id uuid.UUID) string {
	if a != nil && a.readOnly[id] {
		return string(authz.FieldReadOnly)
	}
	return ""
}
