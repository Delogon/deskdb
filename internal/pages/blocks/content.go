// Package blocks holds the kinds of block, one file each. Every file registers
// its block with pages.Define in an init function; importing the package is
// all it takes.
package blocks

import (
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/pages"
)

// HeadingProps are the properties of a heading.
type HeadingProps struct {
	Text  string `json:"text" desc:"The heading, at most 200 characters."`
	Level int    `json:"level,omitempty" min:"1" max:"3" default:"2" desc:"1 is the largest."`
}

// TextProps are the properties of a text block.
type TextProps struct {
	Markdown string `json:"markdown" desc:"Text with *emphasis*, **bold**, lists and [links](https://example.org). No HTML and no images. At most 10000 characters."`
}

// DividerProps are the properties of a divider: none.
type DividerProps struct{}

// LinksProps are the properties of a list of links.
type LinksProps struct {
	Style string     `json:"style,omitempty" enum:"list,buttons" default:"list"`
	Items []LinkItem `json:"items" desc:"The links, at most 20. Each names one page, table or view, or a url."`
}

// LinkItem is one link. Exactly one target is set.
type LinkItem struct {
	Label   string     `json:"label,omitempty" desc:"Leave out to show the name of what it opens."`
	PageID  *uuid.UUID `json:"pageId,omitempty" ref:"page"`
	TableID *uuid.UUID `json:"tableId,omitempty" ref:"table"`
	ViewID  *uuid.UUID `json:"viewId,omitempty" ref:"view"`
	URL     string     `json:"url,omitempty" desc:"An http or https address."`
}

func init() {
	pages.Define(pages.Def[HeadingProps]{
		Name: "heading", Summary: "A heading that names a part of the page.",
		Example: HeadingProps{Text: "Open orders", Level: 2},
		Validate: func(c *pages.Check, p HeadingProps) {
			length(c, "text", p.Text, 1, 200)
			if p.Level < 0 || p.Level > 3 {
				c.Add("level", pages.CodeInvalid, "level must be 1, 2 or 3.")
			}
		},
	})
	pages.Define(pages.Def[TextProps]{
		Name: "text", Summary: "A paragraph, a list or a note in simple Markdown.",
		Example:  TextProps{Markdown: "Orders of **this week**. Ask the sales team about old ones."},
		Validate: func(c *pages.Check, p TextProps) { length(c, "markdown", p.Markdown, 1, 10000) },
	})
	pages.Define(pages.Def[DividerProps]{Name: "divider", Summary: "A thin line between two parts of the page."})
	pages.Define(pages.Def[LinksProps]{
		Name: "links", Summary: "Links to pages, tables, views or web addresses, as a list or as buttons.",
		Example:  LinksProps{Style: "buttons", Items: []LinkItem{{Label: "Help", URL: "https://example.org/help"}}},
		Validate: validateLinks,
	})
}

func validateLinks(c *pages.Check, p LinksProps) {
	if p.Style != "" && p.Style != "list" && p.Style != "buttons" {
		c.Add("style", pages.CodeInvalid, "style must be list or buttons.")
	}
	if len(p.Items) == 0 || len(p.Items) > 20 {
		c.Add("items", pages.CodeInvalid, "it needs 1 to 20 links.")
	}
	for _, it := range p.Items {
		n := 0
		for _, set := range []bool{it.PageID != nil, it.TableID != nil, it.ViewID != nil, it.URL != ""} {
			if set {
				n++
			}
		}
		if n != 1 {
			c.Add("items", pages.CodeInvalid, "every link needs exactly one of pageId, tableId, viewId and url.")
			return
		}
		if it.URL == "" {
			continue
		}
		u, err := url.Parse(it.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			c.Add("items", pages.CodeInvalid, "the url %q must be a full http or https address.", it.URL)
		}
		if strings.TrimSpace(it.Label) == "" {
			c.Add("items", pages.CodeInvalid, "a link to a url needs a label.")
		}
	}
}

func length(c *pages.Check, path, s string, lo, hi int) {
	if n := utf8.RuneCountInString(s); n < lo || n > hi {
		c.Add(path, pages.CodeInvalid, "%s must have %d to %d characters.", path, lo, hi)
	}
}
