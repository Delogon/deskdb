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
// On a property that is no reference but a value, such as the default of a
// variable, `of` names the property with its field, so that agents
// can write the options of a select field by name (names.go).
//
// References are visited in the order of the struct, so changing table ids and
// field ids in one walk works: TableID is read before anything changes.
func WalkRefs(props any, fn func(Ref)) {
	walkStruct(reflect.ValueOf(props), "", nil, walker{ref: fn})
}

// WalkFilters calls fn for every filter in props (a *api.Filter), with the
// table it is about, and puts what fn returns in its place. A nil filter
// matches everything.
func WalkFilters(props any, fn func(path string, tableID uuid.UUID, f *api.Filter) *api.Filter) {
	walkStruct(reflect.ValueOf(props), "", nil, walker{filter: fn})
}

// walkSorts calls fn for every order in props.
func walkSorts(props any, fn func(path string, tableID uuid.UUID, sorts []api.Sort)) {
	walkStruct(reflect.ValueOf(props), "", nil, walker{sorts: fn})
}

// walker is what a walk calls; the ones it leaves out are nil.
type walker struct {
	ref    func(Ref)
	filter func(path string, tableID uuid.UUID, f *api.Filter) *api.Filter
	sorts  func(path string, tableID uuid.UUID, sorts []api.Sort)
}

var (
	uuidType      = reflect.TypeOf(uuid.UUID{})
	filterType    = reflect.TypeOf(api.Filter{})
	filterPtrType = reflect.TypeOf((*api.Filter)(nil))
	sortType      = reflect.TypeOf(api.Sort{})
	sortsType     = reflect.TypeOf([]api.Sort(nil))
)

func walkStruct(v reflect.Value, path string, scope map[string]uuid.UUID, w walker) {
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
		walkValue(v.Field(i), p, RefKind(sf.Tag.Get("ref")), inner[sf.Tag.Get("of")], inner, w)
	}
}

func walkValue(v reflect.Value, path string, kind RefKind, tableID uuid.UUID, scope map[string]uuid.UUID, w walker) {
	if v.Type() == filterPtrType && w.filter != nil && !v.IsNil() {
		v.Set(reflect.ValueOf(w.filter(path, tableID, v.Interface().(*api.Filter))))
		return
	}
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return
		}
		v = v.Elem()
	}
	switch {
	case w.ref == nil && v.Kind() != reflect.Slice && v.Kind() != reflect.Struct:
	case w.ref == nil && (v.Type() == filterType || v.Type() == sortType):
	case w.sorts != nil && v.Type() == sortsType:
		if v.Len() > 0 {
			w.sorts(path, tableID, v.Interface().([]api.Sort))
		}
	case v.Type() == filterType:
		walkFilter(v.Addr().Interface().(*api.Filter), path, tableID, w)
	case v.Type() == sortType:
		s := v.Addr().Interface().(*api.Sort)
		w.ref(Ref{Kind: RefField, ID: &s.FieldID, TableID: tableID, Path: path + ".fieldId"})
	case v.Type() == uuidType:
		if kind != "" && v.Interface().(uuid.UUID) != uuid.Nil {
			w.ref(Ref{Kind: kind, ID: v.Addr().Interface().(*uuid.UUID), TableID: tableID, Path: path})
		}
	case v.Kind() == reflect.String:
		if kind == RefVariable && v.String() != "" {
			w.ref(Ref{Kind: RefVariable, Variable: v.String(), Path: path})
		}
	case v.Kind() == reflect.Slice:
		for i := 0; i < v.Len(); i++ {
			walkValue(v.Index(i), fmt.Sprintf("%s[%d]", path, i), kind, tableID, scope, w)
		}
	case v.Kind() == reflect.Struct:
		walkStruct(v, path, scope, w)
	}
}

func walkFilter(f *api.Filter, path string, tableID uuid.UUID, w walker) {
	if f.FieldID != nil {
		w.ref(Ref{Kind: RefField, ID: f.FieldID, TableID: tableID, Path: path + ".fieldId"})
	}
	if name, ok := VarName(f.Value); ok {
		w.ref(Ref{Kind: RefVariable, Variable: name, Path: path + ".value"})
	}
	for i := range f.Args {
		walkFilter(&f.Args[i], fmt.Sprintf("%s.args[%d]", path, i), tableID, w)
	}
}
