package tables

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/secrets"
)

func reducedAccess(t *testing.T) (*Access, uuid.UUID, uuid.UUID, uuid.UUID) {
	t.Helper()
	keys, err := secrets.NewKeyring(1, bytes.Repeat([]byte{9}, secrets.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	base, email, phone, number := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	table := uuid.New()
	g := newGraph()
	add := func(id uuid.UUID, typ fieldtypes.ID, handling string, primary bool) {
		g.nodes[id] = graphNode{field: Field{ID: id, TableID: table, Type: typ, PersonalData: true, PersonalHandling: handling, IsPrimary: primary}}
		g.fields = append(g.fields, id)
	}
	add(email, fieldtypes.Email, HandlingPseudonym, false)
	add(phone, fieldtypes.Phone, HandlingMasked, false)
	add(number, fieldtypes.Number, HandlingMasked, false) // not reducible: stays hidden
	s := &Service{pseudonyms: keys}
	a := resolveAccess(g, "viewer", authz.Rules{}, true)
	s.reduce(a, g, base)
	return a, email, phone, number
}

func TestOnlyTextLikePersonalFieldsAreReduced(t *testing.T) {
	a, email, phone, number := reducedAccess(t)
	if a.Handling(email) != HandlingPseudonym || a.Handling(phone) != HandlingMasked {
		t.Errorf("handling: email %q, phone %q", a.Handling(email), a.Handling(phone))
	}
	if a.Handling(number) != "" || a.Personal(number) != PersonalHidden {
		t.Errorf("a number is reduced: %q / %q", a.Handling(number), a.Personal(number))
	}
	if a.Personal(email) != HandlingPseudonym || a.Personal(phone) != HandlingMasked {
		t.Errorf("personalAccess: %q, %q", a.Personal(email), a.Personal(phone))
	}
	// Reduced fields are hidden to every path that knows nothing of them.
	if a.FieldVisible(email) || a.FieldVisible(phone) || a.FieldWritable(email) {
		t.Error("a reduced field must stay hidden and read-only for the paths that do not know it")
	}
}

func TestValuesCarryTheReducedForm(t *testing.T) {
	a, email, phone, number := reducedAccess(t)
	out := a.Values(map[string]any{email.String(): "ada@example.org", phone.String(): "123", number.String(): 5, "note": "x"})
	if code, _ := out[email.String()].(string); !secrets.IsCode(code) {
		t.Errorf("the e-mail = %v", out[email.String()])
	}
	if m, ok := out[phone.String()].(map[string]any); !ok || m["masked"] != true {
		t.Errorf("the phone = %v", out[phone.String()])
	}
	if _, has := out[number.String()]; has || out["note"] != "x" {
		t.Errorf("values = %v", out)
	}
	raw, ok := a.ReduceJSON(email, json.RawMessage(`"ada@example.org"`))
	var code string
	if !ok || json.Unmarshal(raw, &code) != nil || !secrets.IsCode(code) {
		t.Errorf("ReduceJSON = %s, %v", raw, ok)
	}
	if empty, ok := a.ReduceJSON(email, json.RawMessage(`""`)); !ok || len(empty) != 0 {
		t.Errorf("an empty value stays empty: %s, %v", empty, ok)
	}
}

func TestReducedSQLDoesNotCarryTheValue(t *testing.T) {
	a, email, phone, _ := reducedAccess(t)
	var params []any
	param := func(v any) string { params = append(params, v); return "$" + string(rune('0'+len(params))) }
	expr, ok := a.ReducedSQL(email, `"col"`, param)
	if !ok || len(params) != 2 || !strings.Contains(expr, "sha256") || !strings.Contains(expr, "'P-'") {
		t.Errorf("pseudonym SQL: %v %q %d", ok, expr, len(params))
	}
	expr, ok = a.ReducedSQL(phone, `"col"`, param)
	if !ok || strings.Contains(expr, "sha256") || !strings.Contains(expr, "'masked'") {
		t.Errorf("mask SQL: %v %q", ok, expr)
	}
	if _, ok := a.ReducedSQL(uuid.New(), `"col"`, param); ok {
		t.Error("an unknown field has a reduced form")
	}
}

func TestNoKeyNoPseudonym(t *testing.T) {
	base, email := uuid.New(), uuid.New()
	g := newGraph()
	g.nodes[email] = graphNode{field: Field{ID: email, TableID: uuid.New(), Type: fieldtypes.Email, PersonalData: true, PersonalHandling: HandlingPseudonym}}
	g.fields = append(g.fields, email)
	a := resolveAccess(g, "viewer", authz.Rules{}, true)
	(&Service{}).reduce(a, g, base)
	if a.Handling(email) != "" || a.Personal(email) != PersonalHidden {
		t.Errorf("without a key the field must stay hidden: %q / %q", a.Handling(email), a.Personal(email))
	}
}
