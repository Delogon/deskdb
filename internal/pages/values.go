package pages

import (
	"encoding/json"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
)

// Viewer is the person who looks at a page.
type Viewer struct {
	Actor auth.Actor
}

// DataServices is what blocks read with. The page data endpoint defines the
// methods.
type DataServices interface{}

// Values are the values of page variables by name, as JSON.
type Values map[string]json.RawMessage

// varRef is {"var": "name"} in the place of a value.
type varRef struct {
	Var string `json:"var"`
}

// VarName returns the variable that a filter value names, if it is one.
func VarName(value any) (string, bool) {
	switch v := value.(type) {
	case map[string]any:
		name, ok := v["var"].(string)
		return name, ok && len(v) == 1
	case varRef:
		return v.Var, true
	}
	return "", false
}

// ResolveFilter puts the values of variables into a filter. A condition whose
// variable is unset matches everything, and so do an "or" with such a
// condition and a group left without conditions. A nil result matches
// everything. The filter given is not changed.
func ResolveFilter(f *api.Filter, vars Values) *api.Filter {
	if f == nil {
		return nil
	}
	out := *f
	if name, ok := VarName(f.Value); ok {
		raw, set := vars[name]
		var v any
		if !set || json.Unmarshal(raw, &v) != nil || v == nil {
			return nil
		}
		out.Value = v
		return &out
	}
	if len(f.Args) == 0 {
		return &out
	}
	out.Args = make([]api.Filter, 0, len(f.Args))
	for i := range f.Args {
		arg := ResolveFilter(&f.Args[i], vars)
		switch {
		case arg != nil:
			out.Args = append(out.Args, *arg)
		case f.Operator == "or":
			return nil
		}
	}
	if len(out.Args) == 0 {
		return nil
	}
	return &out
}

// FilterVars lists the variables a filter uses.
func FilterVars(f *api.Filter) []string {
	if f == nil {
		return nil
	}
	var out []string
	if name, ok := VarName(f.Value); ok {
		out = append(out, name)
	}
	for i := range f.Args {
		out = append(out, FilterVars(&f.Args[i])...)
	}
	return out
}
