package detect

import (
	"strings"
)

// Hierarchy is a proposal to import a column as a link to the record of the
// same file it names: the parent.
type Hierarchy struct {
	// ParentColumn holds the references; KeyColumn holds what they refer to
	// (an id, a name). Column indexes.
	ParentColumn int `json:"parentColumn"`
	KeyColumn    int `json:"keyColumn"`
	Rows         int `json:"rows"`
	// WithParent is how many rows name a parent that exists, Roots how many
	// have none (an empty cell or their own key), Missing how many name a
	// parent that is not in the file, Ambiguous how many name a key that
	// several rows have.
	WithParent int `json:"withParent"`
	Roots      int `json:"roots"`
	Missing    int `json:"missing"`
	Ambiguous  int `json:"ambiguous"`
	// Depth is the longest chain of parents.
	Depth int `json:"depth"`
	// Loop is true when the references run in a circle; the option is then
	// refused. LoopRows are the 1-based data rows of the first loop found
	// (at most eight), the first repeated at the end.
	Loop     bool     `json:"loop"`
	LoopRows []int    `json:"loopRows,omitempty"`
	Reasons  []Reason `json:"reasons"`
}

const (
	hierarchyMinRows    = 3
	hierarchyMatchShare = 0.7 // of the references that must be found
	keyUniqueShare      = 0.98
	keyFilledShare      = 0.95
	maxLoopRows         = 8
)

// parentWords are words of a column name that say its values name a parent,
// a manager or a superior, in English and German.
var parentWords = map[string]bool{
	"parent": true, "manager": true, "supervisor": true, "boss": true, "superior": true, "reports": true,
	"übergeordnet": true, "uebergeordnet": true, "übergeordnete": true, "uebergeordnete": true, "übergeordneter": true,
	"vorgesetzter": true, "vorgesetzte": true, "vorgesetzt": true, "vorgesetzten": true, "eltern": true, "elternknoten": true,
	"oberkategorie": true, "oberabteilung": true, "chef": true, "führungskraft": true, "fuehrungskraft": true,
	"parentname": true, "elternelement": true,
}

// keyWords are words that make a column a likely target of references.
var keyWords = map[string]bool{
	"id": true, "key": true, "code": true, "name": true, "number": true, "nr": true, "no": true, "nummer": true,
	"email": true, "mail": true, "employee": true, "mitarbeiter": true, "personalnummer": true, "category": true,
	"kategorie": true, "department": true, "abteilung": true, "title": true, "titel": true, "bezeichnung": true,
}

func isParentName(name string) bool {
	for _, w := range splitWords(name) {
		if parentWords[w] {
			return true
		}
	}
	return false
}

// HierarchyOf looks for a column that refers to another column of the same
// table. A column counts when its name says parent, manager, superior or the
// like (a number column that happens to repeat the values of an id column is
// not a hierarchy: customer 17 is not the order that has id 17), when at
// least 80 % of what it names is found in a column whose values are
// practically unique, and when the references are not all the same. It
// returns the first such column, or nil. A circle in the references is
// reported on the proposal, which then must not be applied.
func HierarchyOf(rows int, cols []Column) *Hierarchy {
	if rows < hierarchyMinRows {
		return nil
	}
	for _, p := range cols {
		if p.At == nil || !isParentName(p.Name) || p.Kind == KindDateTime || p.Kind == KindOther {
			continue
		}
		filled := 0
		for r := range rows {
			if strings.TrimSpace(p.At(r)) != "" {
				filled++
			}
		}
		if filled < hierarchyMinRows {
			continue
		}
		var best *Hierarchy
		bestScore := -1.0
		for _, k := range cols {
			if k.Index == p.Index || k.At == nil || k.Kind == KindDateTime || k.Kind == KindOther {
				continue
			}
			h := tryHierarchy(rows, p, k)
			if h == nil {
				continue
			}
			score := float64(h.WithParent) / float64(max(filled, 1))
			for _, w := range splitWords(k.Name) {
				if keyWords[w] {
					score += 0.01
					break
				}
			}
			if score > bestScore+1e-9 {
				best, bestScore = h, score
			}
		}
		if best != nil {
			return best
		}
	}
	return nil
}

func tryHierarchy(rows int, p, k Column) *Hierarchy {
	keys := make(map[string]int, rows)
	keyFilled, dup := 0, 0
	for r := range rows {
		v := fold(k.At(r))
		if v == "" {
			continue
		}
		keyFilled++
		if _, ok := keys[v]; ok {
			dup++
			continue
		}
		keys[v] = r
	}
	if float64(keyFilled) < keyFilledShare*float64(rows) || float64(len(keys)) < keyUniqueShare*float64(keyFilled) {
		return nil
	}
	res := ResolveParents(rows, func(r int) string { return k.At(r) }, func(r int) string { return p.At(r) })
	refs := res.WithParent + res.Missing + res.Ambiguous
	if refs < hierarchyMinRows || float64(res.WithParent) < hierarchyMatchShare*float64(refs) {
		return nil
	}
	// All references the same record is a category column, not a tree.
	distinct := map[string]struct{}{}
	for r := range rows {
		if res.Parent[r] >= 0 {
			distinct[fold(p.At(r))] = struct{}{}
		}
	}
	if len(distinct) < 2 {
		return nil
	}
	h := &Hierarchy{
		ParentColumn: p.Index, KeyColumn: k.Index, Rows: rows,
		WithParent: res.WithParent, Roots: res.Roots, Missing: res.Missing, Ambiguous: res.Ambiguous, Depth: res.Depth,
	}
	if len(res.Loop) > 0 {
		h.Loop = true
		for _, r := range res.Loop {
			h.LoopRows = append(h.LoopRows, r+1)
		}
	}
	h.Reasons = []Reason{
		reason("hierarchy_matched", "withParent", h.WithParent, "rows", rows),
		reason("hierarchy_roots", "roots", h.Roots),
	}
	if h.Missing+h.Ambiguous > 0 {
		h.Reasons = append(h.Reasons, reason("hierarchy_missing", "missing", h.Missing, "ambiguous", h.Ambiguous))
	}
	if h.Depth > 0 {
		h.Reasons = append(h.Reasons, reason("hierarchy_depth", "depth", h.Depth))
	}
	if h.Loop {
		h.Reasons = append(h.Reasons, reason("hierarchy_loop", "rows", len(h.LoopRows)-1))
	}
	return h
}

// fold is how two cells are compared: trimmed and in lower case.
func fold(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// Resolution is what the parent column of a file names.
type Resolution struct {
	// Parent is, per row, the row of its parent or -1.
	Parent []int
	// WithParent, Roots, Missing and Ambiguous count rows. A root has an
	// empty cell or names itself. A missing row names a key no row has; an
	// ambiguous one a key several rows have (it then has no parent).
	WithParent, Roots, Missing, Ambiguous int
	// MissingRows and AmbiguousRows list them (0-based rows).
	MissingRows, AmbiguousRows []int
	// Depth is the longest chain of parents, 0 when there is a loop.
	Depth int
	// Loop is the first circle found, as 0-based rows with the first one
	// repeated at the end, at most maxLoopRows long.
	Loop []int
}

// ResolveParents matches the parent cell of each of n rows to the row whose
// key cell equals it (trimmed, case ignored). The import uses it with the rows
// it is about to write, so that what it reports is what it does.
func ResolveParents(n int, key, parent func(row int) string) Resolution {
	res := Resolution{Parent: make([]int, n)}
	first := make(map[string]int, n)
	many := map[string]bool{}
	for r := range n {
		if v := fold(key(r)); v != "" {
			if _, ok := first[v]; ok {
				many[v] = true
				continue
			}
			first[v] = r
		}
	}
	for r := range n {
		res.Parent[r] = -1
		v := fold(parent(r))
		switch {
		case v == "":
			res.Roots++
		case many[v]:
			res.Ambiguous++
			res.AmbiguousRows = append(res.AmbiguousRows, r)
		default:
			p, ok := first[v]
			switch {
			case !ok:
				res.Missing++
				res.MissingRows = append(res.MissingRows, r)
			case p == r:
				res.Roots++
			default:
				res.Parent[r] = p
				res.WithParent++
			}
		}
	}
	res.Depth, res.Loop = chains(res.Parent)
	return res
}

// chains finds the longest chain and the first circle of a parent array.
func chains(parent []int) (depth int, loop []int) {
	const (
		unseen = iota
		walking
		done
	)
	state := make([]uint8, len(parent))
	height := make([]int, len(parent)) // chain length above the row
	for start := range parent {
		if state[start] != unseen {
			continue
		}
		var path []int
		r := start
		for r >= 0 && state[r] == unseen {
			state[r] = walking
			path = append(path, r)
			r = parent[r]
		}
		if r >= 0 && state[r] == walking {
			// r is on the path: the circle runs from r back to r.
			i := 0
			for path[i] != r {
				i++
			}
			circle := append([]int(nil), path[i:]...)
			if len(circle) > maxLoopRows {
				circle = circle[:maxLoopRows]
			}
			return 0, append(circle, r)
		}
		base := 0
		if r >= 0 {
			base = height[r] + 1
		}
		for i := len(path) - 1; i >= 0; i-- {
			height[path[i]] = base
			base++
			state[path[i]] = done
			depth = max(depth, height[path[i]])
		}
	}
	return depth, nil
}
