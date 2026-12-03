package mail

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	htmltemplate "html/template"
	"io/fs"
	"slices"
	"strings"
	texttemplate "text/template"
)

// Languages lists the languages every template exists in. The first one is
// the fallback for any other.
var Languages = []string{"en", "de"}

//go:embed templates/*
var templateFS embed.FS

// Rendered is a message ready to send.
type Rendered struct {
	Subject string `json:"subject"`
	Text    string `json:"text"`
	HTML    string `json:"html"`
}

type templateSet struct {
	text *texttemplate.Template
	html *htmltemplate.Template
}

// templates holds every template by name and language.
type templates struct {
	origin string
	sets   map[string]map[string]templateSet
}

// loadTemplates parses every template in templates/. A template is a pair of
// files per language: NAME.LANG.txt defines "subject" and the plain-text
// "body", NAME.LANG.html defines the HTML "body" placed in layout.html.
// Links come from {{link "/path"}}, which makes them absolute on the public
// origin, so a mail client never sees a relative link.
func loadTemplates(origin string) (*templates, error) {
	t := &templates{origin: strings.TrimRight(origin, "/"), sets: map[string]map[string]templateSet{}}
	funcs := map[string]any{
		"origin": func() string { return t.origin },
		"link":   t.link,
	}

	files, err := fs.Glob(templateFS, "templates/*.txt")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, f := range files {
		base := strings.TrimPrefix(f, "templates/")
		name, rest, _ := strings.Cut(base, ".")
		if name != "footer" && rest == Languages[0]+".txt" {
			names = append(names, name)
		}
	}

	for _, name := range names {
		t.sets[name] = map[string]templateSet{}
		for _, lang := range Languages {
			text, err := texttemplate.New(name).Funcs(funcs).Option("missingkey=error").ParseFS(templateFS,
				"templates/footer."+lang+".txt", "templates/"+name+"."+lang+".txt")
			if err != nil {
				return nil, fmt.Errorf("mail template %s (%s): %w", name, lang, err)
			}
			html, err := htmltemplate.New(name).Funcs(funcs).Option("missingkey=error").ParseFS(templateFS,
				"templates/layout.html", "templates/footer."+lang+".html", "templates/"+name+"."+lang+".html")
			if err != nil {
				return nil, fmt.Errorf("mail template %s (%s): %w", name, lang, err)
			}
			for _, def := range []string{"subject", "body", "footer"} {
				if text.Lookup(def) == nil {
					return nil, fmt.Errorf("mail template %s (%s): the text file does not define %q", name, lang, def)
				}
			}
			if html.Lookup("body") == nil {
				return nil, fmt.Errorf("mail template %s (%s): the HTML file does not define \"body\"", name, lang)
			}
			t.sets[name][lang] = templateSet{text: text, html: html}
		}
	}
	return t, nil
}

// link makes an absolute URL on the public origin from a path. Only paths
// are accepted, so a template can never link elsewhere by accident.
func (t *templates) link(path string) (string, error) {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "\\ \r\n") {
		return "", fmt.Errorf("link %q: want a path starting with a single /", path)
	}
	return t.origin + path, nil
}

// Names returns the template names.
func (t *templates) names() []string {
	out := make([]string, 0, len(t.sets))
	for name := range t.sets {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// Lang picks the template language for a user's preference, such as "de" or
// "de-AT". Anything unknown falls back to English.
func Lang(pref string) string {
	base, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(pref)), "-")
	if slices.Contains(Languages, base) {
		return base
	}
	return Languages[0]
}

var errUnknownTemplate = errors.New("unknown mail template")

func (t *templates) render(name, lang string, data any) (Rendered, error) {
	byLang, ok := t.sets[name]
	if !ok {
		return Rendered{}, fmt.Errorf("%w %q", errUnknownTemplate, name)
	}
	lang = Lang(lang)
	set := byLang[lang]
	view := struct {
		Lang    string
		Subject string
		Data    any
	}{Lang: lang, Data: data}

	var subject, body, footer bytes.Buffer
	if err := set.text.ExecuteTemplate(&subject, "subject", view); err != nil {
		return Rendered{}, fmt.Errorf("mail template %s: subject: %w", name, err)
	}
	view.Subject = strings.Join(strings.Fields(subject.String()), " ")
	if err := set.text.ExecuteTemplate(&body, "body", view); err != nil {
		return Rendered{}, fmt.Errorf("mail template %s: text: %w", name, err)
	}
	if err := set.text.ExecuteTemplate(&footer, "footer", view); err != nil {
		return Rendered{}, fmt.Errorf("mail template %s: text footer: %w", name, err)
	}
	var html bytes.Buffer
	if err := set.html.ExecuteTemplate(&html, "layout", view); err != nil {
		return Rendered{}, fmt.Errorf("mail template %s: html: %w", name, err)
	}
	return Rendered{
		Subject: view.Subject,
		Text:    strings.TrimSpace(body.String()) + "\n\n" + strings.TrimSpace(footer.String()) + "\n",
		HTML:    html.String(),
	}, nil
}
