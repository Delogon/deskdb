package mcp

import (
	"context"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/formulas"
	"github.com/Delogon/deskdb/internal/tables"
)

type checkExpressionInput struct {
	Base    string      `json:"base,omitempty" desc:"Name or id of the base. May be left out when the table is given by id or its name is unique."`
	Table   string      `json:"table" desc:"Name or id of the table the expression is for."`
	Filter  *FilterNode `json:"filter,omitempty" desc:"A filter tree to check, as deskdb_query_records takes it."`
	Formula string      `json:"formula,omitempty" desc:"A formula to check, for example {Price} * {Quantity}. Write field names in braces."`
}

type problem struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
	// Path says where in a filter the problem is, as args[1].args[0].
	Path string `json:"path,omitempty"`
	// Line, Column and Offset say where in a formula the problem starts.
	Line   int `json:"line,omitempty"`
	Column int `json:"column,omitempty"`
	Offset int `json:"offset,omitempty"`
}

type checkAnswer struct {
	Valid bool   `json:"valid"`
	Kind  string `json:"kind"`
	// Normal is the expression in its normal form: a filter with field names
	// and option names, or a formula with every field in braces.
	Normal any `json:"normal,omitempty"`
	// InWords reads a valid filter as a sentence.
	InWords    string    `json:"inWords,omitempty"`
	ResultType string    `json:"resultType,omitempty"`
	Problems   []problem `json:"problems,omitempty"`
	// Note says what a valid formula cannot be used for.
	Note string `json:"note,omitempty"`
}

func checkExpressionTool() Tool {
	return NewTool(Spec{
		Name:  "deskdb_check_expression",
		Title: "Check a filter or formula",
		Description: "Checks a filter tree or a formula against a table without running it and without changing anything. " +
			"A valid filter comes back in normal form and in words; a valid formula comes back with its result type. An invalid " +
			"one comes back with what is wrong and where (the path in the filter, or line and column in the formula). " +
			"Use it before relying on a filter you are unsure of. Give either 'filter' or 'formula', not both.",
		Group: GroupRead,
		Hints: Hints{ReadOnly: true, Idempotent: true},
	}, checkExpression)
}

func checkExpression(ctx context.Context, env *Env, in checkExpressionInput) (Result, error) {
	if err := needTable(in.Table); err != nil {
		return Result{}, err
	}
	hasFormula := strings.TrimSpace(in.Formula) != ""
	if (in.Filter == nil) == !hasFormula {
		return Result{}, UserError("Give either 'filter' or 'formula', one of the two.")
	}
	_, table, err := env.findTableAnywhere(ctx, in.Base, in.Table)
	if err != nil {
		return Result{}, err
	}
	if hasFormula {
		return Object(checkFormula(table, in.Formula)), nil
	}
	return Object(env.checkFilter(table, in.Filter)), nil
}

func (e *Env) checkFilter(t tables.Table, n *FilterNode) checkAnswer {
	ans := checkAnswer{Kind: "filter"}
	f, err := toFilter(t, n, 0)
	if err == nil {
		err = e.Records.ValidateViewQuery(t, nil, f)
	}
	if err != nil {
		ans.Problems = []problem{{Message: err.Error(), Path: e.badPath(t, n, "")}}
		return ans
	}
	ans.Valid = true
	ans.Normal = normalFilter(t, *f)
	ans.InWords = filterInWords(t, f)
	return ans
}

// badPath finds the first condition that does not hold on its own and names
// where it is, so that an agent can fix that one.
func (e *Env) badPath(t tables.Table, n *FilterNode, path string) string {
	for i := range n.Args {
		sub := path + "args[" + strconv.Itoa(i) + "]"
		if p := e.badPath(t, &n.Args[i], sub); p != "" {
			return p
		}
	}
	if n.Operator == "and" || n.Operator == "or" {
		if len(n.Args) == 0 {
			return strings.TrimSuffix(path, ".")
		}
		return ""
	}
	one := *n
	one.Args = nil
	f, err := toFilter(t, &one, 0)
	if err == nil {
		err = e.Records.ValidateViewQuery(t, nil, f)
	}
	if err != nil {
		return strings.TrimSuffix(path, ".")
	}
	return ""
}

func checkFormula(t tables.Table, source string) checkAnswer {
	ans := checkAnswer{Kind: "formula"}
	refs := make([]fieldtypes.FieldRef, 0, len(t.Fields))
	for _, f := range t.Fields {
		refs = append(refs, fieldtypes.FieldRef{ID: f.ID, TableID: f.TableID, Name: f.Name, Type: f.Type, Options: f.Options, PhysicalName: f.PhysicalName})
	}
	self := fieldtypes.FieldRef{ID: uuid.New(), TableID: t.ID, Name: "(formula being checked)", Type: fieldtypes.Formula}
	c, err := fieldtypes.CompileFormula(source, self, refs, "")
	if err != nil {
		if diag, ok := err.(*formulas.Error); ok {
			for _, d := range diag.Diagnostics {
				ans.Problems = append(ans.Problems, problem{Code: d.Code, Message: d.Message, Hint: d.Hint,
					Line: d.Start.Line, Column: d.Start.Column, Offset: d.Start.Offset})
			}
			return ans
		}
		ans.Problems = []problem{{Message: err.Error()}}
		return ans
	}
	normal := source
	for i := len(c.References) - 1; i >= 0; i-- {
		ref := c.References[i]
		name := ""
		for _, f := range t.Fields {
			if f.ID == ref.ID {
				name = f.Name
			}
		}
		if name != "" {
			normal = normal[:ref.Start.Offset] + "{" + name + "}" + normal[ref.End.Offset:]
		}
	}
	ans.Valid = true
	ans.Normal = normal
	ans.ResultType = c.Type.String()
	for _, id := range c.FieldIDs {
		if f, ok := t.Field(id); ok && f.IsDerived() {
			ans.Note = "The field would be " + notQueryable + "."
			break
		}
	}
	return ans
}
