package records

import (
	"encoding/json"
	kpage "github.com/Delogon/deskdb/internal/kernel/page"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

// These tests pin the SQL the engine generates. Whether PostgreSQL accepts and
// executes the statements is covered by the integration tests, which run them
// against a real database.

var (
	wsID     = uuid.MustParse("00000000-0000-7000-8000-000000000001")
	tableID  = uuid.MustParse("00000000-0000-7000-8000-000000000002")
	nameID   = uuid.MustParse("00000000-0000-7000-8000-000000000010")
	priceID  = uuid.MustParse("00000000-0000-7000-8000-000000000011")
	statusID = uuid.MustParse("00000000-0000-7000-8000-000000000012")
	notesID  = uuid.MustParse("00000000-0000-7000-8000-000000000013")
	doneID   = "kmmmkmmmmm" // an option id, ten characters

	schema = `"b_test"."products"`
	col    = func(name string) string { return schema + "." + `"` + name + `"` }
)

func testTable() tables.Table {
	decimal, _ := json.Marshal(map[string]any{"format": "decimal", "precision": 2})
	selects, _ := json.Marshal(map[string]any{"options": []map[string]string{
		{"id": "aaaaaaaaaa", "name": "To do"}, {"id": doneID, "name": "Done"},
	}})
	return tables.Table{
		ID: tableID, WorkspaceID: wsID, SchemaName: "b_test", PhysicalName: "products",
		Fields: []tables.Field{
			{ID: nameID, TableID: tableID, Name: "Name", Type: fieldtypes.Text, PhysicalName: "name", Ordinal: 0, IsPrimary: true},
			{ID: priceID, TableID: tableID, Name: "Price", Type: fieldtypes.Number, PhysicalName: "price", Options: decimal, Ordinal: 1},
			{ID: statusID, TableID: tableID, Name: "Status", Type: fieldtypes.SingleSelect, PhysicalName: "status", Options: selects, Ordinal: 2},
			{ID: notesID, TableID: tableID, Name: "Created", Type: fieldtypes.CreatedTime, PhysicalName: "created_at", Ordinal: 3},
		},
	}
}

func testService(t *testing.T) (*Service, tables.Table) {
	t.Helper()
	svc := &Service{tables: tables.New(nil, authz.New(nil), fieldtypes.NewRegistry(), tables.Options{})}
	return svc, testTable()
}

// selectList is the start of every page query.
var selectList = `SELECT ` + col("id") + `, ` + col("created_at") + `, ` + col("created_by") +
	`, ` + col("updated_at") + `, ` + col("updated_by") + `, ` + col("name") +
	`, ` + col("price") + `, ` + col("status") + ` FROM ` + schema

func TestCompileShapes(t *testing.T) {
	s, table := testService(t)

	t.Run("no sort orders by id", func(t *testing.T) {
		got, err := s.compile(table, Query{}, 200, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := selectList + ` ORDER BY ` + col("id") + ` ASC LIMIT $1`
		if got.sql != want {
			t.Errorf("sql\n got  %s\n want %s", got.sql, want)
		}
		if len(got.args) != 1 || got.args[0] != any(int32(201)) {
			t.Errorf("args = %#v, want one more than the page size", got.args)
		}
	})

	t.Run("one sort, descending, empty values last", func(t *testing.T) {
		got, err := s.compile(table, Query{Sorts: []api.Sort{{FieldID: nameID, Direction: api.Descending}}}, 200, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := selectList + ` ORDER BY (` + col("name") + `) DESC NULLS LAST, ` + col("id") + ` ASC LIMIT $1`
		if got.sql != want {
			t.Errorf("sql\n got  %s\n want %s", got.sql, want)
		}
	})

	t.Run("a select sorts by the order of its options", func(t *testing.T) {
		got, err := s.compile(table, Query{Sorts: []api.Sort{{FieldID: statusID}}}, 200, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := ` ORDER BY (array_position(ARRAY[$1,$2]::text[], ` + col("status") + `)) ASC NULLS LAST, ` + col("id") + ` ASC LIMIT $3`
		if !strings.HasSuffix(got.sql, want) {
			t.Errorf("sql ends in\n got  %s\n want %s", got.sql[len(selectList):], want)
		}
		// The option ids are parameters, never spliced into the statement.
		wantArgs := []any{"aaaaaaaaaa", doneID, int32(201)}
		if len(got.args) != len(wantArgs) {
			t.Fatalf("args = %#v, want %#v", got.args, wantArgs)
		}
		for i := range wantArgs {
			if got.args[i] != wantArgs[i] {
				t.Errorf("arg %d = %#v, want %#v", i, got.args[i], wantArgs[i])
			}
		}
	})

	t.Run("filter group", func(t *testing.T) {
		priceAbove := func(v any) api.Filter { return api.Filter{Operator: "gt", FieldID: &priceID, Value: v} }
		c, err := s.compile(table, Query{Filter: &api.Filter{Operator: "and", Args: []api.Filter{
			priceAbove(10),
			{Operator: "or", Args: []api.Filter{
				{Operator: "eq", FieldID: &statusID, Value: doneID},
				{Operator: "contains", FieldID: &nameID, Value: "pro"},
			}},
		}}}, 200, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, fragment := range []string{
			` WHERE `, `(` + col("price") + ` > $1::numeric)`, ` AND `,
			`(` + col("status") + ` = $2)`, ` OR `, `(` + col("name") + ` ILIKE $3 ESCAPE '\')`,
		} {
			if !strings.Contains(c.sql, fragment) {
				t.Errorf("the statement lacks %q:\n%s", fragment, c.sql)
			}
		}
		// "AND" must join the two halves of the group, not sit inside the "or".
		if i, j := strings.Index(c.sql, " AND "), strings.Index(c.sql, " OR "); i >= j {
			t.Errorf("the AND should come before the OR:\n%s", c.sql)
		}
		wantArgs := []any{"10", doneID, "%pro%", int32(201)}
		if len(c.args) != len(wantArgs) {
			t.Fatalf("args = %#v, want %#v", c.args, wantArgs)
		}
		for i := range wantArgs {
			if c.args[i] != wantArgs[i] {
				t.Errorf("arg %d = %#v, want %#v", i, c.args[i], wantArgs[i])
			}
		}
	})

	t.Run("a hostile filter value is a parameter", func(t *testing.T) {
		c, err := s.compile(table, Query{Filter: &api.Filter{
			Operator: "eq", FieldID: &nameID, Value: "x'); DROP TABLE products; --",
		}}, 200, nil)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(c.sql, "DROP") {
			t.Errorf("a value reached the statement as text:\n%s", c.sql)
		}
	})
}

// Paging must continue exactly after a row: past the last sort key, or equal
// on it and past the keys before it, with empty values last in both directions
// and the id as the final tie-breaker.
func TestAfterCursor(t *testing.T) {
	s, table := testService(t)
	sorts := []api.Sort{
		{FieldID: nameID, Direction: api.Ascending},
		{FieldID: statusID, Direction: api.Descending},
	}
	name, id := col("name"), col("id")
	// The status is compared by its position in the list of options. The
	// option ids are parameters, numbered afresh each time the expression is
	// written.
	statusExpr := func(first int) string {
		return "array_position(ARRAY[$" + itoa(first) + ",$" + itoa(first+1) + "]::text[], " + col("status") + ")"
	}

	cases := []struct {
		name string
		cur  pageCursor
		// want is the complete WHERE clause.
		want  string
		nArgs int
	}{
		{
			name: "after a row with values",
			cur: pageCursor{
				K:  []json.RawMessage{json.RawMessage(`"Beta"`), json.RawMessage(`"` + doneID + `"`)},
				ID: tableID,
			},
			want: ` WHERE ((((` + name + `) > ($5) OR (` + name + `) IS NULL) OR (((` + name + `) IS NOT DISTINCT FROM ($5)) AND ` +
				`(((` + statusExpr(2) + `) < ($4) OR (` + statusExpr(2) + `) IS NULL) OR ` +
				`(((` + statusExpr(2) + `) IS NOT DISTINCT FROM ($4)) AND ` + id + ` > $1)))))`,
			nArgs: 8,
		},
		{
			// Nothing comes after an empty name but other empty names, so the
			// "past the name" half is dropped.
			name: "after a row with an empty first value",
			cur: pageCursor{
				K:  []json.RawMessage{json.RawMessage(`null`), json.RawMessage(`"aaaaaaaaaa"`)},
				ID: tableID,
			},
			want: ` WHERE ((FALSE OR ((` + name + `) IS NULL AND (((` + statusExpr(2) + `) < ($4) OR (` + statusExpr(2) + `) IS NULL) OR ` +
				`(((` + statusExpr(2) + `) IS NOT DISTINCT FROM ($4)) AND ` + id + ` > $1)))))`,
			nArgs: 7,
		},
		{
			// Past an empty status comes nothing, not even other empty ones:
			// the id decides among them.
			name: "after a row with an empty second value",
			cur: pageCursor{
				K:  []json.RawMessage{json.RawMessage(`"Beta"`), json.RawMessage(`null`)},
				ID: tableID,
			},
			want: ` WHERE ((((` + name + `) > ($4) OR (` + name + `) IS NULL) OR (((` + name + `) IS NOT DISTINCT FROM ($4)) AND ` +
				`(FALSE OR ((` + statusExpr(2) + `) IS NULL AND ` + id + ` > $1)))))`,
			nArgs: 7,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := s.compile(table, Query{Sorts: sorts}, 200, &c.cur)
			if err != nil {
				t.Fatal(err)
			}
			from := strings.Index(got.sql, " WHERE ")
			to := strings.Index(got.sql, " ORDER BY ")
			if from < 0 || to < 0 {
				t.Fatalf("the statement has no WHERE and ORDER BY clause:\n%s", got.sql)
			}
			if clause := got.sql[from:to]; clause != c.want {
				t.Errorf("WHERE clause\n got  %s\n want %s", clause, c.want)
			}
			if len(got.args) != c.nArgs {
				t.Errorf("args = %#v, want %d", got.args, c.nArgs)
			}
			// The first parameter is always the id the page continues after.
			if len(got.args) == 0 || got.args[0] != any(tableID) {
				t.Errorf("the first argument should be the cursor's id: %#v", got.args)
			}
		})
	}

	t.Run("a select cursor compares by option position, not option id", func(t *testing.T) {
		got, err := s.compile(table, Query{Sorts: sorts}, 200, &pageCursor{
			K:  []json.RawMessage{json.RawMessage(`"Beta"`), json.RawMessage(`"` + doneID + `"`)},
			ID: tableID,
		})
		if err != nil {
			t.Fatal(err)
		}
		// $1=id, $2="aaaaaaaaaa", $3=doneID, $4=int32(2) (position of doneID)
		if len(got.args) < 4 || got.args[3] != any(int32(2)) {
			t.Errorf("select cursor arg = %#v, want int32(2)", got.args)
		}
	})

	t.Run("a read-only timestamp cursor compiles", func(t *testing.T) {
		got, err := s.compile(table, Query{Sorts: []api.Sort{{FieldID: notesID, Direction: api.Descending}}}, 200, &pageCursor{
			K:  []json.RawMessage{json.RawMessage(`"2026-01-02T15:04:00Z"`)},
			ID: tableID,
		})
		if err != nil {
			t.Fatalf("cursor on createdTime failed: %v", err)
		}
		if !strings.Contains(got.sql, col("created_at")) {
			t.Errorf("sql does not mention created_at:\n%s", got.sql)
		}
	})

	t.Run("a cursor that does not match the sort is refused", func(t *testing.T) {
		_, err := s.compile(table, Query{Sorts: sorts[:1]}, 200, &pageCursor{
			K: []json.RawMessage{json.RawMessage(`"a"`), json.RawMessage(`"b"`)}, ID: tableID,
		})
		if err == nil {
			t.Fatal("a cursor with two values for one sort was accepted")
		}
	})
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestCompileRefusesWhatItShould(t *testing.T) {
	s, table := testService(t)
	notes := notesID
	missing := uuid.New()
	cases := []struct {
		name  string
		query Query
	}{
		{"sort by a field of another table", Query{Sorts: []api.Sort{{FieldID: missing}}}},
		{"sort by a field twice", Query{Sorts: []api.Sort{{FieldID: nameID}, {FieldID: nameID}}}},
		{"sort by a system timestamp is allowed, by nothing else weird", Query{Sorts: []api.Sort{{FieldID: nameID, Direction: "sideways"}}}},
		{"filter without a field", Query{Filter: &api.Filter{Operator: "eq", Value: 1}}},
		{"filter on a missing field", Query{Filter: &api.Filter{Operator: "eq", FieldID: &missing, Value: 1}}},
		{"filter with an operator the field lacks", Query{Filter: &api.Filter{Operator: "contains", FieldID: &priceID, Value: 1}}},
		{"empty group", Query{Filter: &api.Filter{Operator: "and"}}},
		{"group nested too deeply", Query{Filter: deepFilter(12)}},
		{"filter on a field that is only a timestamp", Query{Filter: &api.Filter{Operator: "contains", FieldID: &notes, Value: "x"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := s.compile(table, c.query, 200, nil); err == nil {
				t.Errorf("the query was accepted: %+v", c.query)
			}
		})
	}
}

func deepFilter(depth int) *api.Filter {
	f := &api.Filter{Operator: "eq", FieldID: &nameID, Value: "x"}
	for range depth {
		f = &api.Filter{Operator: "and", Args: []api.Filter{*f}}
	}
	return f
}

func TestCursorRoundTrip(t *testing.T) {
	in := pageCursor{
		K:  []json.RawMessage{json.RawMessage(`"Ada"`), json.RawMessage(`null`), json.RawMessage(`12.50`)},
		ID: tableID,
	}
	encoded := Cursor(in.K, in.ID)
	out, err := kpage.Decode[pageCursor](encoded)
	if err != nil {
		t.Fatal(err)
	}
	if out.ID != in.ID || len(out.K) != len(in.K) {
		t.Fatalf("round trip gave %+v, want %+v", out, in)
	}
	for i := range in.K {
		if string(out.K[i]) != string(in.K[i]) {
			t.Errorf("value %d = %s, want %s", i, out.K[i], in.K[i])
		}
	}
	for _, bad := range []string{"", "not base64", "AAAA", "eyJrIjpbXSwiaWQiOiJub3QtYS11aWQifQ"} {
		if _, err := kpage.Decode[pageCursor](bad); err == nil {
			t.Errorf("cursor %q was accepted", bad)
		}
	}
}

func TestPrepareRejectsWhatCannotBeSet(t *testing.T) {
	s, table := testService(t)
	created, _ := table.Field(notesID)
	cases := map[string]map[string]any{
		"not a field id":           {"nope": 1},
		"a field of another table": {uuid.NewString(): 1},
		"a read-only field":        {created.ID.String(): "2020-01-01T00:00:00Z"},
		"the wrong kind of value":  {priceID.String(): "cheap"},
	}
	for name, values := range cases {
		if _, _, _, err := s.prepare(table, values); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	got, _, _, err := s.prepare(table, map[string]any{
		nameID.String(): "  kept as typed  ", priceID.String(): 2.675, statusID.String(): doneID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got[priceID] != "2.68" {
		t.Errorf("a decimal is rounded exactly: %#v", got[priceID])
	}
	if got[statusID] == nil || *got[statusID].(*string) != doneID {
		t.Errorf("a select value is its option id: %#v", got[statusID])
	}
}
