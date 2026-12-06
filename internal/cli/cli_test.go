package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestClientSendsAgentAndBearerOnEveryRequest(t *testing.T) {
	var seen []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Clone())
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	var out bytes.Buffer
	code := Run(context.Background(), []string{"bases"}, Env{
		Getenv: func(k string) string {
			return map[string]string{EnvURL: srv.URL, EnvToken: "dsk_secret"}[k]
		},
		Stdout: &out, Stderr: &out, ConfigDir: t.TempDir(), Version: "1.2.3",
	})
	if code != 0 || len(seen) == 0 {
		t.Fatalf("code %d, %d requests: %s", code, len(seen), out.String())
	}
	for _, h := range seen {
		if h.Get("User-Agent") != "deskdb-cli/1.2.3" || h.Get("Authorization") != "Bearer dsk_secret" {
			t.Fatalf("headers %v", h)
		}
	}
}

func TestProblemTextIsShownAndTokenIsNot(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"title":"Unprocessable Entity","status":422,"detail":"validation failed","errors":[{"message":"too long","location":"body.name"}]}`))
	}))
	defer srv.Close()
	var out, errb bytes.Buffer
	code := Run(context.Background(), []string{"whoami"}, Env{
		Getenv: func(k string) string {
			return map[string]string{EnvURL: srv.URL, EnvToken: "dsk_topsecret"}[k]
		},
		Stdout: &out, Stderr: &errb, ConfigDir: t.TempDir(),
	})
	if code != ExitRefused || !strings.Contains(errb.String(), "422") ||
		!strings.Contains(errb.String(), "validation failed") || !strings.Contains(errb.String(), "body.name: too long") {
		t.Fatalf("code %d, stderr %q", code, errb.String())
	}
	if strings.Contains(errb.String()+out.String(), "dsk_topsecret") {
		t.Fatal("the token is in the output")
	}
}

func TestUnreachableServerIsARefusalWithoutTheToken(t *testing.T) {
	var errb bytes.Buffer
	code := Run(context.Background(), []string{"bases"}, Env{
		Getenv: func(k string) string {
			return map[string]string{EnvURL: "http://127.0.0.1:1", EnvToken: "dsk_topsecret"}[k]
		},
		Stderr: &errb, ConfigDir: t.TempDir(),
	})
	if code != ExitRefused || !strings.Contains(errb.String(), "cannot reach") || strings.Contains(errb.String(), "dsk_topsecret") {
		t.Fatalf("code %d, stderr %q", code, errb.String())
	}
}

func TestConfigEnvironmentWinsOverProfileAndTokenFile(t *testing.T) {
	dir := t.TempDir()
	env := Env{ConfigDir: dir, Getenv: func(string) string { return "" }}
	if err := env.saveProfile(Profile{URL: "https://saved.example.org/api/v1/", Token: "dsk_saved"}); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, "cli.json"))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("profile mode: %v %v", info, err)
		}
	}
	p, err := env.resolveConfig()
	if err != nil || p.URL != "https://saved.example.org" || p.Token != "dsk_saved" {
		t.Fatalf("saved profile: %+v %v", p, err)
	}

	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("dsk_file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env.Getenv = func(k string) string { return map[string]string{EnvTokenFile: tokenFile, EnvURL: "db.example.org"}[k] }
	p, err = env.resolveConfig()
	if err != nil || p.URL != "https://db.example.org" || p.Token != "dsk_file" {
		t.Fatalf("token file: %+v %v", p, err)
	}
	env.Getenv = func(k string) string { return map[string]string{EnvTokenFile: tokenFile, EnvToken: "dsk_env"}[k] }
	if p, _ = env.resolveConfig(); p.Token != "dsk_env" {
		t.Fatalf("DESKDB_TOKEN must win over the file: %+v", p)
	}
}

func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		"db.example.org":               "https://db.example.org",
		"http://localhost:8080/":       "http://localhost:8080",
		"https://x.org/deskdb/api/v1":  "https://x.org/deskdb",
		"https://user:pw@x.org/?a=b#c": "https://x.org",
	} {
		if got, err := normalizeURL(in); err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
	if _, err := normalizeURL("ftp://x.org"); err == nil {
		t.Error("ftp accepted")
	}
	if !plainHTTPRemote("http://db.example.org") || plainHTTPRemote("http://localhost:1") || plainHTTPRemote("https://db.example.org") {
		t.Error("plainHTTPRemote")
	}
}

func TestSchemaKeepsUnknownKeysAndRefusesNewerVersions(t *testing.T) {
	in := `{"version":1,"base":{"id":"b","name":"B","future":1},"storage":{"kind":"x"},"tables":[
	  {"id":"t","name":"T","fields":[{"id":"f","name":"F","type":"text","storageKind":"column"}],"views":[],"x":[1]}]}`
	s, err := ParseSchema([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"future":1`, `"storage":{"kind":"x"}`, `"storageKind":"column"`, `"x":[1]`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("%s lost from %s", want, out)
		}
	}
	// The diff ignores them.
	again, _ := ParseSchema(out)
	s.Tables[0].Fields[0].Extra = extras{"storageKind": json.RawMessage(`"other"`)}
	if ch := DiffSchema(s, again); len(ch) != 0 {
		t.Fatalf("unknown keys show in the diff: %v", ch)
	}
	if _, err := ParseSchema([]byte(`{"version":2,"base":{},"tables":[]}`)); err == nil || !strings.Contains(err.Error(), "version 2") {
		t.Fatalf("newer version: %v", err)
	}
	if _, err := ParseSchema([]byte(`{"tables":[]}`)); err == nil {
		t.Fatal("a file without version was accepted")
	}
}

func TestDiffMatchesByID(t *testing.T) {
	before := SchemaFile{Version: 1, Base: SchemaBase{ID: "b", Name: "B"}, Tables: []SchemaTable{{
		ID: "t", Name: "T",
		Fields: []SchemaField{{ID: "1", Name: "A", Type: "text"}, {ID: "2", Name: "B", Type: "number", Options: map[string]any{"precision": 0.0}}, {ID: "3", Name: "C", Type: "text"}},
		Views:  []SchemaView{{ID: "v", Name: "Grid", Kind: "grid"}},
	}}}
	after := SchemaFile{Version: 1, Base: SchemaBase{ID: "b", Name: "B2"}, Tables: []SchemaTable{{
		ID: "t", Name: "T2",
		Fields: []SchemaField{{ID: "2", Name: "B", Type: "number", Options: map[string]any{"precision": 2.0}}, {ID: "1", Name: "A2", Type: "longText"}, {ID: "4", Name: "D", Type: "text"}},
		Views:  []SchemaView{{ID: "v", Name: "Board", Kind: "kanban"}},
	}}}
	var lines []string
	for _, c := range DiffSchema(before, after) {
		lines = append(lines, c.String())
	}
	got := strings.Join(lines, "\n")
	for _, want := range []string{
		"~ rename base B -> B2", "~ rename table T -> T2", "~ rename field T2.A -> A2", "~ change field T2.A2: type text -> longText",
		"~ change field T2.B: options changed (precision)", "+ field T2.D", "- field T2.C", "~ reorder fields of T2",
		"~ rename view T2.Grid -> Board", "~ change view T2.Board: kind grid -> kanban",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "+ field T2.A2") || strings.Contains(got, "- field T2.A\n") {
		t.Errorf("a rename shows as add/remove:\n%s", got)
	}
}

func TestHelpTextsAreInTheDocs(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "CLI.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range Commands {
		text, ok := HelpText(c)
		if !ok {
			t.Errorf("no help text for %s", c)
			continue
		}
		if !strings.Contains(string(data), text) {
			t.Errorf("docs/CLI.md does not contain the help text of %q word for word", c)
		}
	}
	var out, errb bytes.Buffer
	if code := Run(context.Background(), []string{"help", "query"}, Env{Stdout: &out, Stderr: &errb}); code != 0 || !strings.Contains(out.String(), "--filter") {
		t.Fatalf("help query: %d %q", code, out.String())
	}
	if code := Run(context.Background(), []string{"query", "-h"}, Env{Stdout: &out, Stderr: &errb}); code != 0 {
		t.Fatalf("query -h: %d", code)
	}
	if code := Run(context.Background(), []string{"help", "nope"}, Env{Stdout: &out, Stderr: &errb}); code != ExitUsage {
		t.Fatalf("help nope: %d", code)
	}
}

func TestEveryCommandHasHelpAndASummary(t *testing.T) {
	for _, c := range Commands {
		if _, ok := helpTexts[c]; !ok || summaries[c] == "" {
			t.Errorf("%s lacks a help text or a summary", c)
		}
	}
	if len(Commands) != len(commandOrder) {
		t.Error("Commands and commandOrder differ")
	}
}
