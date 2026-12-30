package evalagent

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
)

// otherChanges lists the keys of the lines that differ between two
// snapshots, leaving out the pages that the task may change.
func otherChanges(before, after string, allowed []PageCheck) []string {
	count := map[string]int{}
	for _, line := range strings.Split(before, "\n") {
		count[line]++
	}
	for _, line := range strings.Split(after, "\n") {
		count[line]--
	}
	var out []string
	for line, n := range count {
		key, _, _ := strings.Cut(line, "\t")
		may := slices.ContainsFunc(allowed, func(p PageCheck) bool { return key == PageKey(p.Base, p.Name) })
		if n != 0 && !may && !slices.Contains(out, key) {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}

// bindings are what the "$name" texts of a page check stand for.
type bindings map[string]string

// checkPage returns what a page does not satisfy.
func checkPage(want PageCheck, got PageState) []string {
	var fails []string
	if len(got.Problems) > 0 {
		fails = append(fails, "it does not validate: "+strings.Join(got.Problems, " "))
	}
	if got.Access != "base" {
		fails = append(fails, fmt.Sprintf("its access is %q, want base", got.Access))
	}
	binds := bindings{}
	for _, v := range want.Variables {
		if !slices.ContainsFunc(got.Variables, func(have map[string]any) bool {
			next, ok := match(v, have, binds)
			if ok {
				binds = next
			}
			return ok
		}) {
			fails = append(fails, fmt.Sprintf("no variable like %s among %s", jsonText(v), jsonText(got.Variables)))
		}
	}
	taken := make([]bool, len(got.Blocks))
	if !matchBlocks(want.Blocks, got.Blocks, taken, binds) {
		fails = append(fails, fmt.Sprintf("the blocks are not %s but %s", jsonText(want.Blocks), jsonText(got.Blocks)))
		return fails
	}
	for i, b := range got.Blocks {
		if kind, _ := b["type"].(string); !taken[i] && !slices.Contains(want.Allow, kind) {
			fails = append(fails, fmt.Sprintf("a block that was not asked for: %s", jsonText(b)))
		}
	}
	return fails
}

// matchBlocks gives every wanted block a block of its own, trying again when
// a choice leaves a later one without. taken marks the ones that are used.
func matchBlocks(want []BlockCheck, got []map[string]any, taken []bool, binds bindings) bool {
	if len(want) == 0 {
		return true
	}
	w := want[0]
	for i, b := range got {
		if taken[i] || b["type"] != w.Type {
			continue
		}
		next, ok := binds, true
		if w.Props != nil {
			next, ok = match(w.Props, b["props"], binds)
		}
		if !ok {
			continue
		}
		taken[i] = true
		if matchBlocks(want[1:], got, taken, next) {
			return true
		}
		taken[i] = false
	}
	return false
}

// match reports whether got has at least what want has, and returns the
// bindings with those that this match adds.
func match(want, got any, binds bindings) (bindings, bool) {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return binds, false
		}
		if op, ok := w["operator"]; ok && op != "and" && g["operator"] == "and" {
			args, _ := g["args"].([]any)
			for _, arg := range args {
				if next, ok := match(w, arg, binds); ok {
					return next, true
				}
			}
			return binds, false
		}
		for _, k := range slices.Sorted(maps.Keys(w)) {
			v, has := g[k]
			if !has {
				return binds, false
			}
			if binds, ok = match(w[k], v, binds); !ok {
				return binds, false
			}
		}
		return binds, true
	case []any:
		g, ok := got.([]any)
		if !ok {
			return binds, false
		}
		for _, item := range w {
			found := false
			for _, have := range g {
				if next, ok := match(item, have, binds); ok {
					binds, found = next, true
					break
				}
			}
			if !found {
				return binds, false
			}
		}
		return binds, true
	case string:
		g, ok := got.(string)
		if !ok {
			return binds, false
		}
		if !strings.HasPrefix(w, "$") {
			return binds, strings.EqualFold(w, g)
		}
		if bound, ok := binds[w]; ok {
			return binds, bound == g
		}
		next := maps.Clone(binds)
		next[w] = g
		return next, true
	}
	return binds, sameValue(got, want)
}

func jsonText(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(raw)
}
