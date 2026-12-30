// Package toolschema derives a JSON Schema from a Go struct, for the arguments
// of the MCP tools and the properties of page blocks.
package toolschema

import (
	"encoding"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
)

// The JSON Schema (2020-12) is derived from the struct. Field tags:
//
//	json:"name,omitempty"  the property name; a property without omitempty
//	                       (and not a pointer) is required
//	desc:"text"            the description a model reads
//	enum:"a,b"             the allowed values of a string
//	min:"1" max:"200"      bounds of a number
//	default:"25"           the default, as documentation
//	ref:"field" of:"tableId"  what an id names (table, field, view, automation,
//	                       page) and the property holding a field's table.
//	                       Without ref: the table of a filter or an order, or
//	                       the field that a value is for
//
// A type that refers to itself (a filter tree) becomes a $defs entry.

type schemaBuilder struct {
	inStack   map[reflect.Type]bool
	needsDef  map[reflect.Type]bool
	defOrder  []reflect.Type
	typeNames map[reflect.Type]string
}

// Of returns the schema of a struct.
func Of(in any) map[string]any {
	b := &schemaBuilder{inStack: map[reflect.Type]bool{}, needsDef: map[reflect.Type]bool{}, typeNames: map[reflect.Type]string{}}
	t := reflect.TypeOf(in)
	if t == nil {
		return map[string]any{"type": "object", "additionalProperties": false}
	}
	root := b.schema(t, true)
	if len(b.needsDef) > 0 {
		defs := map[string]any{}
		for i := 0; i < len(b.defOrder); i++ { // a definition may add another
			dt := b.defOrder[i]
			// A definition is built with its own type already on the stack,
			// so its inner references stay references.
			b.inStack = map[reflect.Type]bool{dt: true}
			defs[b.name(dt)] = b.structSchema(dt)
		}
		root["$defs"] = defs
	}
	return root
}

// PropertyNames lists the property names of a struct, in declaration order.
func PropertyNames(in any) []string {
	t := reflect.TypeOf(in)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil
	}
	var out []string
	for i := 0; i < t.NumField(); i++ {
		if name, _, ok := JSONName(t.Field(i)); ok {
			out = append(out, name)
		}
	}
	return out
}

// JSONName is the JSON name of a struct field, whether it may be left out, and
// whether it is encoded at all.
func JSONName(f reflect.StructField) (name string, omitEmpty, ok bool) {
	if !f.IsExported() {
		return "", false, false
	}
	tag := f.Tag.Get("json")
	if tag == "-" {
		return "", false, false
	}
	name, opts, _ := strings.Cut(tag, ",")
	if name == "" {
		name = f.Name
	}
	return name, strings.Contains(opts, "omitempty") || strings.Contains(opts, "omitzero"), true
}

func (b *schemaBuilder) name(t reflect.Type) string {
	if n, ok := b.typeNames[t]; ok {
		return n
	}
	n := t.Name()
	if n == "" {
		n = "Type" + strconv.Itoa(len(b.typeNames)+1)
	}
	b.typeNames[t] = n
	return n
}

var (
	textMarshaler = reflect.TypeOf((*encoding.TextMarshaler)(nil)).Elem()
	rawMessage    = reflect.TypeOf(json.RawMessage(nil))
)

func (b *schemaBuilder) schema(t reflect.Type, root bool) map[string]any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == rawMessage {
		return map[string]any{}
	}
	if t.Implements(textMarshaler) || reflect.PointerTo(t).Implements(textMarshaler) {
		// uuid.UUID and times travel as strings.
		return map[string]any{"type": "string"}
	}
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Slice, reflect.Array:
		return map[string]any{"type": "array", "items": b.schema(t.Elem(), false)}
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": b.schema(t.Elem(), false)}
	case reflect.Struct:
		if !root && b.inStack[t] {
			b.markDef(t)
			return map[string]any{"$ref": "#/$defs/" + b.name(t)}
		}
		b.inStack[t] = true
		defer delete(b.inStack, t)
		return b.structSchema(t)
	default: // interface, anything else: any JSON value
		return map[string]any{}
	}
}

func (b *schemaBuilder) markDef(t reflect.Type) {
	if !b.needsDef[t] {
		b.needsDef[t] = true
		b.defOrder = append(b.defOrder, t)
	}
}

func (b *schemaBuilder) structSchema(t reflect.Type) map[string]any {
	props := map[string]any{}
	var required []string
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, omit, ok := JSONName(f)
		if !ok {
			continue
		}
		p := b.schema(f.Type, false)
		if _, isRef := p["$ref"]; !isRef {
			annotate(p, f)
		}
		props[name] = p
		if !omit && f.Type.Kind() != reflect.Pointer {
			required = append(required, name)
		}
	}
	out := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func annotate(p map[string]any, f reflect.StructField) {
	if d := f.Tag.Get("desc"); d != "" {
		p["description"] = d
	}
	if e := f.Tag.Get("enum"); e != "" {
		p["enum"] = strings.Split(e, ",")
	}
	if r := f.Tag.Get("ref"); r != "" {
		p["x-ref"] = r
	}
	if of := f.Tag.Get("of"); of != "" {
		p["x-of"] = of
	}
	num := func(tag string) (any, bool) {
		s := f.Tag.Get(tag)
		if s == "" {
			return nil, false
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return n, true
		}
		if x, err := strconv.ParseFloat(s, 64); err == nil {
			return x, true
		}
		return nil, false
	}
	if v, ok := num("min"); ok {
		p["minimum"] = v
	}
	if v, ok := num("max"); ok {
		p["maximum"] = v
	}
	if s := f.Tag.Get("default"); s != "" {
		if v, ok := num("default"); ok {
			p["default"] = v
		} else {
			p["default"] = s
		}
	}
}
