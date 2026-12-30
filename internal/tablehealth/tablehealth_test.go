package tablehealth

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestClassOf(t *testing.T) {
	for _, c := range []struct {
		rows, large int64
		want        SizeClass
	}{
		{0, 1_000_000, Small},
		{94_999, 1_000_000, Small},
		{95_000, 1_000_000, Medium},
		{949_999, 1_000_000, Medium},
		{950_000, 1_000_000, Large},
		{999_999, 1_000_000, Large},
		{1_000_000, 1_000_000, Large},
		{250_000, 250_000, Large},
		{23_749, 250_000, Small},
		{23_750, 250_000, Medium},
		{5, 1, Large},
	} {
		if got := ClassOf(c.rows, c.large); got != c.want {
			t.Errorf("ClassOf(%d, %d) = %v, want %v", c.rows, c.large, got, c.want)
		}
	}
}

// M7 review C12: a table near the line keeps its class while its estimate
// moves by a few per cent; it leaves a class below 90 % of its threshold.
func TestClassAfterHasHysteresis(t *testing.T) {
	for _, c := range []struct {
		prev  SizeClass
		rows  int64
		want  SizeClass
		about string
	}{
		{Medium, 940_000, Medium, "not yet large"},
		{Large, 940_000, Large, "stays large a little below the line"},
		{Large, 900_000, Large, "stays large at 90 %"},
		{Large, 899_999, Medium, "leaves below 90 %"},
		{Medium, 91_000, Medium, "stays medium"},
		{Small, 91_000, Small, "not yet medium"},
		{Medium, 89_999, Small, "leaves medium below 90 %"},
		{Large, 50_000, Small, "a table emptied at once"},
	} {
		if got := ClassAfter(c.prev, c.rows, 1_000_000); got != c.want {
			t.Errorf("%s: ClassAfter(%v, %d) = %v, want %v", c.about, c.prev, c.rows, got, c.want)
		}
	}
	s := &Service{classes: map[uuid.UUID]SizeClass{}}
	id := uuid.New()
	for _, step := range []struct {
		rows int64
		want SizeClass
	}{{940_000, Medium}, {960_000, Large}, {930_000, Large}, {955_000, Large}, {880_000, Medium}, {940_000, Medium}} {
		if got := s.classFor(id, step.rows, 1_000_000); got != step.want {
			t.Fatalf("at %d: %v, want %v", step.rows, got, step.want)
		}
	}
}

func TestRoundDiv(t *testing.T) {
	for _, c := range []struct {
		n, d float64
		want int64
	}{{2000, 10, 200}, {1, 3, 0}, {2, 3, 1}, {-2000, 10, -200}, {-2, 3, -1}, {5, 0, 0}} {
		if got := roundDiv(c.n, c.d); got != c.want {
			t.Errorf("roundDiv(%v, %v) = %d, want %d", c.n, c.d, got, c.want)
		}
	}
}

func TestSameFieldsIgnoresOrder(t *testing.T) {
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	if !sameFields(nil, nil) || !sameFields([]uuid.UUID{a, b}, []uuid.UUID{b, a}) {
		t.Error("the same fields in another order are the same")
	}
	if sameFields([]uuid.UUID{a}, []uuid.UUID{a, b}) || sameFields([]uuid.UUID{a, b}, []uuid.UUID{a, c}) {
		t.Error("different fields are not the same")
	}
}

func snap(rows int64, dead float64, class SizeClass) Snapshot {
	return Snapshot{Rows: rows, DeadRatio: dead, Class: class}
}

func TestBloatSource(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	recent, old := now.Add(-10*time.Minute), now.Add(-30*time.Hour)
	src := bloatSource{}
	for _, c := range []struct {
		name string
		s    Snapshot
		f    Facts
		want []Severity
	}{
		{"healthy", snap(10_000, 0.05, Small), Facts{DeadRows: 500, Now: now}, nil},
		{"few dead rows", snap(100, 0.5, Small), Facts{DeadRows: 100, Now: now}, nil},
		{"a fifth, never cleaned", snap(8000, 0.2, Small), Facts{DeadRows: 2000, Now: now}, []Severity{Advice}},
		{"half, cleaned long ago", snap(5000, 0.5, Small), Facts{DeadRows: 5000, LastAutovacuum: &old, Now: now}, []Severity{Attention}},
		{"half but autovacuum just ran", snap(5000, 0.5, Small), Facts{DeadRows: 5000, LastAutovacuum: &recent, Now: now}, nil},
	} {
		got := src.Check(c.s, c.f)
		if len(got) != len(c.want) || (len(got) == 1 && got[0].Severity != c.want[0]) {
			t.Errorf("%s: %+v, want severities %v", c.name, got, c.want)
		}
		for _, f := range got {
			if f.Kind != "table.bloat" || f.Action != nil || f.Evidence["deadRows"] == nil {
				t.Errorf("%s: finding %+v", c.name, f)
			}
		}
	}
}

func TestStaleStatisticsSource(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	fresh, old := now.Add(-time.Hour), now.Add(-10*24*time.Hour)
	src := staleStatisticsSource{}
	for _, c := range []struct {
		name string
		s    Snapshot
		f    Facts
		want string
	}{
		{"tiny table", snap(10, 0, Small), Facts{Now: now}, ""},
		{"never analysed", snap(5000, 0, Small), Facts{Now: now}, "never"},
		{"analysed, few changes", snap(50_000, 0, Small), Facts{LastAnalyze: &old, ModSinceAnalyze: 100, Now: now}, ""},
		{"most changed, old analyse", snap(50_000, 0, Small), Facts{LastAnalyze: &old, ModSinceAnalyze: 40_000, Now: now}, "changed"},
		{"most changed, fresh analyse", snap(50_000, 0, Small), Facts{LastAnalyze: &fresh, ModSinceAnalyze: 40_000, Now: now}, ""},
	} {
		got := src.Check(c.s, c.f)
		switch {
		case c.want == "" && len(got) != 0:
			t.Errorf("%s: %+v, want none", c.name, got)
		case c.want != "" && (len(got) != 1 || got[0].Evidence["reason"] != c.want || got[0].Severity != Advice):
			t.Errorf("%s: %+v, want reason %s", c.name, got, c.want)
		}
	}
}

func TestLargeSource(t *testing.T) {
	src := largeSource{}
	if got := src.Check(snap(10, 0, Medium), Facts{}); len(got) != 0 {
		t.Errorf("a medium table is reported large: %+v", got)
	}
	got := src.Check(snap(2_000_000, 0, Large), Facts{Large: 1_000_000})
	if len(got) != 1 || got[0].Kind != "table.large" || got[0].Severity != Info || got[0].Action != nil || got[0].Evidence["largeRows"] != int64(1_000_000) {
		t.Errorf("large table: %+v", got)
	}
}

func TestDiskGrowthSource(t *testing.T) {
	src := diskGrowthSource{}
	const gb = int64(1) << 30
	for _, c := range []struct {
		name string
		f    Facts
		want []Severity
		days int64
	}{
		{"no history", Facts{DiskRoomKnown: true, DiskRoom: gb, BytesPerDay: gb}, nil, 0},
		{"disk not watched", Facts{HasHistory: true, BytesPerDay: gb}, nil, 0},
		{"shrinking", Facts{HasHistory: true, DiskRoomKnown: true, DiskRoom: gb, BytesPerDay: -5}, nil, 0},
		{"negligible growth", Facts{HasHistory: true, DiskRoomKnown: true, DiskRoom: gb, BytesPerDay: 1000}, nil, 0},
		{"plenty of room", Facts{HasHistory: true, DiskRoomKnown: true, DiskRoom: 1000 * gb, BytesPerDay: gb}, nil, 0},
		{"within 90 days", Facts{HasHistory: true, DiskRoomKnown: true, DiskRoom: 50 * gb, BytesPerDay: gb, DaysOfHistory: 12}, []Severity{Advice}, 50},
		{"within 14 days", Facts{HasHistory: true, DiskRoomKnown: true, DiskRoom: 10 * gb, BytesPerDay: gb, DaysOfHistory: 30}, []Severity{Attention}, 10},
		{"no room at all", Facts{HasHistory: true, DiskRoomKnown: true, DiskRoom: -5, BytesPerDay: gb}, []Severity{Attention}, 0},
	} {
		got := src.Check(Snapshot{}, c.f)
		if len(got) != len(c.want) || (len(got) == 1 && (got[0].Severity != c.want[0] || got[0].Evidence["days"] != c.days)) {
			t.Errorf("%s: %+v, want %v in %d days", c.name, got, c.want, c.days)
		}
	}
}

// TestCatalogueQueriesReadNoValues: cell values can reach table health only
// through PostgreSQL's most-common-value and histogram columns, which hold
// them. No SQL of this package may name them.
func TestCatalogueQueriesReadNoValues(t *testing.T) {
	forbidden := regexp.MustCompile(`(?i)most_common|histogram|pg_statistic\b|pg_stats_ext|\bSELECT\s+\*`)
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no source files: %v", err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		// Comments may explain what is not read; code and SQL may not name it.
		var code []string
		for _, line := range strings.Split(string(b), "\n") {
			if i := strings.Index(line, "//"); i >= 0 && !strings.Contains(line[:i], "`") {
				line = line[:i]
			}
			code = append(code, line)
		}
		if m := forbidden.FindString(strings.Join(code, "\n")); m != "" {
			t.Errorf("%s names %q", f, m)
		}
	}
	// What the column query selects from pg_stats is exactly the four numbers.
	for _, col := range []string{"null_frac", "n_distinct", "avg_width", "correlation"} {
		if !strings.Contains(columnSQL, col) {
			t.Errorf("columnSQL does not read %s", col)
		}
	}
}

// M8-P20: the count follows what a request saw after the daily sample, keeps
// the sample's relationships beside it, and a later sample wins again.
func TestOpenSuggestionBriefs(t *testing.T) {
	noon := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	personal := findingBrief{Kind: "personal.candidate"}
	link := findingBrief{Kind: "links.reference_candidate"}
	kinds := func(list []findingBrief) string {
		var out []string
		for _, b := range list {
			out = append(out, b.Kind)
		}
		return strings.Join(out, " ")
	}
	stored := []findingBrief{personal, link}
	for _, c := range []struct {
		name string
		seen seenSuggestions
		want string
	}{
		{"nobody looked", seenSuggestions{}, "personal.candidate links.reference_candidate"},
		{"seen later", seenSuggestions{at: noon.Add(time.Hour)}, "links.reference_candidate"},
		{"cut short", seenSuggestions{at: noon.Add(time.Hour), partial: true}, "personal.candidate links.reference_candidate"},
		{"older than the sample", seenSuggestions{at: noon.Add(-time.Hour)}, "personal.candidate links.reference_candidate"},
	} {
		if got := kinds(openBriefs(slices.Clone(stored), noon, c.seen)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
