package comments

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/kernel"
)

var (
	grace = uuid.MustParse("01930000-0000-7000-8000-000000000001")
	vic   = uuid.MustParse("01930000-0000-7000-8000-000000000002")
)

// members may mention Grace, under her real name, and nobody else.
func members(ids []uuid.UUID) (map[uuid.UUID]string, error) {
	out := map[uuid.UUID]string{}
	for _, id := range ids {
		if id == grace {
			out[id] = "Grace <Hopper>"
		}
	}
	return out, nil
}

func TestSanitizeKeepsFormattingAndDropsEverythingElse(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"plain", "plain"},
		{"<p>a <strong>b</strong> <em>c</em> <u>d</u> <s>e</s> <code>f</code></p>",
			"<p>a <strong>b</strong> <em>c</em> <u>d</u> <s>e</s> <code>f</code></p>"},
		{"<ul><li>one</li></ul><ol><li>two</li></ol><blockquote>q</blockquote><pre><code>x</code></pre>",
			"<ul><li>one</li></ul><ol><li>two</li></ol><blockquote>q</blockquote><pre><code>x</code></pre>"},
		{`<p onclick="x()" style="color:red" class="c">hi</p>`, "<p>hi</p>"},
		{`<a href="https://example.org" onclick="x()">link</a>`,
			`<a href="https://example.org" rel="noopener noreferrer nofollow" target="_blank">link</a>`},
		{`<a href="javascript:alert(1)">x</a>`, "<a>x</a>"},
		{`<a href="data:text/html,hi">x</a>`, "<a>x</a>"},
		{`hi<script>alert(1)</script><style>p{}</style><iframe src="x"></iframe>`, "hi"},
		{`<img src=x onerror=alert(1)>after`, "after"},
		{`<div><span>wrapped</span></div>`, "wrapped"},
		{`<h1>title</h1>`, "title"},
		{`a<br/>b`, "a<br>b"},
		{`<p>&lt;script&gt; &amp; "quotes"</p>`, "<p>&lt;script&gt; &amp; &#34;quotes&#34;</p>"},
		{`<svg><text>x</text></svg>y`, "y"},
		{`<math><mi>x</mi></math>y`, "y"},
	} {
		got, err := sanitize(tc.in, members)
		if err != nil {
			t.Errorf("%q: %v", tc.in, err)
			continue
		}
		if got.html != tc.want {
			t.Errorf("%q: got %q, want %q", tc.in, got.html, tc.want)
		}
	}
}

func TestSanitizeResolvesMentions(t *testing.T) {
	in := `<p>Hi <span data-type="mention" data-id="` + grace.String() + `" onclick="x()">@Boss</span>, ` +
		`<span data-type="mention" data-id="` + vic.String() + `">@Vic</span> and ` +
		`<span data-type="mention" data-id="not-a-uuid">@Nobody</span> ` +
		`<span data-type="mention" data-id="` + grace.String() + `">@Grace</span></p>`
	got, err := sanitize(in, members)
	if err != nil {
		t.Fatal(err)
	}
	span := `<span data-type="mention" data-id="` + grace.String() + `">@Grace &lt;Hopper&gt;</span>`
	if strings.Count(got.html, span) != 2 || strings.Count(got.html, "data-type") != 2 ||
		!strings.Contains(got.html, "@Vic") || !strings.Contains(got.html, "@Nobody") || strings.Contains(got.html, "onclick") {
		t.Fatalf("the body is %s", got.html)
	}
	if !slices.Equal(got.mentions, []uuid.UUID{grace}) {
		t.Fatalf("the mentions are %v", got.mentions)
	}
	if got.text != "Hi @Grace <Hopper>, @Vic and @Nobody @Grace <Hopper>" {
		t.Fatalf("the text is %q", got.text)
	}
}

func TestSanitizeRefusesEmptyAndOversizedComments(t *testing.T) {
	for _, in := range []string{"", "   ", "<p></p>", "<script>x</script>", "<img src=x>", "<br><br>"} {
		if _, err := sanitize(in, members); !isInvalid(err) {
			t.Errorf("%q: %v", in, err)
		}
	}
	if _, err := sanitize(strings.Repeat("a", maxBodyBytes+1), members); !isInvalid(err) {
		t.Errorf("an oversized comment: %v", err)
	}
	var many strings.Builder
	for range maxMentions + 1 {
		many.WriteString(`<span data-type="mention" data-id="` + uuid.NewString() + `">@x</span>`)
	}
	if _, err := sanitize(many.String(), members); !isInvalid(err) {
		t.Errorf("too many mentions: %v", err)
	}
	// A mention alone says something.
	if _, err := sanitize(`<span data-type="mention" data-id="`+grace.String()+`">@G</span>`, members); err != nil {
		t.Errorf("a mention alone: %v", err)
	}
}

func isInvalid(err error) bool {
	var invalid *kernel.InvalidError
	return errors.As(err, &invalid)
}
