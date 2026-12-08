package records

import (
	"encoding/json"
	kpage "github.com/Delogon/deskdb/internal/kernel/page"
	"github.com/google/uuid"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
)

var placeholderRef = regexp.MustCompile(`\$(\d+)`)

// FuzzCompileQuery feeds the filter, sort and cursor parsing whatever a client
// could send. Whatever the input is, compiling must not panic; a statement
// that compiles refers only to parameters it carries; and a value a client
// sent never becomes part of the statement text.
//
// `go test -fuzz FuzzCompileQuery ./internal/records` explores beyond the seeds.
func FuzzCompileQuery(f *testing.F) {
	nameField, priceField, statusField := nameID.String(), priceID.String(), statusID.String()
	f.Add(`{"operator":"eq","fieldId":"`+nameField+`","value":"a"}`, `[{"fieldId":"`+nameField+`","direction":"desc"}]`, `{"K":["\"a\""],"ID":"`+tableID.String()+`"}`, "x", "eq")
	f.Add(`{"operator":"and","args":[{"operator":"gt","fieldId":"`+priceField+`","value":1.5},{"operator":"or","args":[{"operator":"contains","fieldId":"`+nameField+`","value":"%_\\"}]}]}`, `[]`, ``, "' OR 1=1 --", "contains")
	f.Add(`{"operator":"eq","fieldId":"`+statusField+`","value":"aaaaaaaaaa"}`, `[{"fieldId":"`+statusField+`"},{"fieldId":"`+priceField+`","direction":"asc"}]`, `{"K":["null","12.50"],"ID":"`+tableID.String()+`"}`, "", "is_empty")
	f.Add(`{"operator":"or","args":[]}`, `[{"fieldId":"`+nameField+`","direction":"sideways"}]`, `{}`, "\x00", "")
	f.Add(`{"operator":"and","args":[{"operator":"and","args":[{"operator":"and","args":[]}]}]}`, `not json`, `not json`, `"`, "gte")

	f.Fuzz(func(t *testing.T, filterJSON, sortsJSON, cursorJSON, value, operator string) {
		s, table := testService(t)

		var q Query
		if filterJSON != "" {
			var filter api.Filter
			if err := kernel.Unmarshal([]byte(filterJSON), &filter); err == nil {
				q.Filter = &filter
			}
		}
		if sortsJSON != "" {
			var sorts []api.Sort
			if err := kernel.Unmarshal([]byte(sortsJSON), &sorts); err == nil {
				q.Sorts = sorts
			}
		}
		var cur *pageCursor
		if cursorJSON != "" {
			var c pageCursor
			if err := json.Unmarshal([]byte(cursorJSON), &c); err == nil {
				cur = &c
			}
		}
		_, _ = kpage.Decode[pageCursor](Cursor(nil, uuid.Nil) + value) // a cursor is untrusted text
		_, _ = kpage.Decode[pageCursor](value)
		_ = s.ValidateViewQuery(table, q.Sorts, q.Filter)
		VisibleFilter(table, q.Filter)
		VisibleSorts(table, q.Sorts)

		if c, err := s.compile(table, q, 50, cur); err == nil {
			assertParametersAreCarried(t, c.sql, len(c.args))
		}

		// A leaf made of the fuzzed operator and value, on every field. The
		// value carries a marker that no statement of ours contains.
		marked := "ZQ9" + value
		for _, field := range table.Fields {
			id := field.ID
			leaf := api.Filter{Operator: operator, FieldID: &id, Value: marked}
			c, err := s.compile(table, Query{Filter: &leaf}, 50, nil)
			if err != nil {
				continue
			}
			assertParametersAreCarried(t, c.sql, len(c.args))
			if strings.Contains(c.sql, "ZQ9") {
				t.Fatalf("a filter value is part of the statement text: %s", c.sql)
			}
		}
	})
}

// assertParametersAreCarried fails when the statement refers to a parameter
// that was not added, or does not use one that was.
func assertParametersAreCarried(t *testing.T, sql string, args int) {
	t.Helper()
	used := map[int]bool{}
	for _, m := range placeholderRef.FindAllStringSubmatch(sql, -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil || n < 1 || n > args {
			t.Fatalf("the statement refers to $%s but carries %d parameters: %s", m[1], args, sql)
		}
		used[n] = true
	}
	if len(used) != args {
		t.Fatalf("the statement uses %d of its %d parameters: %s", len(used), args, sql)
	}
}
