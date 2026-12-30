package cli

// "deskdb pages list|pull|push|diff" (M8-P15).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

func cmdPages(ctx context.Context, args []string, env Env) error {
	if len(args) == 0 {
		return usagef("pages needs a subcommand: list, pull, push or diff")
	}
	switch args[0] {
	case "list":
		return cmdPagesList(ctx, args[1:], env)
	case "pull":
		return cmdPagesPull(ctx, args[1:], env)
	case "push":
		return cmdPagesPush(ctx, args[1:], env)
	case "diff":
		return cmdPagesDiff(ctx, args[1:], env)
	case "-h", "--help", "help":
		_, _ = fmt.Fprint(env.Stdout, helpText("pages"))
		return nil
	}
	return usagef("unknown subcommand %q: pages has list, pull, push and diff", args[0])
}

// openBase makes the client and finds the base.
func openBase(ctx context.Context, env Env, arg string) (*Client, api.Base, error) {
	c, _, err := env.newClient()
	if err != nil {
		return nil, api.Base{}, err
	}
	// These commands read every table and page, more than a token's burst
	// allows, so they wait for the rate limit instead of failing half way.
	c.http.Transport = patient{next: c.http.Transport, note: env.Stderr}
	base, err := c.resolveBase(ctx, arg)
	return c, base, err
}

// patient repeats a request the server refused for its rate (429), after the
// time the server names. Such a request was not carried out, so repeating a
// write is safe.
type patient struct {
	next http.RoundTripper
	note io.Writer
}

// How often and how long patient waits for one request.
const (
	maxWaits = 10
	maxWait  = time.Minute
)

func (p patient) RoundTrip(req *http.Request) (*http.Response, error) {
	for waits := 0; ; waits++ {
		resp, err := p.next.RoundTrip(req)
		if err != nil || resp.StatusCode != http.StatusTooManyRequests || waits == maxWaits ||
			(req.Body != nil && req.GetBody == nil) {
			return resp, err
		}
		seconds, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		wait := min(max(time.Duration(seconds)*time.Second, time.Second), maxWait)
		_ = resp.Body.Close()
		if wait > 5*time.Second {
			_, _ = fmt.Fprintf(p.note, "Waiting %s for the server's rate limit.\n", wait)
		}
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-time.After(wait):
		}
		if req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				return nil, err
			}
			req = req.Clone(req.Context())
			req.Body = body
		}
	}
}

func cmdPagesList(ctx context.Context, args []string, env Env) error {
	flags := newFlags("pages")
	asJSON := flags.Bool("json", false, "")
	pos, err := parseFlags(flags, args, env)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usagef("pages list needs one argument: the base")
	}
	c, base, err := openBase(ctx, env, pos[0])
	if err != nil {
		return err
	}
	pages, err := c.listPages(ctx, base)
	if err != nil {
		return err
	}
	if *asJSON {
		out := []map[string]any{}
		for _, p := range pages {
			out = append(out, map[string]any{"id": p.ID, "name": p.Name, "icon": p.Icon, "access": p.Access, "version": p.Version, "canEdit": p.CanEdit})
		}
		return printJSON(env.Stdout, map[string]any{"base": base.Name, "pages": out})
	}
	rows := make([][]string, len(pages))
	for i, p := range pages {
		rows[i] = []string{p.Name, p.ID.String(), p.Access, strconv.Itoa(p.Version)}
	}
	return printTable(env.Stdout, []string{"PAGE", "ID", "ACCESS", "VERSION"}, rows)
}

// findPage picks a page by id or by name.
func findPage(pages []serverPage, arg string) (serverPage, error) {
	var hits []serverPage
	for _, eq := range []func(a, b string) bool{func(a, b string) bool { return a == b }, strings.EqualFold} {
		for _, p := range pages {
			if p.ID.String() == arg || eq(p.Name, arg) {
				hits = append(hits, p)
			}
		}
		if len(hits) > 0 {
			break
		}
	}
	switch len(hits) {
	case 0:
		return serverPage{}, usagef("the base has no page %q that you see; \"deskdb pages list\" lists them", arg)
	case 1:
		return hits[0], nil
	}
	lines := make([]string, len(hits))
	for i, p := range hits {
		lines[i] = fmt.Sprintf("  %s  (%s)", p.Name, p.ID)
	}
	return serverPage{}, usagef("the name %q fits %d pages; use the id:\n%s", arg, len(hits), strings.Join(lines, "\n"))
}

func cmdPagesPull(ctx context.Context, args []string, env Env) error {
	flags := newFlags("pages")
	dir := flags.String("o", "pages", "")
	flags.StringVar(dir, "output", "pages", "")
	asJSON := flags.Bool("json", false, "")
	pos, err := parseFlags(flags, args, env)
	if err != nil {
		return err
	}
	if len(pos) < 1 {
		return usagef("pages pull needs the base")
	}
	c, base, err := openBase(ctx, env, pos[0])
	if err != nil {
		return err
	}
	all, err := c.listPages(ctx, base)
	if err != nil {
		return err
	}
	wanted := all
	if len(pos) > 1 {
		wanted = nil
		for _, arg := range pos[1:] {
			p, err := findPage(all, arg)
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(wanted, func(w serverPage) bool { return w.ID == p.ID }) {
				wanted = append(wanted, p)
			}
		}
	}
	names, err := c.pageNames(ctx, base, all)
	if err != nil {
		return err
	}
	if len(wanted) > 0 {
		if err := os.MkdirAll(*dir, 0o755); err != nil {
			return err
		}
	}
	written := []map[string]any{}
	for _, summary := range wanted {
		p, err := c.getPage(ctx, summary.ID.String())
		if err != nil {
			return err
		}
		path, err := pagePathIn(*dir, p)
		if err != nil {
			return err
		}
		if err := writePageFile(path, pageFileOf(base, p, names)); err != nil {
			return err
		}
		written = append(written, map[string]any{"id": p.ID, "name": p.Name, "version": p.Version, "file": path})
		if !*asJSON {
			_, _ = fmt.Fprintf(env.Stderr, "Wrote %s (version %d).\n", path, p.Version)
		}
	}
	if *asJSON {
		return printJSON(env.Stdout, map[string]any{"base": base.Name, "pages": written})
	}
	if len(wanted) == 0 {
		_, _ = fmt.Fprintln(env.Stderr, "The base has no pages that you see.")
	}
	return nil
}

// localPage is a page file of the command line.
type localPage struct {
	path string
	file PageFile
}

// readPageArgs reads the files the arguments name; a directory stands for the
// page files in it. All of them must come from the base and name different
// pages. dirs says whether one of the arguments was a directory.
func readPageArgs(args []string, base api.Base) (files []localPage, dirs bool, err error) {
	var paths []string
	for _, arg := range args {
		info, err := os.Stat(arg)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, usagef("there is no file or directory %s", arg)
		}
		if err != nil {
			return nil, false, err
		}
		if !info.IsDir() {
			paths = append(paths, arg)
			continue
		}
		dirs = true
		in, err := pageFilesIn(arg)
		if err != nil {
			return nil, false, err
		}
		paths = append(paths, in...)
	}
	seen := map[string]string{}
	for _, path := range paths {
		f, err := readPageFile(path)
		if err != nil {
			return nil, false, err
		}
		if f.Base.ID != "" && f.Base.ID != base.ID.String() {
			return nil, false, usagef("the file %s was pulled from the base %q (%s), not from %q (%s)",
				path, f.Base.Name, f.Base.ID, base.Name, base.ID)
		}
		id := uuid.MustParse(f.Page.ID).String() // ParsePageFile checked it
		f.Page.ID = id
		if other, ok := seen[id]; ok {
			if other == path {
				continue
			}
			return nil, false, usagef("%s and %s are the same page (%s); keep one", other, path, id)
		}
		seen[id] = path
		files = append(files, localPage{path: path, file: f})
	}
	return files, dirs, nil
}

// nameWarnings reports the names in a file that no longer are what the ids
// are called.
func nameWarnings(base api.Base, f PageFile, names map[string]string) []string {
	var out []string
	if f.Base.Name != "" && f.Base.Name != base.Name {
		out = append(out, fmt.Sprintf("the file calls the base %q, it is %q now; the id counts", f.Base.Name, base.Name))
	}
	for _, id := range slices.Sorted(maps.Keys(f.Names)) {
		if now, ok := names[id]; ok && now != f.Names[id] {
			out = append(out, fmt.Sprintf("the file calls %s %q, it is %q now; the id counts", id, f.Names[id], now))
		}
	}
	return out
}

// livePage reads the page a file is about. gone is true when the base has no
// such page that the token's owner sees.
func (c *Client) livePage(ctx context.Context, base api.Base, id string) (p serverPage, gone bool, err error) {
	p, err = c.getPage(ctx, id)
	if isStatus(err, http.StatusNotFound) {
		return p, true, nil
	}
	return p, false, err
}

const goneText = "the page is not in the base any more (in the trash, deleted for good, or hidden from you); " +
	"restore it in the app, or delete the file"

func contentOf(p serverPage) pageContent {
	return pageContent{Name: p.Name, Icon: p.Icon, Document: p.Document}
}

func (f PageFile) content() pageContent {
	return pageContent{Name: f.Page.Name, Icon: f.Page.Icon, Document: f.Document}
}

// ---------------------------------------------------------------- diff

type pageDiff struct {
	File    string       `json:"file,omitempty"`
	ID      string       `json:"id"`
	Name    string       `json:"name"`
	Status  string       `json:"status" enum:"same,changed,onlyInBase,onlyInFile"`
	Changes []PageChange `json:"changes"`
	// Version is the page's version in the base, FileVersion that of the file.
	Version     int      `json:"version,omitempty"`
	FileVersion int      `json:"fileVersion,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
}

func cmdPagesDiff(ctx context.Context, args []string, env Env) error {
	flags := newFlags("pages")
	asJSON := flags.Bool("json", false, "")
	pos, err := parseFlags(flags, args, env)
	if err != nil {
		return err
	}
	if len(pos) < 2 {
		return usagef("pages diff needs the base and at least one page file or directory")
	}
	c, base, err := openBase(ctx, env, pos[0])
	if err != nil {
		return err
	}
	files, dirs, err := readPageArgs(pos[1:], base)
	if err != nil {
		return err
	}
	all, err := c.listPages(ctx, base)
	if err != nil {
		return err
	}
	names, err := c.pageNames(ctx, base, all)
	if err != nil {
		return err
	}
	diffs := []pageDiff{}
	seen := map[string]bool{}
	for _, l := range files {
		f := l.file
		seen[f.Page.ID] = true
		d := pageDiff{File: l.path, ID: f.Page.ID, Name: f.Page.Name, Status: "same", Changes: []PageChange{},
			FileVersion: f.Page.Version, Warnings: nameWarnings(base, f, names)}
		p, gone, err := c.livePage(ctx, base, f.Page.ID)
		if err != nil {
			return err
		}
		switch {
		case gone:
			d.Status = "onlyInFile"
		case p.BaseID != base.ID:
			return usagef("the page of %s is in another base", l.path)
		default:
			d.Version, d.Name = p.Version, p.Name
			// As in "schema diff": from the file to the base.
			if d.Changes = diffPages(f.content(), contentOf(p)); len(d.Changes) > 0 {
				d.Status = "changed"
			}
			if p.Version != f.Page.Version {
				d.Warnings = append(d.Warnings, fmt.Sprintf("the page is at version %d, the file was pulled at version %d", p.Version, f.Page.Version))
			}
		}
		diffs = append(diffs, d)
	}
	if dirs {
		for _, p := range all {
			if !seen[p.ID.String()] {
				diffs = append(diffs, pageDiff{ID: p.ID.String(), Name: p.Name, Status: "onlyInBase", Changes: []PageChange{}, Version: p.Version})
			}
		}
	}
	if *asJSON {
		return printJSON(env.Stdout, map[string]any{"base": base.Name, "pages": diffs})
	}
	different := false
	for _, d := range diffs {
		for _, w := range d.Warnings {
			_, _ = fmt.Fprintf(env.Stderr, "Note: %s: %s.\n", d.File, w)
		}
		switch d.Status {
		case "onlyInBase":
			_, _ = fmt.Fprintf(env.Stdout, "+ page %s (%s)\n", oneLine(d.Name), d.ID)
		case "onlyInFile":
			_, _ = fmt.Fprintf(env.Stdout, "- page %s (%s)\n", oneLine(d.Name), d.File)
		case "changed":
			_, _ = fmt.Fprintf(env.Stdout, "%s (%s)\n", d.File, oneLine(d.Name))
			for _, ch := range d.Changes {
				_, _ = fmt.Fprintf(env.Stdout, "  %s\n", ch)
			}
		default:
			continue
		}
		different = true
	}
	if !different {
		_, _ = fmt.Fprintln(env.Stdout, "No differences.")
	}
	return nil
}

// ---------------------------------------------------------------- push

type pagePush struct {
	File    string       `json:"file"`
	ID      string       `json:"id"`
	Name    string       `json:"name"`
	Status  string       `json:"status" enum:"unchanged,planned,pushed,refused"`
	Changes []PageChange `json:"changes"`
	// Version is the page's version after the command.
	Version  int      `json:"version,omitempty"`
	Problems []string `json:"problems,omitempty"`
	Warnings []string `json:"warnings,omitempty"`

	file PageFile
	live serverPage
}

func (r *pagePush) refuse(problems ...string) {
	r.Status, r.Problems = "refused", append(r.Problems, problems...)
}

// pageUpdate is the body of the request that writes a page file.
func pageUpdate(f PageFile, baseVersion int) map[string]any {
	return map[string]any{"name": f.Page.Name, "icon": f.Page.Icon, "document": f.Document, "baseVersion": baseVersion}
}

// planPush checks one file against the server, with a dry run, and writes
// nothing.
func (c *Client) planPush(ctx context.Context, base api.Base, r *pagePush, force bool) error {
	p, gone, err := c.livePage(ctx, base, r.ID)
	switch {
	case err != nil:
		return err
	case gone:
		r.refuse(goneText)
		return nil
	case p.BaseID != base.ID:
		r.refuse("the page is in another base")
		return nil
	}
	r.live, r.Version = p, p.Version
	if len(diffPages(contentOf(p), r.file.content())) == 0 {
		r.Status = "unchanged"
		return nil
	}
	switch {
	case r.file.Page.ReadOnly:
		r.refuse("the file was pulled by somebody who may not change the page, so it may lack parts of it; pull it again with a token that may")
		return nil
	case p.Version != r.file.Page.Version && !force:
		r.refuse(fmt.Sprintf("the page changed on the server since the pull: it is at version %d, the file has version %d; "+
			"pull again and repeat your change, or use --force to overwrite what changed", p.Version, r.file.Page.Version))
		return nil
	}
	var after serverPage
	err = c.JSON(ctx, http.MethodPatch, "/pages/"+r.ID, url.Values{"dryRun": {"true"}}, pageUpdate(r.file, p.Version), &after)
	var pe *ProblemError
	if errors.As(err, &pe) && (pe.Status == http.StatusBadRequest || pe.Status == http.StatusUnprocessableEntity) {
		r.refuse(append([]string{strings.TrimSpace(pe.Detail)}, pe.Errors...)...)
		return nil
	}
	if err != nil {
		return err
	}
	if len(after.Problems) > 0 {
		for _, problem := range after.Problems {
			r.refuse(problem.Message)
		}
		return nil
	}
	// What the server would store, so that how the file is written does not
	// count as a change.
	r.Changes = diffPages(contentOf(p), contentOf(after))
	r.Status = "planned"
	if len(r.Changes) == 0 {
		r.Status = "unchanged"
	}
	return nil
}

func cmdPagesPush(ctx context.Context, args []string, env Env) error {
	flags := newFlags("pages")
	dryRun := flags.Bool("dry-run", false, "")
	force := flags.Bool("force", false, "")
	asJSON := flags.Bool("json", false, "")
	pos, err := parseFlags(flags, args, env)
	if err != nil {
		return err
	}
	if len(pos) < 2 {
		return usagef("pages push needs the base and at least one page file or directory")
	}
	c, base, err := openBase(ctx, env, pos[0])
	if err != nil {
		return err
	}
	files, _, err := readPageArgs(pos[1:], base)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return usagef("there are no %s files to push", pageFileSuffix)
	}
	all, err := c.listPages(ctx, base)
	if err != nil {
		return err
	}
	names, err := c.pageNames(ctx, base, all)
	if err != nil {
		return err
	}

	// Check every file before writing the first.
	results := make([]*pagePush, len(files))
	refused := 0
	for i, l := range files {
		r := &pagePush{File: l.path, ID: l.file.Page.ID, Name: l.file.Page.Name, Changes: []PageChange{},
			Warnings: nameWarnings(base, l.file, names), file: l.file}
		if err := c.planPush(ctx, base, r, *force); err != nil {
			return fmt.Errorf("%s: %w", l.path, err)
		}
		if r.Status == "refused" {
			refused++
		}
		results[i] = r
	}

	// report prints one result for people.
	report := func(r *pagePush) {
		if *asJSON {
			return
		}
		for _, w := range r.Warnings {
			_, _ = fmt.Fprintf(env.Stderr, "Note: %s: %s.\n", r.File, w)
		}
		label := fmt.Sprintf("%s (%s)", r.File, oneLine(r.Name))
		switch r.Status {
		case "refused":
			_, _ = fmt.Fprintf(env.Stderr, "%s: refused\n", label)
			for _, m := range r.Problems {
				_, _ = fmt.Fprintf(env.Stderr, "  - %s\n", m)
			}
			return
		case "unchanged":
			_, _ = fmt.Fprintf(env.Stdout, "%s: no changes\n", label)
			return
		case "planned":
			_, _ = fmt.Fprintf(env.Stdout, "%s: would push over version %d\n", label, r.Version)
		case "pushed":
			_, _ = fmt.Fprintf(env.Stdout, "%s: pushed, now version %d\n", label, r.Version)
		}
		for _, ch := range r.Changes {
			_, _ = fmt.Fprintf(env.Stdout, "  %s\n", ch.planned())
		}
	}
	finish := func(err error) error {
		if *asJSON {
			if jerr := printJSON(env.Stdout, map[string]any{"base": base.Name, "dryRun": *dryRun, "pages": results}); jerr != nil {
				return jerr
			}
		}
		return err
	}

	if refused > 0 {
		for _, r := range results {
			report(r)
		}
		return finish(fmt.Errorf("%d of %d pages refused; nothing was written", refused, len(results)))
	}
	if *dryRun {
		for _, r := range results {
			report(r)
		}
		return finish(nil)
	}
	for _, r := range results {
		if r.Status == "planned" {
			if err := c.JSON(ctx, http.MethodPatch, "/pages/"+r.ID, nil, pageUpdate(r.file, r.live.Version), nil); err != nil {
				return finish(fmt.Errorf("%s: %w", r.File, err))
			}
			r.Status = "pushed"
		}
		// The file becomes what a pull would write now, so that the next
		// push starts from this version. A file that already is at the
		// server's version and changes nothing is left alone.
		if r.Status == "pushed" || r.file.Page.Version != r.live.Version {
			p, err := c.getPage(ctx, r.ID)
			if err != nil {
				return finish(fmt.Errorf("%s: written to the server, but the file is not updated: %w", r.File, err))
			}
			r.Version, names[r.ID] = p.Version, p.Name
			if err := writePageFile(r.File, pageFileOf(base, p, names)); err != nil {
				return finish(fmt.Errorf("%s: written to the server, but the file is not updated: %w", r.File, err))
			}
		}
		report(r)
	}
	return finish(nil)
}
