package nl

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/ai"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

type scripted struct {
	replies []string
	errs    []error
	asked   [][]ai.Message
}

func (s *scripted) Chat(_ context.Context, req ai.ChatRequest) (ai.ChatResponse, error) {
	i := len(s.asked)
	s.asked = append(s.asked, req.Messages)
	if i < len(s.errs) && s.errs[i] != nil {
		return ai.ChatResponse{}, s.errs[i]
	}
	return ai.ChatResponse{Content: s.replies[i]}, nil
}

func accept(want string) func(string) (string, string) {
	return func(raw string) (string, string) {
		if raw == want {
			return raw, ""
		}
		return "", "it must be " + want
	}
}

func TestConverseRepairsOnceAndThenGivesUp(t *testing.T) {
	ctx := context.Background()

	c := &scripted{replies: []string{"good"}}
	out, err := converse(ctx, c, ai.ChatRequest{}, accept("good"))
	if err != nil || !out.OK || out.Repaired || len(c.asked) != 1 {
		t.Fatalf("first try: %+v %v", out, err)
	}

	c = &scripted{replies: []string{"bad", "good"}}
	out, err = converse(ctx, c, ai.ChatRequest{Messages: []ai.Message{{Role: "user", Content: "q"}}}, accept("good"))
	if err != nil || !out.OK || !out.Repaired || len(c.asked) != 2 {
		t.Fatalf("repaired: %+v %v", out, err)
	}
	second := c.asked[1]
	if len(second) != 3 || second[1].Role != "assistant" || second[1].Content != "bad" ||
		!strings.Contains(second[2].Content, "it must be good") {
		t.Errorf("the repair request %+v", second)
	}
	if len(c.asked[0]) != 1 {
		t.Errorf("the first request was changed: %+v", c.asked[0])
	}

	c = &scripted{replies: []string{"bad", "worse", "good"}}
	out, err = converse(ctx, c, ai.ChatRequest{}, accept("good"))
	if err != nil || out.OK || out.Raw != "worse" || out.Problem != "it must be good" || len(c.asked) != 2 {
		t.Fatalf("given up: %+v %v after %d requests", out, err, len(c.asked))
	}
}

func TestConverseTreatsNonJSONAsRefusedAndStopsOnProviderErrors(t *testing.T) {
	ctx := context.Background()
	c := &scripted{replies: []string{"", "good"}, errs: []error{ai.ErrBadAnswer, nil}}
	out, err := converse(ctx, c, ai.ChatRequest{}, accept("good"))
	if err != nil || !out.OK || !out.Repaired {
		t.Fatalf("%+v %v", out, err)
	}
	if got := c.asked[1][len(c.asked[1])-1].Content; !strings.Contains(got, "not valid JSON") {
		t.Errorf("the model was told %q", got)
	}

	c = &scripted{errs: []error{ai.ErrBudget}}
	if _, err := converse(ctx, c, ai.ChatRequest{}, accept("good")); !errors.Is(err, ai.ErrBudget) || len(c.asked) != 1 {
		t.Errorf("%v after %d requests", err, len(c.asked))
	}
}

func filterFieldOf(name string, id fieldtypes.ID, options string, ops ...string) filterField {
	f := filterField{
		promptField: promptField{Name: name, Type: string(id), Operators: ops, field: tables.Field{ID: uuid.New(), Name: name, Type: id, Options: json.RawMessage(options)}},
		ops:         map[string]bool{},
	}
	for _, op := range ops {
		f.ops[op] = true
	}
	f.kind = kindOf(f.field)
	if f.kind == kindSelect {
		f.Options, f.options = selectOptions(f.field)
	}
	return f
}

func TestFilterPromptCarriesWhateverOperatorsTheRegistryOffers(t *testing.T) {
	// An operator a later milestone adds is listed and allowed without a change here.
	fs := []filterField{
		filterFieldOf("Title", fieldtypes.Text, `{}`, "eq", "startsWith"),
		filterFieldOf("Status", fieldtypes.SingleSelect, `{"options":[{"id":"abc12345","name":"Done"}]}`, "eq"),
	}
	msgs := filterPrompt("Tasks", fs, "2026-12-06 (Sunday)", "titles starting with A")
	system, user := msgs[0].Content, msgs[1].Content
	for _, want := range []string{"- startsWith: see the operator's name", "- eq: is equal to the value"} {
		if !strings.Contains(system, want) {
			t.Errorf("the instructions lack %q:\n%s", want, system)
		}
	}
	for _, want := range []string{`"operators":["eq","startsWith"]`, `"options":["Done"]`, "Today is 2026-12-06", "Request:\ntitles starting with A"} {
		if !strings.Contains(user, want) {
			t.Errorf("the user message lacks %q:\n%s", want, user)
		}
	}

	var schema struct {
		Properties struct {
			Filter struct {
				Properties struct {
					Conditions struct {
						Items struct {
							Properties struct {
								Field    struct{ Enum []string }
								Operator struct{ Enum []string }
							}
						}
					}
				}
			}
		}
	}
	if err := json.Unmarshal(filterSchema(fs), &schema); err != nil {
		t.Fatal(err)
	}
	props := schema.Properties.Filter.Properties.Conditions.Items.Properties
	if strings.Join(props.Field.Enum, ",") != "Title,Status" || strings.Join(props.Operator.Enum, ",") != "eq,startsWith" {
		t.Errorf("schema enums %v %v", props.Field.Enum, props.Operator.Enum)
	}
}

func TestBuildFilterRefusesWhatTheTableDoesNotHave(t *testing.T) {
	fs := []filterField{
		filterFieldOf("Status", fieldtypes.SingleSelect, `{"options":[{"id":"abc12345","name":"Done"}]}`, "eq", "neq"),
		filterFieldOf("Assignee", fieldtypes.Collaborator, `{}`, "isEmpty", "isNotEmpty"),
	}
	for name, tc := range map[string]struct{ raw, problem string }{
		"unknown field":   {`{"explanation":"","filter":{"match":"all","conditions":[{"field":"Salary","operator":"eq","value":1}],"groups":[]}}`, `no field "Salary"`},
		"wrong operator":  {`{"explanation":"","filter":{"match":"all","conditions":[{"field":"Status","operator":"gt","value":1}],"groups":[]}}`, `does not apply to the field "Status"`},
		"unknown option":  {`{"explanation":"","filter":{"match":"all","conditions":[{"field":"Status","operator":"eq","value":"Lost"}],"groups":[]}}`, `not an option of "Status"`},
		"missing value":   {`{"explanation":"","filter":{"match":"all","conditions":[{"field":"Status","operator":"eq","value":null}],"groups":[]}}`, "needs a value"},
		"person by value": {`{"explanation":"","filter":{"match":"all","conditions":[{"field":"Assignee","operator":"eq","value":"Ana"}],"groups":[]}}`, "does not apply"},
		"empty":           {`{"explanation":"","filter":{"match":"all","conditions":[],"groups":[]}}`, "no condition"},
		"bad match":       {`{"explanation":"","filter":{"match":"some","conditions":[],"groups":[]}}`, "match must be"},
		"deep groups":     {`{"explanation":"","filter":{"match":"all","conditions":[],"groups":[{"match":"any","conditions":[],"groups":[{"match":"all","conditions":[],"groups":[]}]}]}}`, "may not hold groups"},
	} {
		var raw rawFilter
		if err := decodeStrict(tc.raw, &raw); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, problem := buildFilter(raw, fs); !strings.Contains(problem, tc.problem) {
			t.Errorf("%s: problem %q, want %q", name, problem, tc.problem)
		}
	}
}
