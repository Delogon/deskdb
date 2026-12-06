package embeddings

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

func TestPlainTextDropsMarkupAndCuts(t *testing.T) {
	plain := tables.Field{Type: fieldtypes.LongText}
	rich := tables.Field{Type: fieldtypes.LongText, Options: json.RawMessage(`{"richText":true}`)}
	cases := []struct {
		f    tables.Field
		in   string
		max  int
		want string
	}{
		{plain, "  two\n\nlines\t here ", 100, "two lines here"},
		{plain, "", 100, ""},
		{plain, "   ", 100, ""},
		{rich, "<p>Hello <b>world</b></p><p>again</p>", 100, "Hello world again"},
		{rich, "<p></p>", 100, ""},
		{plain, "abcdef", 3, "abc"},
		{plain, "ab cd", 3, "ab"},
		{plain, "äöü€", 2, "äö"},
		{plain, "a\x00b", 10, "ab"},
	}
	for _, c := range cases {
		if got := PlainText(c.f, c.in, c.max); got != c.want {
			t.Errorf("PlainText(%q, %d) = %q, want %q", c.in, c.max, got, c.want)
		}
	}
}

func TestVectorLiteral(t *testing.T) {
	if got := vectorLiteral([]float32{0.5, -1, 0.125}); got != "[0.5,-1,0.125]" {
		t.Fatalf("literal = %s", got)
	}
}

func TestQueryCacheKeepsRecentTexts(t *testing.T) {
	c := newQueryCache(2, time.Minute)
	now := time.Now()
	c.put(cacheKey("m", "a"), []float32{1}, now)
	c.put(cacheKey("m", "b"), []float32{2}, now)
	if _, ok := c.get(cacheKey("m", "a"), now); !ok {
		t.Fatal("a is gone")
	}
	c.put(cacheKey("m", "c"), []float32{3}, now) // b is the least recent
	if _, ok := c.get(cacheKey("m", "b"), now); ok {
		t.Fatal("b is still there")
	}
	if _, ok := c.get(cacheKey("other", "a"), now); ok {
		t.Fatal("another model shares the entry")
	}
	if _, ok := c.get(cacheKey("m", "a"), now.Add(2*time.Minute)); ok {
		t.Fatal("an old entry is still served")
	}
}

func TestSideTableNamesFitPostgres(t *testing.T) {
	long := strings.Repeat("x", 48)
	for _, physical := range []string{"tickets", long, "t_" + strings.ReplaceAll(uuid.NewString(), "-", "")} {
		tb := tables.Table{PhysicalName: physical}
		name := sideTableName(tb, 9999)
		// The advisor names the index <side>_<8 hex>, constraints add _pk.
		if len(name)+9 > 63 {
			t.Errorf("%s: side table %s (%d bytes) leaves no room for its index", physical, name, len(name))
		}
		if !strings.HasSuffix(name, "__emb_9999") {
			t.Errorf("side table %s", name)
		}
		prefix := physical + "__emb_"
		if len(physical) > 36 {
			prefix = physical[:27]
		}
		if !strings.HasPrefix(name, prefix) {
			t.Errorf("%s does not start with %s, which the advisor checks", name, prefix)
		}
	}
}

func TestPricesAreKnownForHostedModels(t *testing.T) {
	if p, ok := priceOf("openai/text-embedding-3-small"); !ok || p != 0.02 {
		t.Fatalf("price = %v, %v", p, ok)
	}
	if _, ok := priceOf("nomic-embed-text"); ok {
		t.Fatal("a local model has a price")
	}
}
