package formulas

import (
	"context"
	"strings"
	"testing"
)

// Text comparisons with <, <=, > and >= follow the collation the caller sets,
// and = does not (M5-S10, docs/formulas.md section "Text").
func TestTextCollationOption(t *testing.T) {
	plain, err := Compile(`{Name} < "ada"`, postgresResolver())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain.Expr, "COLLATE") {
		t.Errorf("no collation was asked for: %s", plain.Expr)
	}
	opts := Options{TextCollation: "de-x-icu"}
	for formula, collated := range map[string]bool{
		`{Name} < "ada"`:       true,
		`{Name} >= {Note}`:     true,
		`{Name} = "ada"`:       false,
		`{Name} != "ada"`:      false,
		`{Qty} < 3`:            false, // numbers are not text
		`{Due} < "2026-01-31"`: false,
	} {
		c, err := CompileWith(formula, postgresResolver(), opts)
		if err != nil {
			t.Fatalf("%s: %v", formula, err)
		}
		if got := strings.Contains(c.Expr, `COLLATE "de-x-icu"`); got != collated {
			t.Errorf("%s: collated = %v, want %v\n%s", formula, got, collated, c.Expr)
		}
	}
	// A hostile name stays inside its quotes.
	c, err := CompileWith(`{Name} < "x"`, postgresResolver(), Options{TextCollation: `a"b`})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.Expr, `COLLATE "a""b"`) {
		t.Errorf("name not quoted: %s", c.Expr)
	}
}

// TestTextCollationInPostgres shows the difference on a real server: in the
// database's byte order "Ada" sorts before "ada"; in an ICU order, lower case
// comes first.
func TestTextCollationInPostgres(t *testing.T) {
	pool := scratch(t)
	var has bool
	if err := pool.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM pg_collation WHERE collname = 'und-x-icu')`).Scan(&has); err != nil || !has {
		t.Skip("the server has no ICU collations")
	}
	for _, c := range []struct {
		name, formula, collation string
		want                     []string
	}{
		{"byte order", `{Name} < "ada"`, `C`, []string{"true", "null"}},
		{"ICU order", `{Name} < "ada"`, `und-x-icu`, []string{"false", "null"}},
		{"equality is the same", `{Name} = "ada"`, `und-x-icu`, []string{"false", "null"}},
		{"accents are secondary", `{Note} > "Grusse aus Koln"`, `und-x-icu`, []string{"true", "null"}},
		{"accents in byte order", `{Note} > "Grusse aus Koln"`, `C`, []string{"true", "null"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			compiled, err := CompileWith(c.formula, postgresResolver(), Options{TextCollation: c.collation})
			if err != nil {
				t.Fatal(err)
			}
			got := evaluateFormula(t, pool, compiled)
			if strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Errorf("%s under %s = %v, want %v", c.formula, c.collation, got, c.want)
			}
		})
	}
}
