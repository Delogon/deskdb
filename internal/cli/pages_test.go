package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

func TestPageSlugIsASafeFileName(t *testing.T) {
	for name, want := range map[string]string{
		"My tasks":         "my-tasks",
		"../../etc/passwd": "etc-passwd",
		`..\..\x`:          "x",
		".hidden":          "hidden",
		"-rf":              "rf",
		"a\x00b\nc":        "a-b-c",
		"Aufträge 2026":    "aufträge-2026",
		"CON":              "con-page",
		"com1":             "com1-page",
		"///":              "page",
		"":                 "page",
	} {
		if got := pageSlug(name); got != want {
			t.Errorf("pageSlug(%q) = %q, want %q", name, got, want)
		}
	}
	if got := pageSlug(strings.Repeat("ü", 500)); len(got) > maxSlugBytes || len(got) == 0 {
		t.Errorf("a long name gives %d bytes", len(got))
	}
}

func TestPagePathKeepsItsFileAndOverwritesNoOther(t *testing.T) {
	dir := t.TempDir()
	base := api.Base{ID: uuid.New(), Name: "B"}
	page := func(name string) serverPage {
		return serverPage{ID: uuid.New(), Name: name, Version: 1, CanEdit: true,
			Document: json.RawMessage(`{"version":1,"blocks":[]}`)}
	}
	write := func(p serverPage) string {
		t.Helper()
		path, err := pagePathIn(dir, p)
		if err != nil {
			t.Fatal(err)
		}
		if err := writePageFile(path, pageFileOf(base, p, nil)); err != nil {
			t.Fatal(err)
		}
		return path
	}
	first, second := page("Tasks"), page("tasks")
	a, b := write(first), write(second)
	if filepath.Base(a) != "tasks.page.json" || a == b {
		t.Fatalf("files %s and %s", a, b)
	}
	first.Name = "Renamed"
	if got := write(first); got != a {
		t.Errorf("a renamed page moved from %s to %s", a, got)
	}
	// A file that is no page file stays as it is.
	other := filepath.Join(dir, "notes.page.json")
	if err := os.WriteFile(other, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := write(page("Notes")); got == other {
		t.Error("an unrelated file was overwritten")
	}
	if data, _ := os.ReadFile(other); string(data) != "mine" {
		t.Errorf("notes.page.json is now %q", data)
	}
}

func TestParsePageFile(t *testing.T) {
	ok := `{"version":1,"base":{"id":"b"},"page":{"id":"` + uuid.NewString() + `","version":2},"document":{"version":1,"blocks":[]}}`
	f, err := ParsePageFile([]byte(ok))
	if err != nil || f.Page.Version != 2 {
		t.Fatal(f, err)
	}
	for name, text := range map[string]string{
		"not JSON":         "nope",
		"newer format":     strings.Replace(ok, `"version":1`, `"version":2`, 1),
		"a schema file":    `{"version":1,"base":{},"tables":[]}`,
		"no version":       `{"page":{}}`,
		"id is a path":     `{"version":1,"page":{"id":"../x"},"document":{}}`,
		"no document":      `{"version":1,"page":{"id":"` + uuid.NewString() + `"}}`,
		"null document":    `{"version":1,"page":{"id":"` + uuid.NewString() + `"},"document":null}`,
		"document is list": `{"version":1,"page":{"id":"` + uuid.NewString() + `"},"document":[]}`,
	} {
		if _, err := ParsePageFile([]byte(text)); err == nil {
			t.Errorf("%s was read", name)
		}
	}
}

func TestDiffPagesMatchesBlocksByID(t *testing.T) {
	before := pageContent{Name: "A", Document: json.RawMessage(`{"version":1,
		"variables":[{"name":"s","type":"text"}],
		"blocks":[
			{"id":"b1","type":"heading","x":0,"y":0,"w":12,"h":1,"props":{"text":"Old"}},
			{"id":"b2","type":"text","x":0,"y":1,"w":6,"h":1,"props":{}}]}`)}
	after := pageContent{Name: "B", Document: json.RawMessage(`{"blocks":[
			{"id":"b3","type":"metric","x":0,"y":2,"w":4,"h":2,"props":{}},
			{"props":{"text":"New"},"id":"b1","type":"heading","x":0,"y":0,"w":6,"h":1}],
		"variables":[{"name":"s","type":"number"}],"version":1}`)}
	var got []string
	for _, c := range diffPages(before, after) {
		got = append(got, c.String())
	}
	want := []string{
		`~ name: "A" -> "B"`,
		`~ variable s (number): type "text" -> "number"`,
		`+ block b3 (metric)`,
		`~ block b1 (heading): props.text "Old" -> "New"; w 12 -> 6`,
		`- block b2 (text)`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if same := diffPages(before, before); len(same) != 0 {
		t.Errorf("a page differs from itself: %v", same)
	}
	two := func(names string) pageContent {
		a, b := names[:1], names[1:]
		return pageContent{Document: json.RawMessage(`{"variables":[{"name":"` + a + `"},{"name":"` + b + `"}],"blocks":[]}`)}
	}
	if changes := diffPages(two("ab"), two("ba")); len(changes) != 1 {
		t.Errorf("reordered variables: %v", changes)
	}
}

func TestPagesWaitOutTheRateLimit(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(body))
		if len(bodies) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "t", "test")
	c.http.Transport = patient{next: c.http.Transport, note: io.Discard}
	if err := c.JSON(context.Background(), http.MethodPatch, "/pages/x", nil, map[string]int{"a": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 || bodies[1] != `{"a":1}` {
		t.Errorf("requests %q", bodies)
	}
}

func TestNamesAreCommentsAndMismatchesAreReported(t *testing.T) {
	field, option, gone := uuid.NewString(), uuid.NewString(), uuid.NewString()
	doc := json.RawMessage(`{"blocks":[{"props":{"fieldId":"` + field + `","values":{"` + option + `":1}}}]}`)
	used := namesUsed(doc, map[string]string{field: "Tasks.State", option: "Tasks.State: Open", gone: "x"})
	if len(used) != 2 || used[field] != "Tasks.State" || used[option] == "" {
		t.Fatalf("names %v", used)
	}
	warnings := nameWarnings(api.Base{Name: "New"}, PageFile{Base: PageFileBase{Name: "Old"}, Names: used},
		map[string]string{field: "Tasks.Status", option: "Tasks.State: Open"})
	if len(warnings) != 2 || !strings.Contains(warnings[1], `"Tasks.Status"`) {
		t.Errorf("warnings %v", warnings)
	}
}
