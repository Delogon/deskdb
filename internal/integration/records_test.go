package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
)

// condition is one filter condition on a field.
func condition(operator fieldtypes.Operator, field api.Field, value any) api.Filter {
	return api.Filter{Operator: string(operator), FieldID: &field.ID, Value: value}
}

// group is a filter group of conditions.
func group(operator string, args ...api.Filter) api.Filter {
	return api.Filter{Operator: operator, Args: args}
}

// matching names the records a filter lets through, in the table's order.
func matching(c *client, table api.Table, f api.Filter) []string {
	c.t.Helper()
	page := query(c, table.ID, api.RecordsQuery{
		Filter: &f, Sorts: []api.Sort{{FieldID: primary(c, table).ID}},
	})
	return names(c, table, page)
}

// paged reads everything a query lets through, page by page.
func paged(c *client, table api.Table, q api.RecordsQuery) (got []string, pages int) {
	c.t.Helper()
	for {
		page := query(c, table.ID, q)
		pages++
		got = append(got, names(c, table, page)...)
		if page.NextCursor == "" {
			return got, pages
		}
		q.Cursor = page.NextCursor
	}
}

func TestPagesAreCompleteAndInOrder(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	main := primary(admin, table)

	want := make([]string, 25)
	for i := range want {
		want[i] = fmt.Sprintf("Row %02d", i)
	}
	addRecords(admin, table, want...)

	backwards := slices.Clone(want)
	slices.Reverse(backwards)
	for _, tc := range []struct {
		direction string
		want      []string
	}{{api.Ascending, want}, {api.Descending, backwards}} {
		q := api.RecordsQuery{
			Sorts: []api.Sort{{FieldID: main.ID, Direction: tc.direction}}, Limit: 10, IncludeCount: true,
		}
		var got []string
		pages := 0
		for {
			page := query(admin, table.ID, q)
			pages++
			if page.Total == nil || *page.Total != 25 {
				t.Fatalf("page %d says the total is %v, want 25", pages, page.Total)
			}
			got = append(got, names(admin, table, page)...)
			if page.NextCursor == "" {
				break
			}
			q.Cursor = page.NextCursor
		}
		if pages != 3 {
			t.Errorf("%s: %d pages, want 3", tc.direction, pages)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: the pages hold %v, want %v", tc.direction, got, tc.want)
		}
	}

	// A cursor belongs to the sort it was made for.
	q := api.RecordsQuery{Sorts: []api.Sort{{FieldID: main.ID}}, Limit: 10}
	q.Cursor = query(admin, table.ID, q).NextCursor
	unsorted := api.RecordsQuery{Limit: 10, Cursor: q.Cursor}
	admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records/query", unsorted).
		refused(http.StatusUnprocessableEntity, "does not match the sort")
}

func TestPagingPutsEmptyValuesLastInBothDirections(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	main := primary(admin, table)
	score := addField(admin, table.ID, "Score", "number", nil)

	// Eight records, three of them without a score.
	scores := []any{5, nil, 3, nil, 9, 1, nil, 7}
	inputs := make([]api.RecordInput, len(scores))
	for i, value := range scores {
		inputs[i] = api.RecordInput{Values: map[string]any{main.ID.String(): fmt.Sprintf("r%d", i), score.ID.String(): value}}
	}
	addRecordsWith(admin, table.ID, inputs)

	// Whatever the direction, the scored records come in order and the
	// others after them, each record exactly once across the pages.
	for _, tc := range []struct {
		direction string
		want      []string
	}{
		{api.Ascending, []string{"r5", "r2", "r0", "r7", "r4", "r1", "r3", "r6"}},
		{api.Descending, []string{"r4", "r7", "r0", "r2", "r5", "r1", "r3", "r6"}},
	} {
		q := api.RecordsQuery{Sorts: []api.Sort{{FieldID: score.ID, Direction: tc.direction}}, Limit: 3}
		got, pages := paged(admin, table, q)
		if pages != 3 {
			t.Errorf("%s: %d pages, want 3", tc.direction, pages)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: the pages hold %v, want %v", tc.direction, got, tc.want)
		}
	}
}

// seedFilterTable fills a table with a field of every filterable type and
// three records: two with values, one with none.
func seedFilterTable(admin *client) (api.Table, map[string]api.Field, map[string]string) {
	admin.t.Helper()
	ws := admin.session().Workspaces[0]
	base := createBase(admin, ws.ID, "Filters")
	table := createTable(admin, base.ID, "Things")
	status := fieldNamed(admin, table, "Status")
	ids := optionIDs(status)

	f := map[string]api.Field{"status": status, "notes": fieldNamed(admin, table, "Notes")}
	f["owner"] = addField(admin, table.ID, "Owner", "text", nil)
	f["score"] = addField(admin, table.ID, "Score", "number", nil)
	f["done"] = addField(admin, table.ID, "Done", "checkbox", nil)
	f["tags"] = addField(admin, table.ID, "Tags", "multiSelect", status.Options)
	f["due"] = addField(admin, table.ID, "Due", "date", nil)
	f["at"] = addField(admin, table.ID, "At", "dateTime", nil)
	f["email"] = addField(admin, table.ID, "Email", "email", nil)
	f["link"] = addField(admin, table.ID, "Link", "url", nil)
	f["main"] = primary(admin, table)
	f["started"] = fieldNamed(admin, table, "Created")
	f["changed"] = fieldNamed(admin, table, "Last modified")

	key := func(name string) string { return f[name].ID.String() }
	main := primary(admin, table).ID.String()
	addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{
			main: "one", key("owner"): "Ada Lovelace", key("score"): 10, key("done"): true,
			key("status"): ids["To do"], key("tags"): []string{ids["To do"], ids["In progress"]},
			key("due"): "2026-01-15", key("at"): "2026-01-15T09:00:00Z",
			key("email"): "ada@example.org", key("link"): "https://ada.example", key("notes"): "50% done_now",
		}},
		{Values: map[string]any{
			main: "two", key("owner"): "Grace Hopper", key("score"): 20, key("done"): false,
			key("status"): ids["In progress"], key("tags"): []string{ids["In progress"]},
			key("due"): "2026-06-30", key("at"): "2026-06-30T18:30:00Z",
			key("email"): "grace@example.org", key("link"): "https://grace.example",
		}},
		{Values: map[string]any{main: "three"}},
	})
	return table, f, ids
}

func TestFiltersOfEveryFieldType(t *testing.T) {
	s := start(t)
	admin, _ := s.admin()
	table, f, ids := seedFilterTable(admin)
	owner, score, done, status, tags := f["owner"], f["score"], f["done"], f["status"], f["tags"]
	due, at, email, notes, link := f["due"], f["at"], f["email"], f["notes"], f["link"]
	nothing := []string{}

	for _, tc := range []struct {
		name   string
		filter api.Filter
		want   []string
	}{
		// Text.
		{"text contains, whatever the case", condition(fieldtypes.OpContains, owner, "LACE"), []string{"one"}},
		{"text contains, wildcards in the text are literal", condition(fieldtypes.OpContains, notes, "%"), []string{"one"}},
		{"text contains, an underscore in the text is literal", condition(fieldtypes.OpContains, notes, "_now"), []string{"one"}},
		{"text contains, a text no record has", condition(fieldtypes.OpContains, owner, "zz"), nothing},
		{"text does not contain, empty values match", condition(fieldtypes.OpNotContains, owner, "Ada"), []string{"two", "three"}},
		{"text equals", condition(fieldtypes.OpEq, owner, "Grace Hopper"), []string{"two"}},
		{"text differs, empty values match", condition(fieldtypes.OpNeq, owner, "Ada Lovelace"), []string{"two", "three"}},
		{"text is empty", condition(fieldtypes.OpIsEmpty, owner, nil), []string{"three"}},
		{"text is not empty", condition(fieldtypes.OpIsNotEmpty, owner, nil), []string{"one", "two"}},
		// Numbers.
		{"number is greater", condition(fieldtypes.OpGt, score, 10), []string{"two"}},
		{"number is at least", condition(fieldtypes.OpGte, score, 10), []string{"one", "two"}},
		{"number is less", condition(fieldtypes.OpLt, score, 20), []string{"one"}},
		{"number is at most", condition(fieldtypes.OpLte, score, 20), []string{"one", "two"}},
		{"number equals", condition(fieldtypes.OpEq, score, 10), []string{"one"}},
		{"number differs, empty values match", condition(fieldtypes.OpNeq, score, 10), []string{"two", "three"}},
		{"number equals empty means is empty", condition(fieldtypes.OpEq, score, nil), []string{"three"}},
		{"number is empty", condition(fieldtypes.OpIsEmpty, score, nil), []string{"three"}},
		{"number is not empty", condition(fieldtypes.OpIsNotEmpty, score, nil), []string{"one", "two"}},
		// Checkboxes: an empty one is off.
		{"checkbox is on", condition(fieldtypes.OpEq, done, true), []string{"one"}},
		{"checkbox is off", condition(fieldtypes.OpEq, done, false), []string{"two", "three"}},
		{"checkbox is not on", condition(fieldtypes.OpNeq, done, true), []string{"two", "three"}},
		{"checkbox is empty means off", condition(fieldtypes.OpIsEmpty, done, nil), []string{"two", "three"}},
		{"checkbox is not empty means on", condition(fieldtypes.OpIsNotEmpty, done, nil), []string{"one"}},
		// A single choice holds an option's id.
		{"choice equals", condition(fieldtypes.OpEq, status, ids["To do"]), []string{"one"}},
		{"choice differs, empty values match", condition(fieldtypes.OpNeq, status, ids["To do"]), []string{"two", "three"}},
		{"choice is empty", condition(fieldtypes.OpIsEmpty, status, nil), []string{"three"}},
		{"choice is not empty", condition(fieldtypes.OpIsNotEmpty, status, nil), []string{"one", "two"}},
		// Several choices.
		{"choices contain", condition(fieldtypes.OpContains, tags, ids["To do"]), []string{"one"}},
		{"choices contain, in both", condition(fieldtypes.OpContains, tags, ids["In progress"]), []string{"one", "two"}},
		{"choices do not contain, empty values match", condition(fieldtypes.OpNotContains, tags, ids["In progress"]), []string{"three"}},
		{"choices are empty", condition(fieldtypes.OpIsEmpty, tags, nil), []string{"three"}},
		{"choices are not empty", condition(fieldtypes.OpIsNotEmpty, tags, nil), []string{"one", "two"}},
		// Dates and times.
		{"date equals", condition(fieldtypes.OpEq, due, "2026-01-15"), []string{"one"}},
		{"date is before", condition(fieldtypes.OpLt, due, "2026-02-01"), []string{"one"}},
		{"date is not before", condition(fieldtypes.OpGte, due, "2026-02-01"), []string{"two"}},
		{"date is empty", condition(fieldtypes.OpIsEmpty, due, nil), []string{"three"}},
		{"time is before", condition(fieldtypes.OpLt, at, "2026-06-30T18:30:00Z"), []string{"one"}},
		{"time is at", condition(fieldtypes.OpGte, at, "2026-06-30T18:30:00Z"), []string{"two"}},
		{"time is not empty", condition(fieldtypes.OpIsNotEmpty, at, nil), []string{"one", "two"}},
		// Email and web address are text.
		{"email contains", condition(fieldtypes.OpContains, email, "GRACE"), []string{"two"}},
		{"link contains", condition(fieldtypes.OpContains, link, "ada"), []string{"one"}},
		{"link is empty", condition(fieldtypes.OpIsEmpty, link, nil), []string{"three"}},
		// Groups.
		{"all of", group("and", condition(fieldtypes.OpContains, owner, "a"), condition(fieldtypes.OpGt, score, 15)), []string{"two"}},
		{"any of", group("or", condition(fieldtypes.OpEq, owner, "Grace Hopper"), condition(fieldtypes.OpEq, score, 10)), []string{"one", "two"}},
		{"nested", group("or",
			group("and", condition(fieldtypes.OpGte, score, 10), condition(fieldtypes.OpLt, score, 15)),
			condition(fieldtypes.OpEq, status, ids["In progress"])), []string{"one", "two"}},
		{"a group of one", group("and", condition(fieldtypes.OpIsEmpty, owner, nil)), []string{"three"}},
	} {
		// Which records match matters; their order is the sort's business.
		got := matching(admin, table, tc.filter)
		slices.Sort(got)
		slices.Sort(tc.want)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestFiltersThatCannotBeMadeAreRefused(t *testing.T) {
	s := start(t)
	admin, _ := s.admin()
	table, f, ids := seedFilterTable(admin)
	owner, score, status, tags, due := f["owner"], f["score"], f["status"], f["tags"], f["due"]
	unknown := api.Field{ID: uuid.New()}

	tooDeep := condition(fieldtypes.OpContains, owner, "x")
	for range 9 {
		tooDeep = group("and", tooDeep)
	}
	queryURL := apiPrefix + "/tables/" + table.ID.String() + "/records/query"
	for _, tc := range []struct {
		name  string
		q     api.RecordsQuery
		about string
	}{
		{"a field the table does not have", api.RecordsQuery{Filter: &api.Filter{Operator: "eq", FieldID: &unknown.ID}}, "does not have"},
		{"an operator the type does not offer", api.RecordsQuery{Filter: ptr(condition(fieldtypes.OpGt, owner, "x"))}, "does not apply"},
		{"an operator nobody offers", api.RecordsQuery{Filter: ptr(condition("sounds", owner, "x"))}, "Unknown filter operator"},
		{"a group without conditions", api.RecordsQuery{Filter: ptr(group("and"))}, "at least one condition"},
		{"a group of an unknown kind", api.RecordsQuery{Filter: ptr(group("xor", condition(fieldtypes.OpEq, owner, "x")))}, "needs a field"},
		{"a condition without a field", api.RecordsQuery{Filter: &api.Filter{Operator: "eq", Value: "x"}}, "needs a field"},
		{"nesting too deep", api.RecordsQuery{Filter: ptr(tooDeep)}, "nested too deeply"},
		{"a number compared with nothing", api.RecordsQuery{Filter: ptr(condition(fieldtypes.OpGt, score, nil))}, "needs a number"},
		{"a number compared with text", api.RecordsQuery{Filter: ptr(condition(fieldtypes.OpGt, score, "ten"))}, "must be a number"},
		{"a date compared with nothing", api.RecordsQuery{Filter: ptr(condition(fieldtypes.OpGt, due, nil))}, "needs a date"},
		{"a date that is not one", api.RecordsQuery{Filter: ptr(condition(fieldtypes.OpGt, due, "soon"))}, "must be a date"},
		{"text looked for in a number", api.RecordsQuery{Filter: ptr(condition(fieldtypes.OpContains, score, "x"))}, "does not apply"},
		{"a choice the field does not offer", api.RecordsQuery{Filter: ptr(condition(fieldtypes.OpEq, status, "nope"))}, "field's options"},
		{"a list asked of a single choice", api.RecordsQuery{Filter: ptr(condition(fieldtypes.OpContains, status, ids["To do"]))}, "does not apply"},
		{"text looked for that is not text", api.RecordsQuery{Filter: ptr(condition(fieldtypes.OpContains, owner, 5))}, "needs text"},
		{"sorted by a field the table does not have", api.RecordsQuery{Sorts: []api.Sort{{FieldID: unknown.ID}}}, "does not have"},
		{"sorted by a field that cannot be", api.RecordsQuery{Sorts: []api.Sort{{FieldID: tags.ID}}}, "cannot be sorted by"},
		{"sorted in a direction that does not exist", api.RecordsQuery{Sorts: []api.Sort{{FieldID: score.ID, Direction: "up"}}}, `"asc" or "desc"`},
		{"sorted by a field twice", api.RecordsQuery{Sorts: []api.Sort{{FieldID: score.ID}, {FieldID: score.ID, Direction: "desc"}}}, "twice"},
		{"a page larger than allowed", api.RecordsQuery{Limit: 501}, "between 1 and 500"},
		{"a cursor that is not one", api.RecordsQuery{Cursor: "not-a-cursor"}, "cursor is not valid"},
	} {
		admin.send(http.MethodPost, queryURL, tc.q).refused(http.StatusUnprocessableEntity, tc.about)
	}
}

func ptr[T any](v T) *T { return &v }

func TestValuesThatDoNotFitAFieldAreRefused(t *testing.T) {
	s := start(t)
	admin, _ := s.admin()
	table, f, ids := seedFilterTable(admin)
	main := primary(admin, table).ID.String()

	for _, tc := range []struct {
		name, field string
		value       any
		about       string
	}{
		{"text in a number field", "score", "ten", "Enter a number"},
		{"a fraction in a whole-number field", "score", 1.5, "whole number"},
		{"a number that is not one", "score", true, "Enter a number"},
		{"anything but true or false in a checkbox", "done", "yes", "Tick or clear the checkbox"},
		{"a choice the field does not offer", "status", "nope", "field's options"},
		{"a list where one choice is unknown", "tags", []string{ids["To do"], "nope"}, "field's own options"},
		{"a single choice in a list field", "tags", ids["To do"], "any of the field's options"},
		{"a date in the wrong form", "due", "15.01.2026", "YYYY-MM-DD"},
		{"a date that does not exist", "due", "2026-02-30", "YYYY-MM-DD"},
		{"an address that is not one", "email", "nope", "email address"},
		{"a link without http", "link", "ftp://x.example", "web address"},
		{"text that is too long", "owner", strings.Repeat("x", 20001), "longer than"},
		{"a number for text", "owner", 5, "Enter text"},
	} {
		body := api.RecordsCreate{Records: []api.RecordInput{{
			Values: map[string]any{main: tc.name, f[tc.field].ID.String(): tc.value},
		}}}
		admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records", body).
			refused(http.StatusUnprocessableEntity, tc.about)
	}
	for _, tc := range []struct {
		name  string
		value map[string]any
		about string
	}{
		{"a field the table does not have", map[string]any{main: "x", uuid.NewString(): 1}, "does not have"},
		{"a key that is not a field id", map[string]any{main: "x", "owner": "Ada"}, "not a field id"},
		{"a field that is filled in automatically", map[string]any{main: "x", f["started"].ID.String(): "2026-01-01"}, "automatically"},
	} {
		admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records",
			api.RecordsCreate{Records: []api.RecordInput{{Values: tc.value}}}).
			refused(http.StatusUnprocessableEntity, tc.about)
	}

	// A request with one bad record stores none of them.
	body := api.RecordsCreate{Records: []api.RecordInput{
		{Values: map[string]any{main: "good"}},
		{Values: map[string]any{main: "bad", f["score"].ID.String(): "ten"}},
	}}
	admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records", body).
		refused(http.StatusUnprocessableEntity, "Enter a number")
	if got := len(query(admin, table.ID, api.RecordsQuery{}).Records); got != 3 {
		t.Fatalf("the table holds %d records, want the 3 it started with", got)
	}
}

func TestEmptyValuesAreEmptyHoweverTheyAreSent(t *testing.T) {
	s := start(t)
	admin, _ := s.admin()
	table, f, ids := seedFilterTable(admin)
	main := primary(admin, table).ID.String()
	key := func(name string) string { return f[name].ID.String() }

	stored := addRecordsWith(admin, table.ID, []api.RecordInput{{
		Values: map[string]any{
			main: "empty", key("owner"): "", key("done"): nil, key("tags"): []string{}, key("score"): nil,
		},
	}})
	values := stored[0].Values
	// An empty text, list or number is no value at all. An empty checkbox is off.
	for _, name := range []string{"owner", "tags", "score"} {
		if value, present := values[key(name)]; present {
			t.Errorf("the empty %s came back as %v", name, value)
		}
	}
	if values[key("done")] != false {
		t.Errorf("an untouched checkbox is %v, want false", values[key("done")])
	}

	// Clearing a value empties it as well.
	one := query(admin, table.ID, api.RecordsQuery{Filter: ptr(condition(fieldtypes.OpEq, f["owner"], "Ada Lovelace"))}).Records[0]
	cleared := updateRecords(admin, table.ID, api.RecordPatch{
		ID: one.ID, Values: map[string]any{key("owner"): nil, key("tags"): nil, key("done"): false},
	})[0]
	for _, name := range []string{"owner", "tags"} {
		if value, present := cleared.Values[key(name)]; present {
			t.Errorf("the cleared %s came back as %v", name, value)
		}
	}
	if cleared.Values[key("status")] != ids["To do"] {
		t.Errorf("clearing other values touched the choice: %v", cleared.Values[key("status")])
	}

	// A record that is not there cannot be changed.
	admin.send(http.MethodPatch, apiPrefix+"/tables/"+table.ID.String()+"/records",
		api.RecordsUpdate{Records: []api.RecordPatch{{ID: uuid.New(), Values: map[string]any{key("owner"): "x"}}}}).
		refused(http.StatusNotFound, "record not found")
}

func TestNumbersKeepEveryDigit(t *testing.T) {
	s := start(t)
	admin, _ := s.admin()
	table, _, _ := seedFilterTable(admin)
	main := primary(admin, table).ID.String()
	exact := addField(admin, table.ID, "Exact", "number", map[string]any{"format": "decimal", "precision": 10})
	whole := addField(admin, table.ID, "Whole", "number", nil)

	// A number beyond what a double can tell from its neighbour, and a
	// decimal with more digits than one could hold.
	const big = `9007199254740993`
	const precise = `12345678901234567890.1234567891`
	r := admin.ok(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records", api.RecordsCreate{
		Records: []api.RecordInput{
			{Values: map[string]any{main: "precise", exact.ID.String(): json.RawMessage(precise), whole.ID.String(): json.RawMessage(big)}},
			{Values: map[string]any{main: "neighbour", whole.ID.String(): json.RawMessage(`9007199254740992`)}},
		},
	}, nil)
	for _, digits := range []string{big, precise} {
		if !strings.Contains(string(r.body), digits) {
			t.Errorf("the answer does not hold %s: %s", digits, r.body)
		}
	}

	// They read back the same, and a filter tells them apart.
	for _, tc := range []struct {
		field  api.Field
		digits string
		want   string
	}{{whole, big, "precise"}, {exact, precise, "precise"}, {whole, `9007199254740992`, "neighbour"}} {
		got := matching(admin, table, condition(fieldtypes.OpEq, tc.field, json.RawMessage(tc.digits)))
		if !slices.Equal(got, []string{tc.want}) {
			t.Errorf("%s equals: got %v, want %v", tc.digits, got, tc.want)
		}
	}
	// And so does PostgreSQL.
	schema, physical := s.physical(table.ID)
	var held string
	if err := s.pool.QueryRow(context.Background(),
		`SELECT `+s.colOf(table.ID, "Exact")+`::text FROM `+pgx.Identifier{schema, physical}.Sanitize()+` WHERE `+s.colOf(table.ID, "Name")+` = 'precise'`).Scan(&held); err != nil {
		t.Fatal(err)
	}
	if held != precise {
		t.Fatalf("PostgreSQL holds %s", held)
	}
}

func TestSomeFieldsAreFilledInByTheServer(t *testing.T) {
	s := start(t)
	admin, _ := s.admin()
	table, f, _ := seedFilterTable(admin)
	main := primary(admin, table).ID.String()
	row := addField(admin, table.ID, "Row", "autoNumber", nil)
	started, changed := f["started"], f["changed"]
	key := func(field api.Field) string { return field.ID.String() }

	// An auto-number counts the records that were already there, 1, 2, 3,
	// and carries on from there. PostgreSQL hands the numbers out itself.
	stored := query(admin, table.ID, api.RecordsQuery{}).Records
	numbers := make([]float64, 0, len(stored))
	for _, record := range stored {
		number, ok := record.Values[key(row)].(float64)
		if !ok {
			t.Fatalf("the record has the number %v", record.Values[key(row)])
		}
		numbers = append(numbers, number)
	}
	slices.Sort(numbers)
	if !slices.Equal(numbers, []float64{1, 2, 3}) {
		t.Fatalf("the records are numbered %v, want 1, 2 and 3", numbers)
	}
	// The times are the record's own, written in UTC.
	for _, record := range stored {
		createdAt := parseTime(t, record.Values[key(started)])
		updatedAt := parseTime(t, record.Values[key(changed)])
		if !createdAt.Equal(record.CreatedAt) || !updatedAt.Equal(record.UpdatedAt) {
			t.Errorf("the times in the values are %v and %v, want %v and %v",
				createdAt, updatedAt, record.CreatedAt, record.UpdatedAt)
		}
	}

	// A new record gets the next number, and nothing can set it by hand.
	added := addRecords(admin, table, "four")[0]
	if got := added.Values[key(row)]; got != float64(4) {
		t.Errorf("the fourth record has the number %v", got)
	}
	admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records",
		api.RecordsCreate{Records: []api.RecordInput{{Values: map[string]any{main: "five", key(row): 99}}}}).
		refused(http.StatusUnprocessableEntity, "automatically")

	// An edit moves the last-modified time and leaves the creation time.
	one := stored[0]
	edited := updateRecords(admin, table.ID, api.RecordPatch{
		ID: one.ID, Values: map[string]any{main: "one, edited"},
	})[0]
	if !edited.CreatedAt.Equal(one.CreatedAt) || !edited.UpdatedAt.After(one.UpdatedAt) {
		t.Fatalf("the times went from %v/%v to %v/%v", one.CreatedAt, one.UpdatedAt, edited.CreatedAt, edited.UpdatedAt)
	}
	if got := parseTime(t, edited.Values[key(changed)]); !got.Equal(edited.UpdatedAt) {
		t.Errorf("the record was changed at %v, but its field says %v", edited.UpdatedAt, got)
	}
	if got := parseTime(t, edited.Values[key(started)]); !got.Equal(one.CreatedAt) {
		t.Errorf("the creation time moved to %v", got)
	}
}

// parseTime reads a time as the server writes it: RFC 3339, in UTC.
func parseTime(t *testing.T, v any) time.Time {
	t.Helper()
	text, ok := v.(string)
	if !ok {
		t.Fatalf("%v is not a time", v)
	}
	parsed, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		t.Fatalf("%q is not a time in RFC 3339: %v", text, err)
	}
	if !strings.HasSuffix(text, "Z") {
		t.Errorf("the time %q is not written in UTC", text)
	}
	return parsed
}

func TestRecordsInOneRequestMaySetDifferentFields(t *testing.T) {
	s := start(t)
	admin, _ := s.admin()
	table, f, ids := seedFilterTable(admin)
	main := primary(admin, table).ID.String()
	key := func(name string) string { return f[name].ID.String() }

	// Some records set a checkbox and a list, one sets neither, and one
	// empties the list on purpose. None of them may end with a NULL where the
	// column has a default instead.
	stored := addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{main: "set", key("done"): true, key("tags"): []string{ids["To do"]}}},
		{Values: map[string]any{main: "unset"}},
		{Values: map[string]any{main: "emptied", key("tags"): nil}},
	})
	byName := map[string]api.Record{}
	for _, record := range stored {
		byName[record.Values[main].(string)] = record
	}
	if byName["set"].Values[key("done")] != true || len(stringList(byName["set"].Values[key("tags")])) != 1 {
		t.Errorf(`"set" came back as %v`, byName["set"].Values)
	}
	for _, name := range []string{"unset", "emptied"} {
		if byName[name].Values[key("done")] != false {
			t.Errorf(`"the untouched checkbox of %s" is %v, want false`, name, byName[name].Values[key("done")])
		}
		if value, present := byName[name].Values[key("tags")]; present {
			t.Errorf(`"the list of %s" came back as %v, want empty`, name, value)
		}
	}
	// PostgreSQL holds the defaults, not NULL.
	schema, physical := s.physical(table.ID)
	rows, err := s.pool.Query(context.Background(),
		`SELECT `+s.colOf(table.ID, "Done")+`, `+s.colOf(table.ID, "Tags")+` FROM `+pgx.Identifier{schema, physical}.Sanitize()+` WHERE `+s.colOf(table.ID, "Name")+` = ANY($1)`, []string{"unset", "emptied"})
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var done bool
		var tags []string
		if err := rows.Scan(&done, &tags); err != nil {
			t.Fatal(err)
		}
		seen++
		if done || len(tags) != 0 {
			t.Errorf("PostgreSQL holds %v and %v", done, tags)
		}
	}
	if seen != 2 {
		t.Fatalf("%d rows read, want 2", seen)
	}

	// Emptying a list on purpose stores an empty list as well.
	cleared := updateRecords(admin, table.ID, api.RecordPatch{
		ID: byName["set"].ID, Values: map[string]any{key("tags"): nil},
	})[0]
	if value, present := cleared.Values[key("tags")]; present {
		t.Errorf("the emptied list came back as %v", value)
	}
}

func TestPagingWorksOnSelectAndReadOnlyFields(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	main := primary(admin, table)
	status := fieldNamed(admin, table, "Status")
	created := fieldNamed(admin, table, "Created")
	num := addField(admin, table.ID, "Number", "autoNumber", nil)
	price := addField(admin, table.ID, "Price", "number", map[string]any{"format": "decimal", "precision": 2})
	ids := optionIDs(status)

	addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{main.ID.String(): "a", status.ID.String(): ids["Done"]}},
		{Values: map[string]any{main.ID.String(): "b", status.ID.String(): ids["To do"]}},
		{Values: map[string]any{main.ID.String(): "c"}},
		{Values: map[string]any{main.ID.String(): "d", status.ID.String(): ids["In progress"]}},
		{Values: map[string]any{main.ID.String(): "e", status.ID.String(): ids["To do"]}},
	})

	// Single-select sorts by option order ("To do", "In progress", "Done"), empty last.
	got, pages := paged(admin, table, api.RecordsQuery{
		Sorts: []api.Sort{{FieldID: status.ID, Direction: api.Ascending}}, Limit: 2,
	})
	if pages != 3 || !slices.Equal(got, []string{"b", "e", "d", "a", "c"}) {
		t.Errorf("singleSelect asc = %v (%d pages), want [b e d a c] (3 pages)", got, pages)
	}

	got, pages = paged(admin, table, api.RecordsQuery{
		Sorts: []api.Sort{{FieldID: status.ID, Direction: api.Descending}}, Limit: 2,
	})
	if pages != 3 || !slices.Equal(got, []string{"a", "d", "b", "e", "c"}) {
		t.Errorf("singleSelect desc = %v (%d pages), want [a d b e c] (3 pages)", got, pages)
	}

	// Auto-number sorts cleanly across pages.
	got, pages = paged(admin, table, api.RecordsQuery{
		Sorts: []api.Sort{{FieldID: num.ID, Direction: api.Descending}}, Limit: 2,
	})
	if pages != 3 || !slices.Equal(got, []string{"e", "d", "c", "b", "a"}) {
		t.Errorf("autoNumber desc = %v (%d pages), want [e d c b a] (3 pages)", got, pages)
	}

	// Created time sorts cleanly across pages.
	got, pages = paged(admin, table, api.RecordsQuery{
		Sorts: []api.Sort{{FieldID: created.ID, Direction: api.Ascending}}, Limit: 2,
	})
	if pages != 3 || len(got) != 5 {
		t.Errorf("createdTime asc = %v (%d pages), want 5 records across 3 pages", got, pages)
	}

	// Non-numeric filter on a decimal field returns 422, not 500.
	badFilter := condition(fieldtypes.OpGt, price, "not-a-number")
	admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records/query",
		api.RecordsQuery{Filter: &badFilter}).refused(http.StatusUnprocessableEntity, "number")
}

func TestM1FieldTypesRoundTripFilterSort(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()

	// Workspace members endpoint returns the active workspace members.
	var members []api.WorkspaceMember
	admin.ok(http.MethodGet, apiPrefix+"/workspaces/"+ws.ID.String()+"/members", nil, &members)
	if len(members) != 1 || members[0].ID == uuid.Nil || members[0].Name == "" {
		t.Fatalf("members = %+v, want 1 admin member", members)
	}
	adminID := members[0].ID

	// Outsider cannot read workspace members.
	other := s.stranger("outsider@example.com", "Outsider")
	other.send(http.MethodGet, apiPrefix+"/workspaces/"+ws.ID.String()+"/members", nil).
		refused(http.StatusNotFound, "")

	base := createBase(admin, ws.ID, "CRM")
	table := createTable(admin, base.ID, "Leads")
	main := primary(admin, table)

	phone := addField(admin, table.ID, "Phone", "phone", nil)
	rating := addField(admin, table.ID, "Score", "rating", map[string]any{"max": 5, "icon": "star"})
	collab := addField(admin, table.ID, "Owner", "collaborator", nil)
	rich := addField(admin, table.ID, "Bio", "longText", map[string]any{"richText": true})
	createdBy := addField(admin, table.ID, "Author", "createdBy", nil)
	updatedBy := addField(admin, table.ID, "Editor", "lastModifiedBy", nil)

	// Invalid writes are refused cleanly.
	admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records", api.RecordsCreate{
		Records: []api.RecordInput{{Values: map[string]any{phone.ID.String(): "not-a-phone"}}},
	}).refused(http.StatusUnprocessableEntity, "phone")
	admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records", api.RecordsCreate{
		Records: []api.RecordInput{{Values: map[string]any{rating.ID.String(): 6}}},
	}).refused(http.StatusUnprocessableEntity, "rating")
	admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records", api.RecordsCreate{
		Records: []api.RecordInput{{Values: map[string]any{collab.ID.String(): uuid.New().String()}}},
	}).refused(http.StatusUnprocessableEntity, "member")
	admin.send(http.MethodPost, apiPrefix+"/tables/"+table.ID.String()+"/records", api.RecordsCreate{
		Records: []api.RecordInput{{Values: map[string]any{createdBy.ID.String(): adminID.String()}}},
	}).refused(http.StatusUnprocessableEntity, "automatically")

	// Valid writes succeed, sanitize rich HTML, and populate createdBy/lastModifiedBy.
	created := addRecordsWith(admin, table.ID, []api.RecordInput{
		{Values: map[string]any{
			main.ID.String():   "Alice",
			phone.ID.String():  "+49 30 123456",
			rating.ID.String(): 5,
			collab.ID.String(): adminID.String(),
			rich.ID.String():   `<script>alert(1)</script><p><strong>VIP</strong> lead</p>`,
		}},
		{Values: map[string]any{
			main.ID.String():   "Bob",
			phone.ID.String():  "+1 (555) 234-5678",
			rating.ID.String(): 2,
		}},
	})
	if len(created) != 2 {
		t.Fatalf("created %d records, want 2", len(created))
	}
	alice := created[0]
	if got := alice.Values[rich.ID.String()]; got != `<p><strong>VIP</strong> lead</p>` {
		t.Errorf("sanitized rich text = %#v", got)
	}
	if got := alice.Values[createdBy.ID.String()]; got != adminID.String() {
		t.Errorf("createdBy = %#v, want %s", got, adminID)
	}
	if got := alice.Values[updatedBy.ID.String()]; got != adminID.String() {
		t.Errorf("lastModifiedBy = %#v, want %s", got, adminID)
	}
	if got := alice.Values[collab.ID.String()]; got != adminID.String() {
		t.Errorf("collaborator = %#v, want %s", got, adminID)
	}

	// Filter & sort on rating, phone, collaborator, createdBy.
	gteFour := condition(fieldtypes.OpGte, rating, 4)
	page := query(admin, table.ID, api.RecordsQuery{
		Filter: &gteFour,
		Sorts:  []api.Sort{{FieldID: rating.ID, Direction: api.Descending}},
	})
	if len(page.Records) != 1 || page.Records[0].Values[main.ID.String()] != "Alice" {
		t.Fatalf("rating >= 4 returned %+v", page.Records)
	}

	byOwner := condition(fieldtypes.OpEq, collab, adminID.String())
	page = query(admin, table.ID, api.RecordsQuery{Filter: &byOwner})
	if len(page.Records) != 1 || page.Records[0].Values[main.ID.String()] != "Alice" {
		t.Fatalf("collaborator eq returned %+v", page.Records)
	}

	byAuthor := condition(fieldtypes.OpEq, createdBy, adminID.String())
	page = query(admin, table.ID, api.RecordsQuery{
		Filter: &byAuthor,
		Sorts:  []api.Sort{{FieldID: phone.ID, Direction: api.Ascending}},
	})
	if len(page.Records) != 2 {
		t.Fatalf("createdBy eq returned %d records, want 2", len(page.Records))
	}
}
