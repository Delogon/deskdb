package tables

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"slices"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/secrets"
)

// Reduced forms of personal data (M6-A20, docs/PERMISSIONS.md "Reduced
// forms"). A personal text-like field may give a requester who may not see
// it in clear a reduced form instead of nothing: masked (a value exists, and
// nothing of it) or a pseudonym (a stable code per distinct value). Neither
// makes the data anonymous.
//
// The decision is made here, with the rest of Access, and a reduced field is
// still in hiddenFields. That keeps every path that knows nothing about
// reduced forms safe: it leaves the field out, as it does for a hidden one.
// The few paths that offer a reduced form ask this file: Values (history,
// realtime, webhooks and automations pass their values through it),
// Table.WithReduced and the SQL of the records service.

// SetPseudonyms gives the service the key that pseudonym codes derive from.
// Without a key a field whose handling is pseudonym stays hidden.
func (s *Service) SetPseudonyms(k *secrets.Keyring) { s.pseudonyms = k }

// What the API answers for a masked value.
const maskedKey = "masked"

// MaskedValue is the value the API gives for a masked field that holds a
// value: {"masked": true}.
func MaskedValue() map[string]any { return map[string]any{maskedKey: true} }

// reduction is how one field is reduced for one requester.
type reduction struct {
	handling string
	code     secrets.PseudonymKey // pseudonym only
	inner    []byte               // HMAC pads of code, for SQL
	outer    []byte
}

// ReducibleType reports whether a field of this type may be masked or given
// a pseudonym: the text-like types.
func ReducibleType(t fieldtypes.ID) bool {
	switch t {
	case fieldtypes.Text, fieldtypes.Email, fieldtypes.Phone, fieldtypes.URL:
		return true
	}
	return false
}

// reduce records which of the personal fields the requester may not see get
// a reduced form. A field that a rule hides, a computed field and a field
// of another type stay hidden, and so does a pseudonym field when the
// instance has no key.
func (s *Service) reduce(a *Access, g *Graph, baseID uuid.UUID) {
	if a == nil || !a.personalHide {
		return
	}
	for id := range a.personalOnly {
		f := g.nodes[id].field
		if f.PersonalHandling != HandlingMasked && f.PersonalHandling != HandlingPseudonym {
			continue
		}
		if len(g.reads[id]) > 0 || f.NotPersonal || !ReducibleType(f.Type) {
			continue
		}
		r := &reduction{handling: f.PersonalHandling}
		if r.handling == HandlingPseudonym {
			key, err := s.pseudonyms.PseudonymKey(baseID.String(), id.String())
			if err != nil {
				continue
			}
			r.code = key
			r.inner, r.outer = key.Pads()
		}
		if a.reduced == nil {
			a.reduced = map[uuid.UUID]*reduction{}
		}
		a.reduced[id] = r
	}
}

// value is the reduced form of a stored value, and false when there is
// nothing to show: an empty value is empty in every form.
func (r *reduction) value(v any) (any, bool) {
	text, ok := v.(string)
	if !ok || text == "" {
		return nil, false
	}
	if r.handling == HandlingMasked {
		return MaskedValue(), true
	}
	return r.code.Code(text), true
}

// Handling says how the field is reduced for this request: HandlingMasked,
// HandlingPseudonym, or "" when it is not reduced (clear, hidden, or not
// personal).
func (a *Access) Handling(id uuid.UUID) string {
	if a == nil || a.reduced[id] == nil {
		return ""
	}
	return a.reduced[id].handling
}

// ReducedSQL returns an SQL expression for the reduced form of the field's
// column: NULL for an empty value, a constant for a masked one and the code
// for a pseudonym. param adds a statement parameter and returns its
// placeholder. The code is computed by PostgreSQL as the HMAC that
// secrets.PseudonymKey.Code computes, so a filter or a grouping on a code
// needs no values in the server.
func (a *Access) ReducedSQL(id uuid.UUID, column string, param func(any) string) (string, bool) {
	if a == nil || a.reduced[id] == nil {
		return "", false
	}
	r := a.reduced[id]
	text := "(" + column + ")::text"
	if r.handling == HandlingMasked {
		return "(CASE WHEN " + text + " IS NULL OR " + text + " = '' THEN NULL ELSE 'masked' END)", true
	}
	hmac := "sha256(" + param(r.outer) + "::bytea || sha256(" + param(r.inner) + "::bytea || convert_to(" + text + ", 'UTF8')))"
	return "(CASE WHEN " + text + " IS NULL OR " + text + " = '' THEN NULL ELSE '" + secrets.PseudonymPrefix +
		"' || upper(substr(encode(" + hmac + ", 'hex'), 1, " + strconv.Itoa(secrets.CodeLength) + ")) END)", true
}

// WithReduced returns the table with the fields that have a reduced form for
// the requester added to Fields, in display order. Only code that knows how
// to read a reduced field calls it (the record queries); everything else
// keeps the table as authorize returned it.
func (t Table) WithReduced() Table {
	if t.Access == nil || len(t.Access.reduced) == 0 {
		return t
	}
	fields := slices.Clone(t.Fields)
	for _, f := range t.all() {
		if t.Access.reduced[f.ID] != nil {
			fields = append(fields, f)
		}
	}
	slices.SortStableFunc(fields, func(x, y Field) int { return x.Ordinal - y.Ordinal })
	t.Fields = fields
	return t
}

// ListedFields are the fields the requester is told about: those they see
// and those they get in a reduced form.
func (t Table) ListedFields() []Field {
	if t.Access == nil || len(t.Access.reduced) == 0 {
		return t.Fields
	}
	listed := t.WithReduced()
	return listed.Fields
}

// handlingRank orders the handlings by what they reveal.
var handlingRank = map[string]int{HandlingHidden: 0, HandlingMasked: 1, HandlingPseudonym: 2}

// applyHandling changes what members who may not see a flagged field get.
// Revealing more (hidden to masked, masked to pseudonym) needs an owner or
// admin, as taking the flag off does; revealing less does not. It runs inside
// the schema transaction of applyFieldPersonal, which writes the column.
func (s *Service) applyHandling(ctx context.Context, tx pgx.Tx, actor auth.Actor, t Table, field *Field, want string, record func(audit.Action, map[string]any) error) error {
	rank, ok := handlingRank[want]
	if !ok {
		return kernel.Invalid("The handling of personal data is hidden, masked or pseudonym.")
	}
	if want == field.PersonalHandling {
		return nil
	}
	if want != HandlingHidden {
		if !field.PersonalData {
			return kernel.Invalid("Mark the field as personal data before choosing what people without the permission get instead.")
		}
		if !ReducibleType(field.Type) {
			return kernel.Invalid("Only text, e-mail, phone and URL fields can be masked or given a pseudonym.")
		}
		if want == HandlingPseudonym {
			if _, err := s.pseudonyms.PseudonymKey(t.BaseID.String(), field.ID.String()); err != nil {
				return kernel.Invalid("Pseudonyms need the instance key (DESKDB_SECRET_KEY), which this server has not been given.")
			}
		}
	}
	if rank > handlingRank[field.PersonalHandling] {
		if err := requireManagesPersonal(ctx, tx, actor, t); err != nil {
			return err
		}
	}
	field.PersonalHandling = want
	return record(audit.PersonalHandlingSet, map[string]any{"handling": want})
}

// DistinctLimit is how far distinct values are counted for the warning that
// a pseudonym on a field with few of them shows the distribution.
const DistinctLimit = 20

// distinctValues counts the distinct non-empty values of a text-like field of
// the base, up to DistinctLimit. It reads no value out of the database.
func (s *Service) distinctValues(ctx context.Context, baseID, fieldID uuid.UUID) (int, error) {
	t, err := s.Load(ctx, tableOfField(ctx, s.pool, fieldID))
	if err != nil || t.BaseID != baseID {
		return 0, kernel.NotFound("field")
	}
	field, ok := t.Field(fieldID)
	if !ok || !ReducibleType(field.Type) || !field.HasColumn() {
		return 0, kernel.Invalid("Only text, e-mail, phone and URL fields can be masked or given a pseudonym.")
	}
	var n int
	col := sqlbuilder.Ident(field.PhysicalName)
	q := `SELECT count(*) FROM (SELECT DISTINCT ` + col + ` FROM ` + sqlbuilder.Ident(t.SchemaName, t.PhysicalName) +
		` WHERE ` + col + ` <> '' LIMIT ` + strconv.Itoa(DistinctLimit) + `) d`
	if err := s.pool.QueryRow(ctx, q).Scan(&n); err != nil {
		return 0, fmt.Errorf("tables: count distinct values: %w", err)
	}
	return n, nil
}

// ReduceJSON is the reduced form of a stored value in canonical JSON, as
// history and change views hold it. The boolean is false when the field is
// not reduced for this request; an empty result then means the value is
// empty in every form.
func (a *Access) ReduceJSON(id uuid.UUID, raw json.RawMessage) (json.RawMessage, bool) {
	if a == nil || a.reduced[id] == nil {
		return raw, false
	}
	var text string
	if json.Unmarshal(raw, &text) != nil || text == "" {
		return nil, true
	}
	reduced, _ := a.reduced[id].value(text)
	out, err := json.Marshal(reduced)
	if err != nil {
		return nil, true
	}
	return out, true
}

// reducedOperators are the filter operators a reduced form offers.
func reducedOperators(handling string) []fieldtypes.Operator {
	if handling == HandlingPseudonym {
		return []fieldtypes.Operator{fieldtypes.OpEq, fieldtypes.OpNeq, fieldtypes.OpIsEmpty, fieldtypes.OpIsNotEmpty}
	}
	return []fieldtypes.Operator{fieldtypes.OpIsEmpty, fieldtypes.OpIsNotEmpty}
}
