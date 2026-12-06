package tables

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
)

// This file is the personal-data part of Access (docs/PERMISSIONS.md,
// "Personal data"). A field is personal when it is flagged, when its table is
// flagged, or when it reads a personal field and nobody marked it "not
// personal data". A requester who does not see personal data in clear (the
// member lacks the permission, or the token lacks the capability personal)
// gets every personal field added to the hidden fields, so everything that
// already honours a field hidden by a rule honours this too: record lists,
// views, search, export, history, realtime and the rest.

// How a personal field is handled for a requester who does not see it in
// clear. The reduced forms (masked, pseudonym) are in access_reduce.go.
const (
	HandlingHidden    = "hidden"
	HandlingMasked    = "masked"
	HandlingPseudonym = "pseudonym"
)

// What Access.Personal answers for a field.
const (
	// PersonalClear: the field is personal data and the requester sees it.
	PersonalClear = "clear"
	// PersonalHidden: the field is personal data and the requester does not.
	PersonalHidden = "hidden"
)

// effectivePersonal returns the fields of the graph that are personal data:
// the flagged ones, those of a flagged table, and everything computed from
// one of them, unless it was marked "not personal data". A link to a table
// whose primary field is personal is personal, because it shows the primary
// values of the records it links to. The spread runs until nothing changes,
// the same way as resolveAccess spreads hiding.
func effectivePersonal(g *Graph, tableFlags map[uuid.UUID]bool) map[uuid.UUID]bool {
	out := map[uuid.UUID]bool{}
	primaries := map[uuid.UUID]uuid.UUID{}
	for _, id := range g.fields {
		f := g.nodes[id].field
		if f.IsPrimary {
			primaries[f.TableID] = id
		}
		computed := len(g.reads[id]) > 0
		switch {
		case f.PersonalData:
			out[id] = true
		case tableFlags[f.TableID] && (!computed || !f.NotPersonal):
			out[id] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, id := range g.fields {
			f := g.nodes[id].field
			if out[id] || f.NotPersonal {
				continue
			}
			for _, e := range g.reads[id] {
				personal := out[e.DependsOn]
				if e.Table {
					primary, ok := primaries[e.DependsOn]
					personal = ok && out[primary]
				}
				if personal {
					out[id] = true
					changed = true
					break
				}
			}
		}
	}
	return out
}

// Personal says how the field is handled for this request: "" when it is not
// personal data, PersonalClear when it is and the requester sees it, and
// PersonalHidden when it is and the requester does not.
func (a *Access) Personal(id uuid.UUID) string {
	switch {
	case a == nil || !a.personal[id]:
		return ""
	case a.reduced[id] != nil:
		return a.reduced[id].handling
	case a.hiddenFields[id]:
		return PersonalHidden
	default:
		return PersonalClear
	}
}

// IsPersonal reports whether the field is personal data, as far as its table
// and what it reads make it so.
func (a *Access) IsPersonal(id uuid.UUID) bool { return a != nil && a.personal[id] }

// Creatable reports whether the visitor of a published form may set the
// field's value though they may not see it: a personal field which no rule
// hides or makes read-only, and which is filled in by people rather than
// computed. Only PublicAccess answers yes: the visitor reads nothing back. A
// member or token without the permission may not set it at all, because a
// reduced form of their own record would tell them whether a guessed value
// is someone else's (docs/PERMISSIONS.md, "Writing without the permission").
func (a *Access) Creatable(id uuid.UUID) bool { return a != nil && a.public && a.creatable[id] }

// PersonalTokenOnly reports whether the requester misses personal data only
// because the API token lacks the capability personal: its owner has the
// permission.
func (a *Access) PersonalTokenOnly() bool { return a != nil && a.personalHide && a.tokenOnly }

// SeesPersonal reports whether the requester sees personal data in clear.
// A nil Access narrows nothing and so does.
func (a *Access) SeesPersonal() bool { return a == nil || !a.personalHide }

// HiddenPersonalCount is the number of the table's fields that are hidden
// from the requester only because they are personal data. A field hidden by
// a rule stays unnamed and uncounted.
func (a *Access) HiddenPersonalCount(t Table) int {
	if a == nil || !a.personalHide {
		return 0
	}
	n := 0
	for _, f := range t.all() {
		if a.personalOnly[f.ID] && a.reduced[f.ID] == nil {
			n++
		}
	}
	return n
}

// Table's personal flags of a base, by table.
func tableFlags(g *Graph) map[uuid.UUID]bool { return g.personalTables }

// hasPersonal reports whether anything in the base is flagged as personal
// data: the fast path of AccessForMember, so a base without a flag costs
// nothing more than before.
func hasPersonal(ctx context.Context, q db.Querier, baseID uuid.UUID) (bool, error) {
	var has bool
	err := q.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.tables t
		               WHERE t.base_id = $1 AND t.deleted_at IS NULL AND t.personal_data)
		    OR EXISTS (SELECT 1 FROM deskdb.fields f JOIN deskdb.tables t ON t.id = f.table_id
		               WHERE t.base_id = $1 AND t.deleted_at IS NULL AND f.deleted_at IS NULL AND f.personal_data)`,
		baseID).Scan(&has)
	if err != nil {
		return false, fmt.Errorf("tables: check personal data: %w", err)
	}
	return has, nil
}

// AccessForMember resolves what a member may see and change in a base: the
// rules of their role (AccessFor) and, when the request does not see personal
// data in clear, every personal field hidden on top. It returns nil when
// nothing applies, which is the case for an owner or admin in a base without
// personal data and for anyone in a base that has neither rules nor flags.
func (s *Service) AccessForMember(ctx context.Context, q db.Querier, baseID uuid.UUID, m authz.Membership) (*Access, error) {
	rules, err := rulesFor(ctx, q, baseID, m.Role)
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
	a := resolveAccess(g, m.Role, rules, !authz.SeesPersonal(ctx, m))
	a.tokenOnly = authz.TokenLacksPersonal(ctx, m)
	s.reduce(a, g, baseID)
	return a, nil
}

// rulesFor reads the rules of the role in the base; a role they do not apply
// to has none.
func rulesFor(ctx context.Context, q db.Querier, baseID uuid.UUID, role authz.Role) (authz.Rules, error) {
	if !role.Restricted() {
		return authz.Rules{}, nil
	}
	return authz.New(q).RulesIn(ctx, baseID, role)
}

// applyPersonal adds the personal fields to what the access hides. hide is
// true for a requester who does not see personal data in clear.
func (a *Access) applyPersonal(g *Graph, hide bool) {
	a.personal = effectivePersonal(g, tableFlags(g))
	a.personalHide = hide
	a.personalOnly = map[uuid.UUID]bool{}
	a.creatable = map[uuid.UUID]bool{}
	if !hide {
		return
	}
	for id := range a.personal {
		if a.hiddenFields[id] {
			continue
		}
		a.hiddenFields[id] = true
		a.personalOnly[id] = true
		f := g.nodes[id].field
		if !f.IsReadOnly() && !a.readOnly[id] {
			a.creatable[id] = true
		}
	}
}

// PersonalFields lists the personal fields of the access, by id, in a stable
// order, for the page that lists them.
func (a *Access) PersonalFields() []uuid.UUID {
	if a == nil {
		return nil
	}
	out := make([]uuid.UUID, 0, len(a.personal))
	for id := range a.personal {
		out = append(out, id)
	}
	slices.SortFunc(out, compareIDs)
	return out
}

// SeesPersonal reports whether the member sees personal data in clear in the
// table's base.
func (v Visibility) SeesPersonal() bool { return v.access.SeesPersonal() }

// NarrowTrash narrows trash entries to what the user may see of them
// (M6-A19): the label of a record whose primary field is personal data they
// may not see is replaced by its id, and the entry of a field that is
// personal data they may not see is left out. Install it with
// trash.Service.SetListNarrower.
func (s *Service) NarrowTrash(ctx context.Context, q db.Querier, userID uuid.UUID, items []api.TrashItem) ([]api.TrashItem, error) {
	tableIDs := map[uuid.UUID]bool{}
	var fieldIDs []uuid.UUID
	for _, it := range items {
		switch it.Kind {
		case "record":
			if it.ParentID != nil {
				tableIDs[*it.ParentID] = true
			}
		case "field":
			fieldIDs = append(fieldIDs, it.ObjectID)
			if it.ParentID != nil {
				tableIDs[*it.ParentID] = true
			}
		}
	}
	if len(tableIDs) == 0 {
		return items, nil
	}
	visibility := make(map[uuid.UUID]Visibility, len(tableIDs))
	for id := range tableIDs {
		v, err := s.Visibility(ctx, q, userID, id)
		if err != nil {
			return nil, err
		}
		visibility[id] = v
	}
	flagged := map[uuid.UUID]bool{}
	if len(fieldIDs) > 0 {
		rows, err := q.Query(ctx, `
			SELECT f.id FROM deskdb.fields f JOIN deskdb.tables t ON t.id = f.table_id
			WHERE f.id = ANY($1) AND (f.personal_data OR t.personal_data AND NOT f.not_personal)`, fieldIDs)
		if err != nil {
			return nil, fmt.Errorf("tables: read personal fields in the trash: %w", err)
		}
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			flagged[id] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	out := make([]api.TrashItem, 0, len(items))
	for _, it := range items {
		if it.ParentID == nil {
			out = append(out, it)
			continue
		}
		v, known := visibility[*it.ParentID]
		switch {
		case !known || !v.Table:
		case it.Kind == "record" && !v.LabelVisible():
			it.Label = it.ObjectID.String()
		case it.Kind == "field" && flagged[it.ObjectID] && !v.SeesPersonal():
			continue
		}
		out = append(out, it)
	}
	return out, nil
}

// WithoutPersonal returns the table without its personal fields, for code
// that must not carry them (an automation without "include personal data").
func (t Table) WithoutPersonal() Table {
	if t.Access == nil || len(t.Access.personal) == 0 {
		return t
	}
	kept := make([]Field, 0, len(t.Fields))
	for _, f := range t.Fields {
		if !t.Access.personal[f.ID] {
			kept = append(kept, f)
		}
	}
	t.Fields = kept
	return t
}

// ReadsPersonal reports whether the field is personal data that the table,
// as loaded, leaves out or does not show: used to say why a field cannot be
// named.
func (t Table) ReadsPersonal(id uuid.UUID) bool {
	return t.Access != nil && t.Access.personal[id]
}

// Personal returns those of fieldIDs that are personal data, flagged or
// computed from a flagged field. It checks nothing about who asks: the AI
// layer calls it to keep personal values from the provider (ai.PersonalFields).
func (s *Service) Personal(ctx context.Context, fieldIDs []uuid.UUID) ([]uuid.UUID, error) {
	if len(fieldIDs) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT t.base_id FROM deskdb.fields f JOIN deskdb.tables t ON t.id = f.table_id
		WHERE f.id = ANY($1)`, fieldIDs)
	if err != nil {
		return nil, fmt.Errorf("tables: bases of fields: %w", err)
	}
	baseIDs, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("tables: bases of fields: %w", err)
	}
	var out []uuid.UUID
	for _, baseID := range baseIDs {
		flagged, err := hasPersonal(ctx, s.pool, baseID)
		if err != nil {
			return nil, err
		}
		if !flagged {
			continue
		}
		g, err := s.loadGraph(ctx, s.pool, baseID)
		if err != nil {
			return nil, err
		}
		personal := effectivePersonal(g, tableFlags(g))
		for _, id := range fieldIDs {
			if personal[id] {
				out = append(out, id)
			}
		}
	}
	return out, nil
}
