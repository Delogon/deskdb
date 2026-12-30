package integration

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/cli"
	"github.com/Delogon/deskdb/internal/pages"
)

// "deskdb pages" (M8-P15).

func readPageJSON(t *testing.T, path string) cli.PageFile {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := cli.ParsePageFile(data)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// editFile replaces text in a file and fails when it is not there.
func editFile(t *testing.T, path, old, new string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		t.Fatalf("%s does not contain %q:\n%s", path, old, data)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), old, new, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCLIPagesRoundTrip(t *testing.T) {
	f := newCLIFixture(t)
	e := f.env
	points := fieldNamed(f.ada, f.table, "Points")
	list := pageBlock("b2", "list", 1, map[string]any{"tableId": f.table.ID, "fieldIds": []uuid.UUID{points.ID}})
	list.H = 4
	page := createPage(f.ada, f.base.ID, "../My tasks", heading("b1", 0, "Old title"), list)
	other := createPage(f.ada, f.base.ID, "Other")
	dir := filepath.Join(t.TempDir(), "pages")

	if out := e.run("pages", "list", "Projects").ok(t).stdout; !strings.Contains(out, page.ID.String()) || !strings.Contains(out, "Other") {
		t.Fatalf("list %q", out)
	}
	e.run("pages", "pull", "Projects", "-o", dir).ok(t)
	path := filepath.Join(dir, "my-tasks.page.json")
	file := readPageJSON(t, path)
	if file.Page.ID != page.ID.String() || file.Page.Version != 1 || file.Page.ReadOnly ||
		file.Names[f.table.ID.String()] != "Tasks" || file.Names[points.ID.String()] != "Tasks.Points" {
		t.Fatalf("file %+v", file)
	}
	diff := func() string { return e.run("pages", "diff", "Projects", dir).ok(t).stdout }
	if out := diff(); out != "No differences.\n" {
		t.Fatalf("diff after pull: %q", out)
	}

	// Edit, dry run, push, diff empty.
	editFile(t, path, `"Old title"`, `"New title"`)
	if out := diff(); !strings.Contains(out, `~ block b1 (heading): props.text "New title" -> "Old title"`) {
		t.Fatalf("diff after the edit: %q", out)
	}
	before, _ := os.ReadFile(path)
	out := e.run("pages", "push", "Projects", dir, "--dry-run").ok(t).stdout
	if !strings.Contains(out, "would push over version 1") || !strings.Contains(out, `change block b1 (heading): props.text "Old title" -> "New title"`) ||
		!strings.Contains(out, "other.page.json (Other): no changes") {
		t.Fatalf("dry run %q", out)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) || getPage(f.ada, page.ID).Version != 1 {
		t.Fatal("a dry run wrote something")
	}
	if out := e.run("pages", "push", "Projects", dir).ok(t).stdout; !strings.Contains(out, "pushed, now version 2") {
		t.Fatalf("push %q", out)
	}
	if got := getPage(f.ada, page.ID); got.Version != 2 || !strings.Contains(string(got.Document.Blocks[0].Props), "New title") {
		t.Fatalf("page %+v", got)
	}
	if out := diff(); out != "No differences.\n" {
		t.Fatalf("diff after push: %q", out)
	}
	if v := readPageJSON(t, path).Page.Version; v != 2 {
		t.Fatalf("the file has version %d", v)
	}
	var versions pages.VersionList
	f.ada.ok(http.MethodGet, pagePath(page.ID)+"/versions", nil, &versions)
	// A token's write is "api"; the command line has no source of its own.
	if versions.Versions[0].Source != "api" {
		t.Errorf("source %q", versions.Versions[0].Source)
	}

	// Problems of the dry run are shown, and nothing is written, also not the
	// good file next to the bad one.
	editFile(t, path, `"New title"`, `"Third title"`)
	otherPath := filepath.Join(dir, "other.page.json")
	editFile(t, otherPath, `"name": "Other"`, `"name": "Another"`)
	editFile(t, path, `"tableId": "`+f.table.ID.String(), `"tableId": "`+uuid.NewString())
	r := e.run("pages", "push", "Projects", dir)
	if r.code != 1 || !strings.Contains(r.stderr, "refused") || !strings.Contains(r.stderr, "b2") || !strings.Contains(r.stderr, "nothing was written") {
		t.Fatalf("push with a problem: %d %q %q", r.code, r.stdout, r.stderr)
	}
	if getPage(f.ada, page.ID).Version != 2 || getPage(f.ada, other.ID).Name != "Other" {
		t.Fatal("a refused push wrote something")
	}

	// A change on the server since the pull.
	e.run("pages", "pull", "Projects", "-o", dir).ok(t)
	patchPage(f.ada, page.ID, map[string]any{"name": "Server name"})
	editFile(t, path, `"New title"`, `"Third title"`)
	r = e.run("pages", "push", "Projects", path)
	if r.code != 1 || !strings.Contains(r.stderr, "version 3") || !strings.Contains(r.stderr, "version 2") || !strings.Contains(r.stderr, "--force") {
		t.Fatalf("push over a newer version: %d %q", r.code, r.stderr)
	}
	e.run("pages", "push", "Projects", path, "--force").ok(t)
	if got := getPage(f.ada, page.ID); got.Version != 4 || got.Name != "../My tasks" {
		t.Fatalf("after --force: %+v", got)
	}

	// A renamed field: the name in the file is only a comment.
	f.ada.ok(http.MethodPatch, url("fields", points.ID.String()), map[string]any{"name": "Effort"}, nil)
	r = e.run("pages", "push", "Projects", path, "--dry-run").ok(t)
	if !strings.Contains(r.stderr, `"Tasks.Points", it is "Tasks.Effort" now`) || !strings.Contains(r.stdout, "no changes") {
		t.Fatalf("after a rename: %q %q", r.stdout, r.stderr)
	}

	// A page that is gone.
	if res := f.ada.send(http.MethodDelete, pagePath(other.ID), nil); res.status != http.StatusNoContent {
		t.Fatalf("delete: %d", res.status)
	}
	r = e.run("pages", "push", "Projects", otherPath)
	if r.code != 1 || !strings.Contains(r.stderr, "not in the base any more") {
		t.Fatalf("push of a deleted page: %d %q", r.code, r.stderr)
	}
	createPage(f.ada, f.base.ID, "Fresh")
	if out := diff(); !strings.Contains(out, "- page Another") && !strings.Contains(out, "- page Other") || !strings.Contains(out, "+ page Fresh") {
		t.Fatalf("diff of a directory: %q", out)
	}

	// Another base.
	createBase(f.ada, f.ws.ID, "Elsewhere")
	for _, sub := range []string{"push", "diff"} {
		r = e.run("pages", sub, "Elsewhere", path)
		if r.code != 2 || !strings.Contains(r.stderr, "was pulled from the base") {
			t.Fatalf("%s into another base: %d %q", sub, r.code, r.stderr)
		}
	}
	// Also when the file claims to be of that base.
	var bases []struct{ Base, BaseID string }
	if err := json.Unmarshal([]byte(e.run("bases", "--json").ok(t).stdout), &bases); err != nil {
		t.Fatal(err)
	}
	for _, b := range bases {
		if b.Base == "Elsewhere" {
			editFile(t, path, f.base.ID.String(), b.BaseID)
		}
	}
	editFile(t, path, `"Third title"`, `"Fourth title"`)
	r = e.run("pages", "push", "Elsewhere", path)
	if r.code != 1 || !strings.Contains(r.stderr, "the page is in another base") {
		t.Fatalf("push of another base's page: %d %q", r.code, r.stderr)
	}

	// Somebody who may not change the page pulls a marked file.
	reader := f.s.cli(t, cliToken(t, f.ada, accessRead, f.ws.ID))
	readDir := t.TempDir()
	reader.run("pages", "pull", "Projects", "../My tasks", "-o", readDir).ok(t)
	readPath := filepath.Join(readDir, "my-tasks.page.json")
	if !readPageJSON(t, readPath).Page.ReadOnly {
		t.Fatal("the file of a read token is not marked")
	}
	editFile(t, readPath, `"Third title"`, `"Fifth title"`)
	r = e.run("pages", "push", "Projects", readPath)
	if r.code != 1 || !strings.Contains(r.stderr, "may not change the page") {
		t.Fatalf("push of a read-only file: %d %q", r.code, r.stderr)
	}
	e.noToken()
}
