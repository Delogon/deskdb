package fieldtypes

import (
	"bytes"
	"net/url"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// allowedRichTags lists the HTML elements permitted in a rich long-text field.
// Every other element (script, style, iframe, svg, img, form, etc.) is dropped.
var allowedRichTags = map[string]bool{
	"p": true, "br": true, "hr": true,
	"strong": true, "b": true, "em": true, "i": true, "u": true, "s": true,
	"code": true, "pre": true, "blockquote": true,
	"ul": true, "ol": true, "li": true,
	"h1": true, "h2": true, "h3": true,
	"a": true,
}

// dropContentTags lists elements whose inner text must also be discarded when
// they are stripped, so script/style source never leaks into visible text.
var dropContentTags = map[string]bool{
	"script": true, "style": true, "iframe": true, "object": true,
	"embed": true, "svg": true, "math": true, "template": true, "noscript": true,
}

// SanitizeRichHTML strips disallowed elements and attributes from rich-text
// HTML using the WHATWG HTML5 parser, keeping only safe formatting markup
// compatible with a strict Content Security Policy (no inline styles or
// event handlers).
func SanitizeRichHTML(input string) string {
	if strings.TrimSpace(input) == "" {
		return ""
	}
	// Parse as a fragment inside <body> so plain text and partial HTML both work.
	bodyCtx := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	nodes, err := html.ParseFragment(strings.NewReader(input), bodyCtx)
	if err != nil {
		return html.EscapeString(input)
	}
	var out bytes.Buffer
	for _, n := range nodes {
		writeSanitizedNode(&out, n)
	}
	return strings.TrimSpace(out.String())
}

func writeSanitizedNode(out *bytes.Buffer, n *html.Node) {
	switch n.Type {
	case html.TextNode:
		out.WriteString(html.EscapeString(n.Data))
	case html.ElementNode:
		tag := strings.ToLower(n.Data)
		if dropContentTags[tag] {
			return
		}
		if !allowedRichTags[tag] {
			// Unwrap disallowed benign containers (e.g. div, span) by keeping children.
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				writeSanitizedNode(out, c)
			}
			return
		}
		if tag == "br" || tag == "hr" {
			out.WriteString("<" + tag + ">")
			return
		}
		out.WriteByte('<')
		out.WriteString(tag)
		if tag == "a" {
			if href := safeHref(n.Attr); href != "" {
				out.WriteString(` href="`)
				out.WriteString(html.EscapeString(href))
				out.WriteString(`" rel="noopener noreferrer" target="_blank"`)
			}
		}
		out.WriteByte('>')
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			writeSanitizedNode(out, c)
		}
		out.WriteString("</" + tag + ">")
	}
}

// SafeLink returns raw when it is a link rich text may hold (http or https
// with a host, or mailto with an address), and "" otherwise.
func SafeLink(raw string) string {
	return safeHref([]html.Attribute{{Key: "href", Val: raw}})
}

func safeHref(attrs []html.Attribute) string {
	for _, a := range attrs {
		if strings.ToLower(a.Key) != "href" {
			continue
		}
		raw := strings.TrimSpace(a.Val)
		if raw == "" || len(raw) > maxURLRunes {
			return ""
		}
		u, err := url.Parse(raw)
		if err != nil {
			return ""
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https":
			if u.Host != "" && !strings.ContainsAny(raw, " \t\r\n") {
				return raw
			}
		case "mailto":
			if u.Opaque != "" && looksLikeEmail(u.Opaque) {
				return raw
			}
		}
		return ""
	}
	return ""
}
