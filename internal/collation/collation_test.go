package collation

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/testutil"
)

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"de": "de", "DE": "de", "de_de": "de-DE", "en-gb": "en-GB", "zh-hans-cn": "zh-Hans-CN", " und ": "und",
	} {
		got, err := Normalize(in)
		if err != nil || got != want {
			t.Errorf("Normalize(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "d", `de"; DROP TABLE x; --`, "de-", "de--DE", strings.Repeat("a", 40), "1234", "de-x-icu\x00"} {
		if got, err := Normalize(bad); err == nil {
			t.Errorf("Normalize(%q) = %q, want an error", bad, got)
		}
	}
}

func TestResolve(t *testing.T) {
	icu := Catalogue{Fallback: "C", ICU: map[string]bool{
		"und-x-icu": true, "de-x-icu": true, "de-AT-x-icu": true, "en-x-icu": true, "sv-x-icu": true,
	}}
	for tag, want := range map[string]struct {
		name  string
		exact bool
	}{
		"de":      {"de-x-icu", true},
		"de-AT":   {"de-AT-x-icu", true},
		"de-CH":   {"de-x-icu", false}, // no Swiss collation: German
		"en-GB":   {"en-x-icu", false},
		"und":     {"und-x-icu", true},
		"xx":      {"und-x-icu", false}, // unknown language: the root order
		"garbage": {"und-x-icu", false},
		"DE_at":   {"de-AT-x-icu", true},
	} {
		name, exact := icu.Resolve(tag)
		if name != want.name || exact != want.exact {
			t.Errorf("Resolve(%q) = %q, %v; want %q, %v", tag, name, exact, want.name, want.exact)
		}
	}
	// Without ICU everything sorts with the documented fallback.
	none := Catalogue{ICU: map[string]bool{}, Fallback: "pg_c_utf8"}
	if name, _ := none.Resolve("de"); name != "pg_c_utf8" {
		t.Errorf("no ICU: %q", name)
	}
	if none.HasICU() {
		t.Error("HasICU without any ICU collation")
	}
}

// goldenSamples exercise what differs between orders: umlauts, sharp s,
// case, accents and digits.
var (
	german = []string{"Zebra", "apfel", "Äpfel", "Apfel", "Ärger", "zahl", "Straße", "Strasse", "Strasz", "Österreich", "Oz", "ö", "o", "Zucker", "10", "9", "2", "a10", "a2"}
	french = []string{"résumé", "resume", "Résumé", "Resume", "Éclair", "eclair", "Ecole", "école", "zèbre", "Zèbre"}
)

// golden is the order each collation must give. The ICU orders follow the
// Unicode Collation Algorithm and CLDR: digits before letters, letters
// compared without regard to accents and case first, then accents, then case
// (lower case first, an ICU default). The German and English orders agree on
// these samples; Swedish puts Ä and Ö after Z. "C" and C.UTF-8 order by code
// point, so every capital precedes every small letter and "Ä" follows "z".
var golden = map[string]struct {
	in   []string
	want []string
}{
	"de-x-icu": {german, strings.Fields("10 2 9 a10 a2 apfel Apfel Äpfel Ärger o ö Österreich Oz Strasse Straße Strasz zahl Zebra Zucker")},
	"en-x-icu": {german, strings.Fields("10 2 9 a10 a2 apfel Apfel Äpfel Ärger o ö Österreich Oz Strasse Straße Strasz zahl Zebra Zucker")},
	"sv-x-icu": {german, strings.Fields("10 2 9 a10 a2 apfel Apfel o Oz Strasse Straße Strasz zahl Zebra Zucker Äpfel Ärger ö Österreich")},
	"fr-x-icu": {french, strings.Fields("eclair Éclair Ecole école resume Resume résumé Résumé zèbre Zèbre")},
	"C":        {german, strings.Fields("10 2 9 Apfel Oz Strasse Strasz Straße Zebra Zucker a10 a2 apfel o zahl Äpfel Ärger Österreich ö")},
}

// TestGoldenOrder sorts the samples in the database. It runs on whatever
// PostgreSQL the tests use: CI's, with ICU, and a developer's. A collation the
// server does not have is skipped, not failed, because the order of the
// ICU-less fallback is what the C row pins.
func TestGoldenOrder(t *testing.T) {
	ctx := context.Background()
	pool, err := db.Open(ctx, testutil.DatabaseURL(t), 2)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	cat, err := LoadCatalogue(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	for name, g := range golden {
		t.Run(name, func(t *testing.T) {
			if name != "C" && !cat.ICU[name] {
				t.Skipf("the server has no collation %s", name)
			}
			got := sorted(ctx, t, pool, g.in, name)
			if strings.Join(got, " ") != strings.Join(g.want, " ") {
				t.Errorf("order under %s:\n got %v\nwant %v", name, got, g.want)
			}
		})
	}
	t.Run("equality is untouched", func(t *testing.T) {
		// Deterministic collations: strings that differ in bytes differ.
		if !cat.HasICU() {
			t.Skip("no ICU")
		}
		var equal bool
		if err := pool.QueryRow(ctx, `SELECT 'Straße' COLLATE "und-x-icu" = 'Strasse' COLLATE "und-x-icu"
			OR 'a' COLLATE "und-x-icu" = 'A' COLLATE "und-x-icu"`).Scan(&equal); err != nil || equal {
			t.Errorf("an ICU collation made different strings equal: %v, %v", equal, err)
		}
	})
	t.Run("the catalogue always yields a collation that exists", func(t *testing.T) {
		for _, tag := range []string{"und", "de", "de-AT", "en-GB", "xx"} {
			name, _ := cat.Resolve(tag)
			var one int
			if err := pool.QueryRow(ctx, `SELECT 1 FROM pg_collation WHERE collname = $1 LIMIT 1`, name).Scan(&one); err != nil {
				t.Errorf("Resolve(%q) = %q, which pg_collation does not hold: %v", tag, name, err)
			}
		}
	})
}

func sorted(ctx context.Context, t *testing.T, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, in []string, name string) []string {
	t.Helper()
	// The name is a constant of this test; the statement quotes it all the same.
	rows, err := q.Query(ctx, `SELECT v FROM unnest($1::text[]) v ORDER BY v COLLATE `+pgx.Identifier{name}.Sanitize()+`, v COLLATE "C"`, in)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}
