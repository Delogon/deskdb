// Command openapicompat compares two OpenAPI documents and reports the
// changes that break existing API clients (docs/API.md, "Versioning").
//
//	go run ./scripts/openapicompat OLD.json NEW.json
//
// It exits 1 when it finds a breaking change. A change is breaking when it
//
//   - removes a path or an operation (method) or a documented response status;
//   - removes a property of a request or response object;
//   - removes an enum value;
//   - changes the type of a property, parameter or body;
//   - adds a required request input: a parameter, a request body, or a
//     required property of a request object.
//
// Anything else (new paths, new optional inputs, new response properties, new
// enum values) is additive and allowed. Only the standard library is used.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
)

func main() {
	allow := flag.Bool("allow-breaking", false, "report breaking changes as warnings and exit 0 (the explicit override)")
	flag.Parse()
	if flag.NArg() != 2 {
		fmt.Fprintln(os.Stderr, "usage: openapicompat [--allow-breaking] OLD.json NEW.json")
		os.Exit(2)
	}
	oldDoc, err := load(flag.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, "openapicompat:", err)
		os.Exit(2)
	}
	newDoc, err := load(flag.Arg(1))
	if err != nil {
		fmt.Fprintln(os.Stderr, "openapicompat:", err)
		os.Exit(2)
	}
	problems := Compare(oldDoc, newDoc)
	if len(problems) == 0 {
		fmt.Println("openapicompat: no breaking changes")
		return
	}
	for _, p := range problems {
		fmt.Println("breaking:", p)
	}
	if *allow {
		fmt.Printf("openapicompat: %d breaking change(s) allowed by the explicit override\n", len(problems))
		return
	}
	fmt.Printf("openapicompat: %d breaking change(s); see docs/API.md (Versioning) for how to deprecate instead, or label the pull request breaking-api-change\n", len(problems))
	os.Exit(1)
}

type obj = map[string]any

func load(path string) (obj, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc obj
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return doc, nil
}

// Compare returns the breaking changes from oldDoc to newDoc, sorted.
func Compare(oldDoc, newDoc obj) []string {
	c := &comparer{old: oldDoc, new: newDoc}
	oldPaths, newPaths := child(oldDoc, "paths"), child(newDoc, "paths")
	for _, path := range keys(oldPaths) {
		np, ok := newPaths[path].(obj)
		if !ok {
			c.report("path %s was removed", path)
			continue
		}
		op, _ := oldPaths[path].(obj)
		for _, method := range httpMethods {
			oo, had := op[method].(obj)
			if !had {
				continue
			}
			no, has := np[method].(obj)
			if !has {
				c.report("%s %s was removed", strings.ToUpper(method), path)
				continue
			}
			c.operation(strings.ToUpper(method)+" "+path, oo, no)
		}
	}
	sort.Strings(c.problems)
	return c.problems
}

var httpMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

type comparer struct {
	old, new obj
	problems []string
	seen     map[string]bool
}

func (c *comparer) report(format string, args ...any) {
	c.problems = append(c.problems, fmt.Sprintf(format, args...))
}

func (c *comparer) operation(name string, oo, no obj) {
	// Parameters, keyed by location and name.
	oldParams, newParams := params(c.old, oo), params(c.new, no)
	for key, op := range oldParams {
		np, ok := newParams[key]
		if !ok {
			continue // a parameter the server no longer reads is harmless
		}
		if req(np) && !req(op) {
			c.report("%s: parameter %s became required", name, key)
		}
		c.schema(name+" parameter "+key, schemaOf(op), schemaOf(np), requestSide)
	}
	for key, np := range newParams {
		if _, ok := oldParams[key]; !ok && req(np) {
			c.report("%s: new required parameter %s", name, key)
		}
	}

	// Request body.
	ob, nb := deref(c.old, child(oo, "requestBody")), deref(c.new, child(no, "requestBody"))
	if len(nb) > 0 {
		if req(nb) && !req(ob) {
			c.report("%s: the request body became required", name)
		}
		for ct, nm := range child(nb, "content") {
			om := child(ob, "content")[ct]
			if om == nil {
				continue
			}
			c.schema(name+" request", child(om.(obj), "schema"), child(nm.(obj), "schema"), requestSide)
		}
		for ct := range child(ob, "content") {
			if _, ok := child(nb, "content")[ct]; !ok {
				c.report("%s: the request content type %s is no longer accepted", name, ct)
			}
		}
	}

	// Responses.
	or, nr := child(oo, "responses"), child(no, "responses")
	for status, o := range or {
		n, ok := nr[status]
		if !ok {
			c.report("%s: response %s was removed", name, status)
			continue
		}
		ov, nv := deref(c.old, o.(obj)), deref(c.new, n.(obj))
		for ct, om := range child(ov, "content") {
			nm, ok := child(nv, "content")[ct]
			if !ok {
				c.report("%s: response %s no longer offers %s", name, status, ct)
				continue
			}
			c.schema(fmt.Sprintf("%s response %s", name, status), child(om.(obj), "schema"), child(nm.(obj), "schema"), responseSide)
		}
	}
}

type side int

const (
	requestSide side = iota
	responseSide
)

// schema compares two schemas. Required properties that are new are breaking
// only on the request side; removed properties are breaking on both.
func (c *comparer) schema(where string, o, n obj, s side) {
	if o == nil || n == nil {
		return
	}
	// Guard against recursive schemas.
	if o["$ref"] != nil && n["$ref"] != nil {
		if c.seen == nil {
			c.seen = map[string]bool{}
		}
		k := fmt.Sprintf("%v|%v|%v", o["$ref"], n["$ref"], s)
		if c.seen[k] {
			return
		}
		c.seen[k] = true
	}
	o, n = deref(c.old, o), deref(c.new, n)

	if ot, nt := typeOf(o), typeOf(n); ot != "" && nt != "" && ot != nt {
		c.report("%s: type changed from %s to %s", where, ot, nt)
		return
	}
	// Enum values.
	if oe, ne := list(o["enum"]), list(n["enum"]); len(oe) > 0 {
		have := map[string]bool{}
		for _, v := range ne {
			have[fmt.Sprint(v)] = true
		}
		if len(ne) > 0 {
			for _, v := range oe {
				if !have[fmt.Sprint(v)] {
					c.report("%s: enum value %v was removed", where, v)
				}
			}
		}
	}
	// Properties.
	op, np := child(o, "properties"), child(n, "properties")
	for _, name := range keys(op) {
		sub, ok := np[name].(obj)
		if !ok {
			c.report("%s: property %s was removed", where, name)
			continue
		}
		c.schema(where+"."+name, op[name].(obj), sub, s)
	}
	if s == requestSide {
		oreq := map[string]bool{}
		for _, v := range list(o["required"]) {
			oreq[fmt.Sprint(v)] = true
		}
		for _, v := range list(n["required"]) {
			if name := fmt.Sprint(v); !oreq[name] {
				c.report("%s: property %s became required", where, name)
			}
		}
	}
	// Array items.
	if oi, ni := child(o, "items"), child(n, "items"); len(oi) > 0 && len(ni) > 0 {
		c.schema(where+"[]", oi, ni, s)
	}
	// Combinators are compared pairwise by position.
	for _, k := range []string{"allOf", "oneOf", "anyOf"} {
		ol, nl := list(o[k]), list(n[k])
		for i := range min(len(ol), len(nl)) {
			a, _ := ol[i].(obj)
			b, _ := nl[i].(obj)
			c.schema(fmt.Sprintf("%s.%s[%d]", where, k, i), a, b, s)
		}
	}
}

// deref follows a local $ref ("#/components/...") in doc.
func deref(doc, v obj) obj {
	for range 16 {
		ref, ok := v["$ref"].(string)
		if !ok || !strings.HasPrefix(ref, "#/") {
			return v
		}
		cur := any(doc)
		for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
			part = strings.NewReplacer("~1", "/", "~0", "~").Replace(part)
			m, ok := cur.(obj)
			if !ok {
				return v
			}
			cur = m[part]
		}
		next, ok := cur.(obj)
		if !ok {
			return v
		}
		v = next
	}
	return v
}

func params(doc, op obj) map[string]obj {
	out := map[string]obj{}
	for _, p := range list(op["parameters"]) {
		pm, _ := p.(obj)
		pm = deref(doc, pm)
		out[fmt.Sprint(pm["in"])+" "+fmt.Sprint(pm["name"])] = pm
	}
	return out
}

func schemaOf(param obj) obj { return child(param, "schema") }

func req(m obj) bool { b, _ := m["required"].(bool); return b }

func typeOf(s obj) string {
	switch t := s["type"].(type) {
	case string:
		return t
	case []any:
		parts := make([]string, len(t))
		for i, v := range t {
			parts[i] = fmt.Sprint(v)
		}
		sort.Strings(parts)
		return strings.Join(parts, "|")
	}
	return ""
}

func child(m obj, key string) obj {
	if m == nil {
		return nil
	}
	c, _ := m[key].(obj)
	return c
}

func list(v any) []any { l, _ := v.([]any); return l }

func keys(m obj) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
