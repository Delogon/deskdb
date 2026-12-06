package embeddings

import (
	"container/list"
	"crypto/sha256"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/net/html"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

// isRich reports whether a long-text field holds rich text (HTML).
func isRich(f tables.Field) bool {
	if f.Type != fieldtypes.LongText || len(f.Options) == 0 {
		return false
	}
	var o struct {
		RichText bool `json:"richText"`
	}
	_ = json.Unmarshal(f.Options, &o)
	return o.RichText
}

// PlainText is what is sent for a value: the text without markup, with runs
// of white space made one space, cut after max characters. Empty means the
// value gets no vector.
func PlainText(f tables.Field, value string, max int) string {
	if isRich(f) {
		value = htmlText(value)
	}
	var b strings.Builder
	space, n := false, 0
	for _, r := range value {
		if r == 0 {
			continue
		}
		if unicode.IsSpace(r) {
			space = b.Len() > 0
			continue
		}
		if space {
			if n >= max {
				break
			}
			b.WriteByte(' ')
			n++
			space = false
		}
		if n >= max {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimRight(b.String(), " ")
}

// htmlText is the text of an HTML fragment, with a space where a block ends.
func htmlText(s string) string {
	z := html.NewTokenizer(strings.NewReader(s))
	var b strings.Builder
	for {
		switch z.Next() {
		case html.ErrorToken:
			return b.String()
		case html.TextToken:
			b.Write(z.Text())
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			b.WriteByte(' ')
		}
	}
}

// contentHash is the hash of a sent text: an unchanged value is not sent again.
func contentHash(text string) []byte {
	sum := sha256.Sum256([]byte(text))
	return sum[:]
}

// vectorLiteral is pgvector's text form of a vector: [0.1,0.2,...].
func vectorLiteral(v []float32) string {
	b := make([]byte, 0, len(v)*10+2)
	b = append(b, '[')
	for i, x := range v {
		if i > 0 {
			b = append(b, ',')
		}
		b = strconv.AppendFloat(b, float64(x), 'g', -1, 32)
	}
	return string(append(b, ']'))
}

// queryCache keeps the vectors of recent search texts: the same question
// asked again within the time to live costs nothing.
type queryCache struct {
	mu    sync.Mutex
	size  int
	ttl   time.Duration
	order *list.List
	items map[string]*list.Element
}

type cacheEntry struct {
	key string
	vec []float32
	at  time.Time
}

func newQueryCache(size int, ttl time.Duration) *queryCache {
	return &queryCache{size: size, ttl: ttl, order: list.New(), items: map[string]*list.Element{}}
}

func cacheKey(model, text string) string {
	sum := sha256.Sum256([]byte(text))
	return model + "\x00" + string(sum[:])
}

func (c *queryCache) get(key string, now time.Time) ([]float32, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil, false
	}
	e := el.Value.(*cacheEntry)
	if now.Sub(e.at) > c.ttl {
		c.order.Remove(el)
		delete(c.items, key)
		return nil, false
	}
	c.order.MoveToFront(el)
	return e.vec, true
}

func (c *queryCache) put(key string, vec []float32, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		el.Value = &cacheEntry{key: key, vec: vec, at: now}
		c.order.MoveToFront(el)
		return
	}
	c.items[key] = c.order.PushFront(&cacheEntry{key: key, vec: vec, at: now})
	for c.order.Len() > c.size {
		last := c.order.Back()
		c.order.Remove(last)
		delete(c.items, last.Value.(*cacheEntry).key)
	}
}
