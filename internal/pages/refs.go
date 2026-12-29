package pages

import (
	"fmt"
	"reflect"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/toolschema"
)

// RefKind is what an id in a document names.
type RefKind string

// The kinds of reference, the values of the tag `ref`. RefVariable is the name
// of a page variable instead of an id.
const (
	RefTable      RefKind = "table"
	RefField      RefKind = "field"
	RefView       RefKind = "view"
	RefAutomation RefKind = "automation"
	RefPage       RefKind = "page"
	RefVariable   RefKind = "variable"
)

// Ref is one reference in a block's props. Set ID to change it.
type Ref struct {
	Kind RefKind
	ID   *uuid.UUID
	// TableID is the table a field belongs to.
	TableID uuid.UUID
	// Path is where it stands in the props, such as "fieldIds[1]".
	Path string
	// Variable is the name of a RefVariable.
	Variable string
}

// WalkRefs calls fn for every reference in props, a pointer to a struct:
//
//	TableID  uuid.UUID    `json:"tableId" ref:"table"`
//	FieldIDs []uuid.UUID  `json:"fieldIds" ref:"field" of:"tableId"`
//	Record   string       `json:"record" ref:"variable"`
//	Filter   *api.Filter  `json:"filter" of:"tableId"`
//	Sort     []api.Sort   `json:"sort" of:"tableId"`
//
// `of` names the property with the table, in the same struct or one around it.
// References are visited in the order of the struct, so changing table ids and
// field ids in one walk works: TableID is read before anything changes.
func WalkRefs(props any, fn func(Ref)) {
	walkStruct(reflect.ValueOf(props), "", nil, fn)
}

var (
	uuidType   = reflect.TypeOf(uuid.UUID{})
	filterType = reflect.TypeOf(api.Filter{})
	sortType   = reflect.TypeOf(api.Sort{})
)

func walkStruct(v reflect.Value, path string, scope map[string]uuid.UUID, fn func(Ref)) {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return
	}
	inner := make(map[string]uuid.UUID, len(scope)+2)
	for k, id := range scope {
		inner[k] = id
	}
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		name, _, ok := toolschema.JSONName(t.Field(i))
		if !ok {
			continue
		}
		f := v.Field(i)
		if f.Kind() == reflect.Pointer && !f.IsNil() {
			f = f.Elem()
		}
		if f.Type() == uuidType {
			inner[name] = f.Interface().(uuid.UUID)
		}
	}
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		name, _, ok := toolschema.JSONName(sf)
		if !ok {
			continue
		}
		p := name
		if path != "" {
			p = path + "." + name
		}
		walkValue(v.Field(i), p, RefKind(sf.Tag.Get("ref")), inner[sf.Tag.Get("of")], inner, fn)
	}
}

func walkValue(v reflect.Value, path string, kind RefKind, tableID uuid.UUID, scope map[string]uuid.UUID, fn func(Ref)) {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return
		}
		v = v.Elem()
	}
	switch {
	case v.Type() == filterType:
		walkFilter(v.Addr().Interface().(*api.Filter), path, tableID, fn)
	case v.Type() == sortType:
		s := v.Addr().Interface().(*api.Sort)
		fn(Ref{Kind: RefField, ID: &s.FieldID, TableID: tableID, Path: path + ".fieldId"})
	case v.Type() == uuidType:
		if kind != "" && v.Interface().(uuid.UUID) != uuid.Nil {
			fn(Ref{Kind: kind, ID: v.Addr().Interface().(*uuid.UUID), TableID: tableID, Path: path})
		}
	case v.Kind() == reflect.String:
		if kind == RefVariable && v.String() != "" {
			fn(Ref{Kind: RefVariable, Variable: v.String(), Path: path})
		}
	case v.Kind() == reflect.Slice:
		for i := 0; i < v.Len(); i++ {
			walkValue(v.Index(i), fmt.Sprintf("%s[%d]", path, i), kind, tableID, scope, fn)
		}
	case v.Kind() == reflect.Struct:
		walkStruct(v, path, scope, fn)
	}
}

func walkFilter(f *api.Filter, path string, tableID uuid.UUID, fn func(Ref)) {
	if f.FieldID != nil {
		fn(Ref{Kind: RefField, ID: f.FieldID, TableID: tableID, Path: path + ".fieldId"})
	}
	if name, ok := VarName(f.Value); ok {
		fn(Ref{Kind: RefVariable, Variable: name, Path: path + ".value"})
	}
	for i := range f.Args {
		walkFilter(&f.Args[i], fmt.Sprintf("%s.args[%d]", path, i), tableID, fn)
	}
}
