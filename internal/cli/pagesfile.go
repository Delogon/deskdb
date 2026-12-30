package cli

// The page file: one page of a base as JSON, for version control (M8-P15,
// docs/CLI.md, "Page files").

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

// PageFileVersion is the version of the page file format this client writes
// and reads. A file with a higher version is refused.
const PageFileVersion = 1

// pageFileSuffix ends the name of every file "pages pull" writes, and is what
// "push" and "diff" take from a directory.
const pageFileSuffix = ".page.json"

// PageFile is one page as "pages pull" writes it.
type PageFile struct {
	Version int          `json:"version"`
	Base    PageFileBase `json:"base"`
	Page    PageFilePage `json:"page"`
	// Document is the page's document, kept as the server's JSON: the client
	// does not know the kinds of block, the server checks them.
	Document json.RawMessage `json:"document"`
	// Names says what the ids of the document are called. They are comments
	// for people: the ids count.
	Names map[string]string `json:"names,omitempty"`
}

// PageFileBase names the base the file was pulled from.
type PageFileBase struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// PageFilePage is what a version of a page holds besides its document.
type PageFilePage struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Icon string `json:"icon"`
	// Version is the version of the page that was pulled.
	Version int `json:"version"`
	// ReadOnly is set when whoever pulled may not change the page: the server
	// may then have left out what is hidden from them.
	ReadOnly bool `json:"readOnly,omitempty"`
}

// ParsePageFile reads a page file.
func ParsePageFile(data []byte) (PageFile, error) {
	var f PageFile
	if err := json.Unmarshal(data, &f); err != nil {
		return f, fmt.Errorf("not a page file: %w", err)
	}
	switch {
	case f.Version > PageFileVersion:
		return f, fmt.Errorf("the page file has version %d; this client reads up to %d, use a newer one", f.Version, PageFileVersion)
	case f.Version < 1:
		return f, errors.New("not a page file: it has no \"version\"")
	}
	if _, err := uuid.Parse(f.Page.ID); err != nil {
		return f, errors.New("not a page file: \"page\" has no id")
	}
	if !bytes.HasPrefix(bytes.TrimSpace(f.Document), []byte("{")) {
		return f, errors.New("not a page file: it has no \"document\"")
	}
	return f, nil
}

func (f PageFile) encode() ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	err := enc.Encode(f)
	return buf.Bytes(), err
}

func writePageFile(path string, f PageFile) error {
	data, err := f.encode()
	if err != nil {
		return err
	}
	return writeFileAtomic(path, func(w io.Writer) error { _, err := w.Write(data); return err })
}

func readPageFile(path string) (PageFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return PageFile{}, err
	}
	f, err := ParsePageFile(data)
	if err != nil {
		return f, fmt.Errorf("%s: %w", path, err)
	}
	return f, nil
}

// ---------------------------------------------------------------- server

// serverPage is a page as the API returns it, in lists without the document.
type serverPage struct {
	ID       uuid.UUID       `json:"id"`
	BaseID   uuid.UUID       `json:"baseId"`
	Name     string          `json:"name"`
	Icon     string          `json:"icon"`
	Access   string          `json:"access"`
	Version  int             `json:"version"`
	CanEdit  bool            `json:"canEdit"`
	Document json.RawMessage `json:"document,omitempty"`
	Problems []struct {
		BlockID string `json:"blockId,omitempty"`
		Path    string `json:"path,omitempty"`
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"problems,omitempty"`
}

func (c *Client) listPages(ctx context.Context, base api.Base) ([]serverPage, error) {
	var out struct {
		Pages []serverPage `json:"pages"`
	}
	err := c.JSON(ctx, http.MethodGet, "/bases/"+base.ID.String()+"/pages", nil, nil, &out)
	return out.Pages, err
}

func (c *Client) getPage(ctx context.Context, id string) (serverPage, error) {
	var p serverPage
	err := c.JSON(ctx, http.MethodGet, "/pages/"+id, nil, nil, &p)
	return p, err
}

// pageNames says what the ids of a base are called: tables, fields, select
// options, views, pages and automations.
func (c *Client) pageNames(ctx context.Context, base api.Base, pages []serverPage) (map[string]string, error) {
	var summaries []api.TableSummary
	if err := c.JSON(ctx, http.MethodGet, "/bases/"+base.ID.String()+"/tables", nil, nil, &summaries); err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, s := range summaries {
		var t api.Table
		if err := c.JSON(ctx, http.MethodGet, "/tables/"+s.ID.String(), nil, nil, &t); err != nil {
			return nil, err
		}
		names[t.ID.String()] = t.Name
		for _, f := range t.Fields {
			label := t.Name + "." + f.Name
			names[f.ID.String()] = label
			if f.Type != "singleSelect" && f.Type != "multiSelect" {
				continue
			}
			options, _ := f.Options.(map[string]any)
			list, _ := options["options"].([]any)
			for _, o := range list {
				option, _ := o.(map[string]any)
				id, _ := option["id"].(string)
				name, _ := option["name"].(string)
				if id != "" {
					names[id] = label + ": " + name
				}
			}
		}
		for _, v := range t.Views {
			names[v.ID.String()] = t.Name + "/" + v.Name
		}
	}
	for _, p := range pages {
		names[p.ID.String()] = p.Name
	}
	var automations []api.Automation
	err := c.JSON(ctx, http.MethodGet, "/bases/"+base.ID.String()+"/automations", nil, nil, &automations)
	// A token may read pages and not automations: their ids stay unnamed.
	if err != nil && !isStatus(err, http.StatusForbidden, http.StatusNotFound) {
		return nil, err
	}
	for _, a := range automations {
		names[a.ID.String()] = a.Name
	}
	return names, nil
}

// namesUsed picks the names of the ids that the document mentions.
func namesUsed(document json.RawMessage, names map[string]string) map[string]string {
	used := map[string]string{}
	note := func(s string) {
		if name, ok := names[s]; ok {
			used[s] = name
		}
	}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			note(x)
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for k, e := range x {
				note(k)
				walk(e)
			}
		}
	}
	walk(decodeAny(document))
	return used
}

func pageFileOf(base api.Base, p serverPage, names map[string]string) PageFile {
	return PageFile{
		Version:  PageFileVersion,
		Base:     PageFileBase{ID: base.ID.String(), Name: base.Name},
		Page:     PageFilePage{ID: p.ID.String(), Name: p.Name, Icon: p.Icon, Version: p.Version, ReadOnly: !p.CanEdit},
		Document: p.Document,
		Names:    namesUsed(p.Document, names),
	}
}

// ---------------------------------------------------------------- file names

// maxSlugBytes keeps a file name well within what file systems allow.
const maxSlugBytes = 80

// pageSlug makes the start of a file name from a page's name. A page may be
// called anything, such as "../x" or "CON": the result holds only letters,
// digits and dashes.
func pageSlug(name string) string {
	var sb strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) {
			dash = sb.Len() > 0
			continue
		}
		if sb.Len()+utf8.RuneLen(r) >= maxSlugBytes {
			break
		}
		if dash {
			sb.WriteByte('-')
			dash = false
		}
		sb.WriteRune(r)
	}
	slug := sb.String()
	switch {
	case slug == "":
		return "page"
	case reservedOnWindows(slug):
		return slug + "-page"
	}
	return slug
}

func reservedOnWindows(s string) bool {
	switch s {
	case "con", "prn", "aux", "nul":
		return true
	}
	return len(s) == 4 && (strings.HasPrefix(s, "com") || strings.HasPrefix(s, "lpt")) && s[3] >= '0' && s[3] <= '9'
}

// pageFilesIn lists the page files of a directory, sorted by name.
func pageFilesIn(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), pageFileSuffix) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out, nil
}

// pagePathIn chooses where in dir a page is written: the file that holds this
// page already, else a new one named after it. A file that is something else
// is never overwritten.
func pagePathIn(dir string, p serverPage) (string, error) {
	existing, err := pageFilesIn(dir)
	if err != nil {
		return "", err
	}
	holds := func(path string) bool {
		f, err := readPageFile(path)
		return err == nil && f.Page.ID == p.ID.String()
	}
	for _, path := range existing {
		if holds(path) {
			return path, nil
		}
	}
	slug, id := pageSlug(p.Name), p.ID.String()
	for _, stem := range []string{slug, slug + "-" + id[len(id)-8:], id} {
		path := filepath.Join(dir, stem+pageFileSuffix)
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			return path, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("no free file name in %s for the page %q (%s): move the files that are in the way", dir, p.Name, id)
}

// decodeAny reads JSON with its numbers as they are written.
func decodeAny(raw json.RawMessage) any {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil
	}
	return v
}
