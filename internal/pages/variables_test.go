package pages

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

func TestVariableValues(t *testing.T) {
	id := uuid.NewString()
	const refused, unset = "refused", ""
	for _, c := range []struct{ typ, given, want string }{
		{VarText, `"x"`, `"x"`}, {VarText, `""`, unset}, {VarText, `1`, refused}, {VarText, `"a\u0000b"`, refused},
		{VarText, `"` + strings.Repeat("x", 1001) + `"`, refused}, {VarText, `null`, unset}, {VarText, `{"var":"me"}`, refused},
		{VarNumber, `12345678901234567890.123`, `12345678901234567890.123`}, {VarNumber, `"1"`, refused}, {VarNumber, `1e999`, refused},
		{VarNumber, strings.Repeat("1", 200), refused}, {VarCheckbox, `false`, `false`}, {VarCheckbox, `"true"`, refused},
		{VarDate, `"2026-02-28"`, `"2026-02-28"`}, {VarDate, `"2026-02-30"`, refused}, {VarDate, `"0000-01-01"`, refused}, {VarDate, `"9999-12-31"`, refused},
		{VarDate, `"2026-02-28T10:00:00Z"`, refused},
		{VarDateRange, `{"from":"2026-01-01","to":null}`, `{"from":"2026-01-01"}`}, {VarDateRange, `{}`, unset},
		{VarDateRange, `{"from":"x"}`, refused}, {VarDateRange, `{"since":"2026-01-01"}`, refused}, {VarDateRange, `["2026-01-01"]`, refused},
		{VarSelect, `"a"`, `"a"`}, {VarSelect, `["a","b","a"]`, `["a","b"]`}, {VarSelect, `[]`, unset}, {VarSelect, `[1]`, refused}, {VarSelect, `{"a":1}`, refused},
		{VarRecord, `"` + strings.ToUpper(id) + `"`, `"` + id + `"`}, {VarRecord, `"x"`, refused}, {VarRecord, `["` + id + `"]`, refused},
		{VarPerson, `"` + uuid.Nil.String() + `"`, refused}, {VarPerson, `{`, refused}, {"other", `"x"`, refused},
	} {
		value, ok := variableValue(c.typ, json.RawMessage(c.given))
		got := string(value)
		if !ok {
			got = refused
		}
		if got != c.want {
			t.Errorf("%s %.60s: %q, want %q", c.typ, c.given, got, c.want)
		}
	}
}

func TestVariablesInFilters(t *testing.T) {
	word, day, moment := uuid.New(), uuid.New(), uuid.New()
	table := tables.Table{Fields: []tables.Field{
		{ID: word, Type: fieldtypes.Text}, {ID: day, Type: fieldtypes.Date}, {ID: moment, Type: fieldtypes.DateTime},
	}}
	b := binder{
		vars: Values{
			"text": json.RawMessage(`"done"`), "big": json.RawMessage(`12345678901234567890`), "none": json.RawMessage(`null`),
			"many": json.RawMessage(`["a","b"]`), "day": json.RawMessage(`"2026-03-01"`), "from": json.RawMessage(`{"from":"2026-03-01"}`),
			"span":   json.RawMessage(`{"from":"2026-03-01","to":"2026-03-02"}`),
			VarToday: json.RawMessage(`"2026-03-02"`), VarNow: json.RawMessage(`"2026-03-02T09:30:00Z"`),
		},
		types: map[string]string{"day": VarDate, "from": VarDateRange, "span": VarDateRange, VarToday: VarDate, VarNow: VarDate},
		days:  map[string]daySpan{"2026-03-01": {"S1", "E1"}, "2026-03-02": {"S2", "E2"}},
	}
	leaf := func(field uuid.UUID, op, name string) api.Filter {
		return api.Filter{Operator: op, FieldID: &field, Value: map[string]any{"var": name}}
	}
	plain := api.Filter{Operator: "eq", FieldID: &word, Value: "x"}
	and := func(args ...api.Filter) api.Filter { return api.Filter{Operator: "and", Args: args} }
	or := func(args ...api.Filter) api.Filter { return api.Filter{Operator: "or", Args: args} }

	names := strings.NewReplacer(word.String(), "word", day.String(), "day", moment.String(), "moment")
	var write func(f *api.Filter) string
	write = func(f *api.Filter) string {
		if f == nil {
			return "all"
		}
		if len(f.Args) > 0 {
			parts := []string{}
			for i := range f.Args {
				parts = append(parts, write(&f.Args[i]))
			}
			return f.Operator + "(" + strings.Join(parts, " ") + ")"
		}
		raw, _ := json.Marshal(f.Value)
		return names.Replace(f.FieldID.String()) + " " + f.Operator + " " + string(raw)
	}
	for _, c := range []struct {
		filter api.Filter
		want   string
	}{
		{and(leaf(word, "eq", "unset"), leaf(word, "eq", "text"), plain), `and(word eq "done" word eq "x")`},
		{or(leaf(word, "eq", "none"), plain), "all"},
		{and(leaf(word, "eq", "unset")), "all"},
		{leaf(word, "eq", "big"), `word eq 12345678901234567890`},
		{leaf(word, "eq", "many"), `or(word eq "a" word eq "b")`},
		{leaf(word, "notContains", "many"), `and(word notContains "a" word notContains "b")`},
		{leaf(day, "eq", "day"), `day eq "2026-03-01"`},
		{leaf(day, "lt", VarNow), `day lt "2026-03-02"`},
		{leaf(moment, "lt", VarNow), `moment lt "2026-03-02T09:30:00Z"`},
		{leaf(moment, "eq", VarToday), `and(moment gte "S2" moment lt "E2")`},
		{leaf(moment, "gt", "day"), `and(moment gte "E1")`},
		{leaf(moment, "lte", "day"), `and(moment lt "E1")`},
		{leaf(day, "eq", "span"), `and(day gte "2026-03-01" day lte "2026-03-02")`},
		{leaf(day, "neq", "span"), `or(day lt "2026-03-01" day gt "2026-03-02" day isEmpty null)`},
		{leaf(moment, "eq", "from"), `and(moment gte "S1")`},
		{leaf(moment, "lte", "from"), "all"},
	} {
		before := write(&c.filter)
		if got := write(b.bind(table, &c.filter)); got != c.want {
			t.Errorf("%s: %s, want %s", before, got, c.want)
		}
		if write(&c.filter) != before {
			t.Errorf("%s was changed", before)
		}
	}
}

// A condition that can never work with its variable is a problem of the page,
// before anybody opens it.
func TestAConditionHasToFitItsVariable(t *testing.T) {
	table, field := uuid.New(), uuid.New()
	var seen []any
	s := &Schema{
		Tables: map[uuid.UUID]tables.Table{table: {ID: table, Fields: []tables.Field{{ID: field, Type: fieldtypes.Date}}}},
		CheckQuery: func(_ tables.Table, _ []api.Sort, f *api.Filter) error {
			if f != nil {
				seen = append(seen, f.Value)
			}
			return nil
		},
	}
	c := &Check{Schema: s, Variables: map[string]Variable{"n": {Name: "n", Type: VarNumber}, VarNow: {Name: VarNow, Type: VarDate}}}
	type props struct {
		TableID uuid.UUID   `json:"tableId" ref:"table"`
		Filter  *api.Filter `json:"filter" of:"tableId"`
	}
	c.checkQueries(&props{TableID: table, Filter: &api.Filter{Operator: "eq", FieldID: &field, Value: map[string]any{"var": "n"}}})
	if len(seen) != 1 || seen[0] != json.Number("1") {
		t.Fatalf("checked with %v", seen)
	}
}

// Reading a page is enough to read records through it, so the two rights must
// never come apart.
func TestWhoeverReadsPagesReadsRecords(t *testing.T) {
	if authz.GroupOf(authz.ActionPageRead) != authz.GroupOf(authz.ActionRead) {
		t.Error("a token could read pages and not records")
	}
	for _, role := range []authz.Role{authz.RoleOwner, authz.RoleAdmin, authz.RoleEditor, authz.RoleCommenter, authz.RoleViewer} {
		if authz.Can(role, authz.ActionPageRead) && !authz.Can(role, authz.ActionRead) {
			t.Errorf("%s may read pages and not records", role)
		}
	}
}

func TestARequestWithoutAReaderReadsNothing(t *testing.T) {
	if _, err := (DataRequest{}).Table(t.Context(), uuid.New()); err != ErrNotAvailable {
		t.Fatalf("got %v", err)
	}
}
