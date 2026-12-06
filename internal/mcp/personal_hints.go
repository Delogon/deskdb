package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/tables"
)

// This file is what the read tools say about personal data (M6-A21). The
// service layer already hides and reduces it (M6-A19, A20); here the agent is
// told, so that it does not report "no e-mail on file" for a value it was
// not given, and a person can see from the answer what the owner of the
// connection can change.

// personalRefusal is what a connection that may not see personal data says
// when it is asked for some.
const personalRefusal = "This connection may not see personal data. Its owner can allow it in DeskDB."

// How a field's personal data reaches this token. clear, masked and
// pseudonym come from tables.Access.Personal; hidden is a field left out.
const (
	accessClear     = tables.PersonalClear
	accessHidden    = tables.PersonalHidden
	accessMasked    = tables.HandlingMasked
	accessPseudonym = tables.HandlingPseudonym
)

// personalAccessOf says how this token gets the field: "" when the field is
// not personal data, else clear, pseudonym, masked or hidden. A field that the
// table as loaded does not hold is hidden. The handling of a field that is
// not in clear is what tables.Access reports for it; before the reduced forms
// of A20 that is hidden only.
func personalAccessOf(t tables.Table, id uuid.UUID) string {
	return t.Access.Personal(id)
}

// markPersonal sets the personal marks of a field's line.
func markPersonal(line *fieldLine, t tables.Table, f tables.Field) {
	if access := personalAccessOf(t, f.ID); access != "" {
		line.Personal, line.PersonalAccess = true, access
	}
}

// ownerTable loads the table as the token's owner would see it in the web
// app, without the token's limits. It is used for names and counts only,
// never for values, to decide whether the owner may know that a field the
// token does not get exists.
func (e *Env) ownerTable(ctx context.Context, t tables.Table) (tables.Table, bool) {
	owner, err := e.Tables.Get(authz.WithGrant(ctx, nil), e.Actor, t.ID, authz.ActionRead)
	if err != nil {
		return tables.Table{}, false
	}
	return owner, true
}

// hiddenPersonalFields lists the personal fields this token does not get, but
// whose owner may know exist: the owner sees personal data in the app, only
// the token lacks the capability. For an owner who may not see personal
// data, nothing is named, as in the API, which only counts them.
func (e *Env) hiddenPersonalFields(ctx context.Context, t tables.Table) []tables.Field {
	if t.Access.HiddenPersonalCount(t) == 0 {
		return nil
	}
	owner, ok := e.ownerTable(ctx, t)
	if !ok || !owner.Access.SeesPersonal() {
		return nil
	}
	var out []tables.Field
	for _, f := range owner.Fields {
		if t.Access.PersonalOnlyHidden(f.ID) {
			out = append(out, f)
		}
	}
	return out
}

// hiddenPersonalLines are the lines of describe_base for the fields in
// hiddenPersonalFields: name and type, marked hidden.
func (e *Env) hiddenPersonalLines(ctx context.Context, t tables.Table) []fieldLine {
	var out []fieldLine
	for _, f := range e.hiddenPersonalFields(ctx, t) {
		out = append(out, fieldLine{Name: f.Name, Type: string(f.Type), Personal: true, PersonalAccess: accessHidden})
	}
	return out
}

// personalTally counts, over the tables of one answer, the personal fields
// that were left out or reduced.
type personalTally struct{ hidden, reduced int }

func (p *personalTally) add(t tables.Table, only map[uuid.UUID]bool) {
	if len(only) == 0 {
		p.hidden += t.Access.HiddenPersonalCount(t)
	}
	for _, f := range t.Fields {
		if len(only) > 0 && !only[f.ID] {
			continue
		}
		switch personalAccessOf(t, f.ID) {
		case accessMasked, accessPseudonym:
			p.reduced++
		}
	}
}

// note is the sentence for the result, or "".
func (p personalTally) note() string {
	var parts []string
	if p.hidden > 0 {
		parts = append(parts, fmt.Sprintf("%s %d personal field(s) are left out of this answer: an empty or missing field here does not mean there is no value, so do not report one as absent.",
			personalRefusal, p.hidden))
	}
	if p.reduced > 0 {
		parts = append(parts, fmt.Sprintf("%d personal field(s) come back reduced (masked, or as pseudonyms): they are not the real values.", p.reduced))
	}
	return strings.Join(parts, " ")
}

// tableTally is the tally of one table, for the fields asked for (all when
// none are named).
func tableTally(t tables.Table, asked []uuid.UUID) personalTally {
	only := map[uuid.UUID]bool{}
	for _, id := range asked {
		only[id] = true
	}
	var p personalTally
	p.add(t, only)
	return p
}

// withNote adds a sentence to a hint.
func withNote(hint, note string) string {
	return strings.TrimSpace(hint + " " + note)
}

// refuseHiddenPersonal answers a request that names a personal field the
// token does not get (to read, filter or sort by) with what the owner can do,
// instead of "unknown field". It does so only when the owner may know the
// field exists; for anyone else the field is as unknown as any other.
func (e *Env) refuseHiddenPersonal(ctx context.Context, t tables.Table, refs []string) error {
	if len(refs) == 0 || t.Access.HiddenPersonalCount(t) == 0 {
		return nil
	}
	hidden := e.hiddenPersonalFields(ctx, t)
	for _, ref := range refs {
		id, isID := parseID(ref)
		for _, f := range hidden {
			if (isID && f.ID == id) || (!isID && strings.EqualFold(f.Name, ref)) {
				return UserErrorf("The field '%s' is personal data. %s", f.Name, personalRefusal)
			}
		}
	}
	return nil
}

// filterFieldRefs lists the fields a filter tree names.
func filterFieldRefs(n *FilterNode) []string {
	if n == nil {
		return nil
	}
	var out []string
	if n.Field != "" {
		out = append(out, n.Field)
	}
	for i := range n.Args {
		out = append(out, filterFieldRefs(&n.Args[i])...)
	}
	return out
}

// queryRefs lists every field a query names: the fields to return, the
// filter's and the sorts'.
func queryRefs(in queryRecordsInput) []string {
	refs := append([]string(nil), in.Fields...)
	refs = append(refs, filterFieldRefs(in.Filter)...)
	for _, s := range in.Sorts {
		refs = append(refs, s.Field)
	}
	return refs
}
