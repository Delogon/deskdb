package tlsguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The policy, checked over every non-test .go file of the module:
//
//   - tls.Config.InsecureSkipVerify is never set (to anything but false).
//   - tls.Config.MinVersion is never below TLS 1.2.
//   - tls.Config.CurvePreferences is never set without the hybrid group
//     X25519MLKEM768 first. (Leaving it unset is the rule: Go's defaults
//     already offer the hybrid groups first.)
//
// A line that must break a rule carries the marker
//
//	// tlspolicy:allow <reason>
//
// on the same line or the line above, with a reason. There are none today.
const marker = "tlspolicy:allow"

type violation struct {
	pos token.Position
	msg string
}

func TestTLSPolicy(t *testing.T) {
	root := moduleRoot(t)
	var found []violation
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "testdata", "dist", "web", "packages":
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		v, err := checkFile(path)
		if err != nil {
			return err
		}
		found = append(found, v...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(found, func(i, j int) bool { return found[i].pos.String() < found[j].pos.String() })
	for _, v := range found {
		t.Errorf("%s: %s (a justified exception needs a %q comment with a reason)", v.pos, v.msg, "// "+marker+" ...")
	}
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

func checkFile(path string) ([]violation, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return checkSource(path, src)
}

func checkSource(name string, src []byte) ([]violation, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	tlsName := ""
	for _, imp := range f.Imports {
		if imp.Path.Value == `"crypto/tls"` {
			tlsName = "tls"
			if imp.Name != nil {
				tlsName = imp.Name.Name
			}
		}
	}
	if tlsName == "" || tlsName == "_" {
		return nil, nil
	}
	allowed := map[int]bool{} // lines covered by a marker with a reason
	for _, cg := range f.Comments {
		for _, c := range cg.List {
			if i := strings.Index(c.Text, marker); i >= 0 && strings.TrimSpace(c.Text[i+len(marker):]) != "" {
				line := fset.Position(c.Pos()).Line
				allowed[line], allowed[line+1] = true, true
			}
		}
	}
	var out []violation
	report := func(n ast.Node, msg string) {
		p := fset.Position(n.Pos())
		if !allowed[p.Line] {
			out = append(out, violation{p, msg})
		}
	}
	isTLS := func(e ast.Expr, name string) bool {
		s, ok := e.(*ast.SelectorExpr)
		if !ok || s.Sel.Name != name {
			return false
		}
		id, ok := s.X.(*ast.Ident)
		return ok && id.Name == tlsName
	}
	check := func(field string, value ast.Expr, at ast.Node) {
		switch field {
		case "InsecureSkipVerify":
			if id, ok := value.(*ast.Ident); !ok || id.Name != "false" {
				report(at, "tls.Config.InsecureSkipVerify disables certificate verification")
			}
		case "MinVersion":
			if s, ok := value.(*ast.SelectorExpr); ok && isTLS(s, s.Sel.Name) {
				switch s.Sel.Name {
				case "VersionTLS12", "VersionTLS13":
					return
				}
			}
			report(at, "tls.Config.MinVersion must be tls.VersionTLS12 or tls.VersionTLS13")
		case "CurvePreferences":
			if lit, ok := value.(*ast.CompositeLit); ok && len(lit.Elts) > 0 && isTLS(lit.Elts[0], "X25519MLKEM768") {
				return
			}
			report(at, "tls.Config.CurvePreferences must start with tls.X25519MLKEM768 (or stay unset)")
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CompositeLit:
			if isTLS(n.Type, "Config") {
				for _, el := range n.Elts {
					if kv, ok := el.(*ast.KeyValueExpr); ok {
						if k, ok := kv.Key.(*ast.Ident); ok {
							check(k.Name, kv.Value, kv)
						}
					}
				}
			}
		case *ast.AssignStmt:
			// cfg.MinVersion = ... on any value; the field names are specific to tls.Config.
			for i, lhs := range n.Lhs {
				if s, ok := lhs.(*ast.SelectorExpr); ok && i < len(n.Rhs) && len(n.Lhs) == len(n.Rhs) {
					check(s.Sel.Name, n.Rhs[i], n)
				}
			}
		}
		return true
	})
	return out, nil
}

func TestCheckerCatchesViolations(t *testing.T) {
	cases := []struct {
		name, body string
		want       int
	}{
		{"clean", `c := &tls.Config{MinVersion: tls.VersionTLS12}; _ = c`, 0},
		{"unset curves, TLS 1.3", `c := &tls.Config{MinVersion: tls.VersionTLS13}; _ = c`, 0},
		{"hybrid first", `c := &tls.Config{CurvePreferences: []tls.CurveID{tls.X25519MLKEM768, tls.X25519}}; _ = c`, 0},
		{"curves without hybrid", `c := &tls.Config{CurvePreferences: []tls.CurveID{tls.X25519}}; _ = c`, 1},
		{"hybrid second", `c := &tls.Config{CurvePreferences: []tls.CurveID{tls.CurveP256, tls.X25519MLKEM768}}; _ = c`, 1},
		{"curves by assignment", `var c tls.Config; c.CurvePreferences = []tls.CurveID{tls.CurveP256}`, 1},
		{"min version 1.1", `c := &tls.Config{MinVersion: tls.VersionTLS11}; _ = c`, 1},
		{"min version 1.0 by assignment", `var c tls.Config; c.MinVersion = tls.VersionTLS10`, 1},
		{"min version from a variable", `v := uint16(0); c := &tls.Config{MinVersion: v}; _ = c`, 1},
		{"skip verify", `c := &tls.Config{InsecureSkipVerify: true}; _ = c`, 1},
		{"skip verify by assignment", `var c tls.Config; c.InsecureSkipVerify = true`, 1},
		{"skip verify false", `c := &tls.Config{InsecureSkipVerify: false}; _ = c`, 0},
		{"marker with reason", "// tlspolicy:allow test fixture\n\tc := &tls.Config{InsecureSkipVerify: true}; _ = c", 0},
		{"marker without reason", "// tlspolicy:allow\n\tc := &tls.Config{InsecureSkipVerify: true}; _ = c", 1},
		{"other type with the same field", `type o struct{ InsecureSkipVerify bool }; _ = o{InsecureSkipVerify: true}`, 0},
	}
	for _, c := range cases {
		src := "package x\nimport \"crypto/tls\"\nfunc f() {\n\t" + c.body + "\n}\n"
		if strings.Contains(c.name, "other type") {
			src = strings.Replace(src, "import \"crypto/tls\"", "import \"crypto/tls\"\nvar _ tls.Config", 1)
		}
		v, err := checkSource("x.go", []byte(src))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if len(v) != c.want {
			t.Errorf("%s: %d violations (%v), want %d", c.name, len(v), v, c.want)
		}
	}
}
