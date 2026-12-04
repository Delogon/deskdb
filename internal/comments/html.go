package comments

import (
	"bytes"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Limits of one comment.
const (
	maxBodyBytes = 20000
	maxMentions  = 50
)

// allowedTags are the elements a comment keeps. The web editor (Tiptap)
// writes nothing else; anything else is unwrapped, keeping its text.
var allowedTags = map[string]bool{
	"p": true, "br": true,
	"strong": true, "b": true, "em": true, "i": true, "u": true, "s": true,
	"code": true, "pre": true, "blockquote": true,
	"ul": true, "ol": true, "li": true,
	"a": true,
}

// droppedTags lose their content as well, so no script or style source ends
// up as text.
var droppedTags = map[string]bool{
	"script": true, "style": true, "iframe": true, "object": true, "embed": true,
	"svg": true, "math": true, "template": true, "noscript": true, "head": true, "title": true,
}

// blockTags separate words in the plain text.
var blockTags = map[string]bool{
	"p": true, "br": true, "pre": true, "blockquote": true, "ul": true, "ol": true, "li": true,
}

// mentionNames resolves the members a comment mentions: it returns the name
// of each id that may be mentioned, and leaves out the others.
type mentionNames func(ids []uuid.UUID) (map[uuid.UUID]string, error)

// cleaned is a comment after sanitising.
type cleaned struct {
	html     string
	text     string
	mentions []uuid.UUID
}

// sanitize keeps the allowed markup of a comment and resolves its mentions.
// A mention is <span data-type="mention" data-id="user id">; it is written
// back with the member's current name, and a mention of someone who may not
// be mentioned becomes the plain text it showed. The comment must say
// something: text, or at least one mention.
func sanitize(input string, names mentionNames) (cleaned, error) {
	if len(input) > maxBodyBytes {
		return cleaned{}, kernel.Invalid("A comment can be at most 20,000 characters long.")
	}
	body := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	nodes, err := html.ParseFragment(strings.NewReader(input), body)
	if err != nil {
		return cleaned{}, kernel.Invalid("The comment is not valid HTML.")
	}

	var ids []uuid.UUID
	seen := map[uuid.UUID]bool{}
	var collect func(*html.Node)
	collect = func(n *html.Node) {
		if n.Type == html.ElementNode && droppedTags[strings.ToLower(n.Data)] {
			return
		}
		if id, ok := mentionOf(n); ok && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			collect(c)
		}
	}
	for _, n := range nodes {
		collect(n)
	}
	if len(ids) > maxMentions {
		return cleaned{}, kernel.Invalid("A comment can mention at most 50 members.")
	}
	known := map[uuid.UUID]string{}
	if len(ids) > 0 {
		if known, err = names(ids); err != nil {
			return cleaned{}, err
		}
	}

	w := &writer{known: known, mentioned: map[uuid.UUID]bool{}}
	for _, n := range nodes {
		w.node(n)
	}
	out := cleaned{
		html: strings.TrimSpace(w.html.String()),
		text: strings.Join(strings.Fields(w.text.String()), " "),
	}
	for _, id := range ids {
		if w.mentioned[id] {
			out.mentions = append(out.mentions, id)
		}
	}
	if out.text == "" {
		return cleaned{}, kernel.Invalid("Write something in the comment.")
	}
	if len(out.html) > maxBodyBytes*2 {
		// Escaping can grow a body; the stored form stays bounded too.
		return cleaned{}, kernel.Invalid("A comment can be at most 20,000 characters long.")
	}
	return out, nil
}

// mentionOf reports whether n is a mention, and of whom.
func mentionOf(n *html.Node) (uuid.UUID, bool) {
	if n.Type != html.ElementNode || strings.ToLower(n.Data) != "span" {
		return uuid.Nil, false
	}
	var kind, raw string
	for _, a := range n.Attr {
		switch strings.ToLower(a.Key) {
		case "data-type":
			kind = a.Val
		case "data-id":
			raw = a.Val
		}
	}
	if kind != "mention" {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil || id == uuid.Nil {
		return uuid.Nil, false
	}
	return id, true
}

// writer writes the sanitised HTML and the plain text of a comment.
type writer struct {
	html, text bytes.Buffer
	known      map[uuid.UUID]string
	mentioned  map[uuid.UUID]bool
}

func (w *writer) node(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		w.html.WriteString(html.EscapeString(n.Data))
		w.text.WriteString(n.Data)
	case html.ElementNode:
		tag := strings.ToLower(n.Data)
		if droppedTags[tag] {
			return
		}
		if id, ok := mentionOf(n); ok {
			if name, allowed := w.known[id]; allowed {
				label := "@" + name
				w.html.WriteString(`<span data-type="mention" data-id="` + id.String() + `">`)
				w.html.WriteString(html.EscapeString(label))
				w.html.WriteString(`</span>`)
				w.text.WriteString(label)
				w.mentioned[id] = true
				return
			}
			// Not someone who may see the record: the text stays, the
			// mention goes.
			w.children(n)
			return
		}
		if !allowedTags[tag] {
			w.children(n)
			return
		}
		if blockTags[tag] {
			w.text.WriteByte(' ')
		}
		if tag == "br" {
			w.html.WriteString("<br>")
			return
		}
		w.html.WriteString("<" + tag)
		if tag == "a" {
			for _, a := range n.Attr {
				if strings.ToLower(a.Key) != "href" {
					continue
				}
				if href := fieldtypes.SafeLink(a.Val); href != "" {
					w.html.WriteString(` href="` + html.EscapeString(href) + `" rel="noopener noreferrer nofollow" target="_blank"`)
				}
				break
			}
		}
		w.html.WriteString(">")
		w.children(n)
		w.html.WriteString("</" + tag + ">")
		if blockTags[tag] {
			w.text.WriteByte(' ')
		}
	}
}

func (w *writer) children(n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.node(c)
	}
}
