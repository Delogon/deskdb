package blocks

import (
	"github.com/Delogon/deskdb/internal/pages"
)

// FilterProps are the properties of a filter: a control that sets a variable.
type FilterProps struct {
	Variable string `json:"variable" ref:"variable" desc:"The variable the control sets. Its type decides the control: select, person, dateRange, text, checkbox or record (a search for one record)."`
	Label    string `json:"label,omitempty" desc:"What the control is called, at most 100 characters. Leave out for the name of what it chooses."`
}

func init() {
	pages.Define(pages.Def[FilterProps]{
		Name:    "filter",
		Summary: "A control that sets a page variable: a choice, a person, a date range, a search text, a checkbox or one record.",
		Example: FilterProps{Variable: "status", Label: "Status"},
		Validate: func(c *pages.Check, p FilterProps) {
			length(c, "label", p.Label, 0, 100)
			if _, builtin := pages.BuiltinVariables[p.Variable]; builtin {
				c.Add("variable", pages.CodeInvalid, "a filter cannot set me, today or now. Declare a variable of the page.")
				return
			}
			switch v, ok := c.Variables[p.Variable]; {
			case !ok: // the reference reports it
			case v.Type == pages.VarNumber || v.Type == pages.VarDate:
				c.Add("variable", pages.CodeVarType, "a filter has no control for the %s variable %q. Use a select, person, dateRange, text, checkbox or record variable.", v.Type, p.Variable)
			}
		},
	})
}
