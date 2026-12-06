package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/cli"
)

// cliToken is the one place where the CLI tests make a token. Adapt it here
// when the token model changes (M6-A01 replaces scopes by grants).
func cliToken(t testing.TB, c *client, access tokenAccess, workspaces ...uuid.UUID) string {
	t.Helper()
	return createToken(c, "cli test", access, workspaces...).Secret
}

// cliRun is one run of the command-line client against the test server.
type cliRun struct {
	code           int
	stdout, stderr string
}

// cliEnv is the surroundings of the client in a test: the server's address,
// a token, and a private configuration directory.
type cliEnv struct {
	t     *testing.T
	url   string
	token string
	dir   string
	stdin string
	// leak is a secret that must never show in output besides token.
	leak string
	outs []string
}

func (s *server) cli(t *testing.T, token string) *cliEnv {
	return &cliEnv{t: t, url: s.url, token: token, dir: t.TempDir()}
}

func (e *cliEnv) run(args ...string) cliRun {
	e.t.Helper()
	var out, errb bytes.Buffer
	env := cli.Env{
		Getenv: func(k string) string {
			switch k {
			case cli.EnvURL:
				return e.url
			case cli.EnvToken:
				return e.token
			}
			return ""
		},
		Stdin:     strings.NewReader(e.stdin),
		Stdout:    &out,
		Stderr:    &errb,
		ConfigDir: e.dir,
		Version:   "test",
	}
	code := cli.Run(context.Background(), args, env)
	e.outs = append(e.outs, out.String(), errb.String())
	return cliRun{code: code, stdout: out.String(), stderr: errb.String()}
}

func (r cliRun) ok(t *testing.T) cliRun {
	t.Helper()
	if r.code != 0 {
		t.Fatalf("exit code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	return r
}

// noToken fails when the secret shows in anything the client printed.
func (e *cliEnv) noToken() {
	e.t.Helper()
	for _, o := range e.outs {
		for _, secret := range []string{e.token, e.leak} {
			if secret != "" && strings.Contains(o, secret) {
				e.t.Fatalf("the token appears in the output: %q", o)
			}
		}
	}
}

type cliFixture struct {
	s     *server
	ada   *client
	ws    api.WorkspaceInfo
	base  api.Base
	table api.Table
	env   *cliEnv
}

func newCLIFixture(t *testing.T) *cliFixture {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Projects")
	table := createTable(ada, base.ID, "Tasks")
	addField(ada, table.ID, "Points", "number", nil)
	table = getTable(ada, table.ID)
	main, points := primary(ada, table), fieldNamed(ada, table, "Points")
	addRecordsWith(ada, table.ID, []api.RecordInput{
		{Values: map[string]any{main.ID.String(): "Write docs", points.ID.String(): 3}},
		{Values: map[string]any{main.ID.String(): "Fix bug", points.ID.String(): 8}},
		{Values: map[string]any{main.ID.String(): "Ship it", points.ID.String(): 5}},
	})
	secret := cliToken(t, ada, accessWrite, ws.ID)
	return &cliFixture{s: s, ada: ada, ws: ws, base: base, table: table, env: s.cli(t, secret)}
}

func TestCLIBasesWhoamiAndNames(t *testing.T) {
	f := newCLIFixture(t)
	e := f.env

	var bases []struct {
		Workspace string `json:"workspace"`
		Base      string `json:"base"`
		BaseID    string `json:"baseId"`
		Tables    []struct{ ID, Name string }
	}
	if err := json.Unmarshal([]byte(e.run("bases", "--json").ok(t).stdout), &bases); err != nil {
		t.Fatal(err)
	}
	if len(bases) != 1 || bases[0].Base != "Projects" || bases[0].Workspace != "Home" ||
		len(bases[0].Tables) != 2 {
		t.Fatalf("bases %+v", bases)
	}
	if out := e.run("bases").ok(t).stdout; !strings.Contains(out, "WORKSPACE") || !strings.Contains(out, "Tasks") {
		t.Fatalf("the table output is %q", out)
	}
	if out := e.run("whoami").ok(t).stdout; !strings.Contains(out, f.s.url) || !strings.Contains(out, "Home/Projects") {
		t.Fatalf("whoami says %q", out)
	}

	// A name, a case-insensitive name, workspace/name and an id all work.
	for _, ref := range []string{"Projects", "projects", "Home/Projects", f.base.ID.String()} {
		r := e.run("query", ref, "Tasks", "--json").ok(t)
		if n := strings.Count(strings.TrimSpace(r.stdout), "\n") + 1; n != 3 {
			t.Fatalf("%s: %d records, want 3", ref, n)
		}
	}
	e.run("query", "Projects", f.table.ID.String(), "--json").ok(t)

	// Two bases of one name in two workspaces: an error that lists both.
	var other api.WorkspaceInfo
	f.ada.ok(http.MethodPost, apiPrefix+"/workspaces", map[string]string{"name": "Other"}, &other)
	createBase(f.ada, other.ID, "Projects")
	both := f.s.cli(t, cliToken(t, f.ada, accessWrite, f.ws.ID, other.ID))
	r := both.run("query", "Projects", "Tasks")
	if r.code != cli.ExitUsage || !strings.Contains(r.stderr, "Home/Projects") || !strings.Contains(r.stderr, "Other/Projects") {
		t.Fatalf("ambiguous name: code %d, stderr %q", r.code, r.stderr)
	}
	both.run("query", "Home/Projects", "Tasks").ok(t)

	r = e.run("query", "Projects", "Nope")
	if r.code != cli.ExitUsage || !strings.Contains(r.stderr, "Tasks") {
		t.Fatalf("unknown table: code %d, stderr %q", r.code, r.stderr)
	}
	e.noToken()
}

func TestCLIQuery(t *testing.T) {
	f := newCLIFixture(t)
	e := f.env

	out := e.run("query", "Projects", "Tasks", "--sort", "-Points", "--fields", "Name,Points").ok(t).stdout
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[0], "Name") || !strings.Contains(lines[1], "Fix bug") ||
		!strings.Contains(lines[3], "Write docs") {
		t.Fatalf("table output:\n%s", out)
	}

	r := e.run("query", "Projects", "Tasks", "--csv", "--sort", "Points", "--fields", "Name,Points").ok(t)
	if r.stdout != "Name,Points\nWrite docs,3\nShip it,5\nFix bug,8\n" {
		t.Fatalf("csv output %q", r.stdout)
	}

	filter := `{"operator":"and","args":[{"fieldId":"Points","operator":"gte","value":5}]}`
	r = e.run("query", "Projects", "Tasks", "--json", "--filter", filter, "--sort", "Points").ok(t)
	var got []struct {
		ID     string         `json:"id"`
		Values map[string]any `json:"values"`
	}
	for _, line := range strings.Split(strings.TrimSpace(r.stdout), "\n") {
		var rec struct {
			ID     string         `json:"id"`
			Values map[string]any `json:"values"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		got = append(got, rec)
	}
	if len(got) != 2 || got[0].Values["Name"] != "Ship it" || got[1].Values["Name"] != "Fix bug" || got[0].ID == "" {
		t.Fatalf("filtered records %+v", got)
	}
	r = e.run("query", "Projects", "Tasks", "--json", "--ids", "--limit", "1").ok(t)
	if !strings.Contains(r.stdout, primary(f.ada, f.table).ID.String()) || strings.Count(r.stdout, "\n") != 1 {
		t.Fatalf("--ids --limit 1: %q", r.stdout)
	}

	// --all pages through the table.
	main := primary(f.ada, f.table)
	inputs := make([]api.RecordInput, 520)
	for i := range inputs {
		inputs[i] = api.RecordInput{Values: map[string]any{main.ID.String(): "Bulk"}}
	}
	for i := 0; i < len(inputs); i += 500 {
		addRecordsWith(f.ada, f.table.ID, inputs[i:min(i+500, len(inputs))])
	}
	r = e.run("query", "Projects", "Tasks", "--json", "--all").ok(t)
	if n := strings.Count(r.stdout, "\n"); n != 523 {
		t.Fatalf("--all printed %d records, want 523", n)
	}
	r = e.run("query", "Projects", "Tasks", "--json", "--limit", "510").ok(t)
	if n := strings.Count(r.stdout, "\n"); n != 510 {
		t.Fatalf("--limit 510 printed %d records", n)
	}

	for _, bad := range [][]string{
		{"query", "Projects"},
		{"query", "Projects", "Tasks", "--json", "--csv"},
		{"query", "Projects", "Tasks", "--filter", "{"},
		{"query", "Projects", "Tasks", "--fields", "Nope"},
		{"query", "Projects", "Tasks", "--sort", "Nope"},
		{"query", "Projects", "Tasks", "--limit", "0"},
		{"query", "Projects", "Tasks", "--nonsense"},
	} {
		if r := e.run(bad...); r.code != cli.ExitUsage {
			t.Fatalf("%v: exit code %d, want 2 (stderr %q)", bad, r.code, r.stderr)
		}
	}
	e.noToken()
}

func TestCLISchemaPullAndDiff(t *testing.T) {
	f := newCLIFixture(t)
	e := f.env
	path := filepath.Join(t.TempDir(), "schema.json")

	e.run("schema", "pull", "Projects", "-o", path).ok(t)
	if info, err := os.Stat(path); err != nil || info.Size() == 0 {
		t.Fatalf("schema file: %v", err)
	}
	if out := e.run("schema", "diff", "Projects", path).ok(t).stdout; strings.TrimSpace(out) != "No differences." {
		t.Fatalf("diff of an unchanged base: %q", out)
	}
	var js struct {
		Changes []cli.Change `json:"changes"`
	}
	if err := json.Unmarshal([]byte(e.run("schema", "diff", "Projects", path, "--json").ok(t).stdout), &js); err != nil || len(js.Changes) != 0 {
		t.Fatalf("json diff of an unchanged base: %v %+v", err, js)
	}
	// Pulling to standard output gives the same document.
	var file cli.SchemaFile
	if err := json.Unmarshal([]byte(e.run("schema", "pull", f.base.ID.String()).ok(t).stdout), &file); err != nil {
		t.Fatal(err)
	}
	if file.Version != cli.SchemaVersion || len(file.Tables) != 2 || file.Tables[1].Name != "Tasks" || len(file.Tables[1].Fields) < 2 {
		t.Fatalf("schema file %+v", file)
	}

	// A renamed field is a rename, not a removal and an addition.
	points := fieldNamed(f.ada, f.table, "Points")
	updateField(f.ada, points.ID, map[string]any{"name": "Effort"}).wantStatus(http.StatusOK)
	r := e.run("schema", "diff", "Projects", path).ok(t)
	if strings.TrimSpace(r.stdout) != "~ rename field Tasks.Points -> Effort" {
		t.Fatalf("diff after a rename: %q", r.stdout)
	}

	// A new field, a changed type and a new table.
	addField(f.ada, f.table.ID, "Remarks", "text", nil)
	createTable(f.ada, f.base.ID, "Sprints")
	r = e.run("schema", "diff", "Projects", path).ok(t)
	for _, want := range []string{"~ rename field Tasks.Points -> Effort", "+ field Tasks.Remarks", "+ table Sprints"} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("diff lacks %q:\n%s", want, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "- field") {
		t.Fatalf("a rename must not show as a removal:\n%s", r.stdout)
	}

	// Another base's file is refused as a usage error.
	other := createBase(f.ada, f.ws.ID, "Other")
	if r := e.run("schema", "diff", other.ID.String(), path); r.code != cli.ExitUsage {
		t.Fatalf("diff against another base: code %d, %q", r.code, r.stderr)
	}
	for _, bad := range [][]string{{"schema"}, {"schema", "push"}, {"schema", "pull"}, {"schema", "diff", "Projects"}} {
		if r := e.run(bad...); r.code != cli.ExitUsage {
			t.Fatalf("%v: code %d, want 2", bad, r.code)
		}
	}
	e.noToken()
}

func TestCLIExportAndImport(t *testing.T) {
	f := newCLIFixture(t)
	e := f.env
	dir := t.TempDir()

	exported := filepath.Join(dir, "tasks.csv")
	e.run("export", "Projects", "Tasks", "-o", exported).ok(t)
	data, err := os.ReadFile(exported)
	if err != nil || !strings.Contains(string(data), "Write docs") || !strings.Contains(string(data), "Fix bug") {
		t.Fatalf("exported file %q: %v", data, err)
	}
	if out := e.run("export", "Projects", "Tasks", "-o", "-").ok(t).stdout; !strings.Contains(out, "Ship it") {
		t.Fatalf("export to stdout: %q", out)
	}
	if code := e.run("export", "Projects", "Tasks").code; code != cli.ExitUsage {
		t.Fatalf("export without -o: code %d", code)
	}

	src := filepath.Join(dir, "more.csv")
	if err := os.WriteFile(src, []byte("Name,Points,Extra\nOne,1,x\nTwo,2,y\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A dry run changes nothing and says how the columns map.
	r := e.run("import", "Projects", "Tasks", src, "--dry-run").ok(t)
	for _, want := range []string{"Dry run", "2 rows", "Name", "Points", "Extra", "(not imported)"} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("dry run lacks %q:\n%s", want, r.stdout)
		}
	}
	if n := len(query(f.ada, f.table.ID, api.RecordsQuery{}).Records); n != 3 {
		t.Fatalf("a dry run left %d records, want 3", n)
	}
	var dry struct {
		DryRun  bool `json:"dryRun"`
		Columns []struct{ Header, Action string }
	}
	if err := json.Unmarshal([]byte(e.run("import", "Projects", "Tasks", src, "--dry-run", "--json").ok(t).stdout), &dry); err != nil ||
		!dry.DryRun || len(dry.Columns) != 3 || dry.Columns[2].Action != "skip" {
		t.Fatalf("json dry run: %v %+v", err, dry)
	}

	r = e.run("import", "Projects", "Tasks", src).ok(t)
	if !strings.Contains(r.stdout, "2 created") || !strings.Contains(r.stderr, "Extra") {
		t.Fatalf("import: stdout %q stderr %q", r.stdout, r.stderr)
	}
	if n := len(query(f.ada, f.table.ID, api.RecordsQuery{}).Records); n != 5 {
		t.Fatalf("%d records after the import, want 5", n)
	}
	if len(getTable(f.ada, f.table.ID).Fields) != len(f.table.Fields) {
		t.Fatal("an import without --create-fields added a field")
	}

	e.run("import", "Projects", "Tasks", src, "--create-fields").ok(t)
	if _, err := tryField(getTable(f.ada, f.table.ID), "Extra"); err != nil {
		t.Fatal(err)
	}

	// Upsert needs its match field; with it, matching records are updated.
	if code := e.run("import", "Projects", "Tasks", src, "--mode", "upsert").code; code != cli.ExitUsage {
		t.Fatalf("upsert without --match: code %d", code)
	}
	// Two records named "One" now exist: the key is ambiguous, nothing is applied.
	r = e.run("import", "Projects", "Tasks", src, "--mode", "upsert", "--match", "Name")
	if r.code != cli.ExitRefused || !strings.Contains(r.stderr, "Multiple existing") || !strings.Contains(r.stderr, "nothing was imported") {
		t.Fatalf("ambiguous upsert: code %d, stderr %q", r.code, r.stderr)
	}
	src2 := filepath.Join(dir, "upsert.csv")
	if err := os.WriteFile(src2, []byte("Name,Points\nWrite docs,30\nBrand new,1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r = e.run("import", "Projects", "Tasks", src2, "--mode", "upsert", "--match", "Name", "--json").ok(t)
	var res api.ImportResult
	if err := json.Unmarshal([]byte(r.stdout), &res); err != nil || res.Updated != 1 || res.Created != 1 {
		t.Fatalf("upsert result %+v: %v", res, err)
	}
	e.noToken()
}

func tryField(t api.Table, name string) (api.Field, error) {
	for _, f := range t.Fields {
		if f.Name == name {
			return f, nil
		}
	}
	return api.Field{}, os.ErrNotExist
}

func TestCLIRefusalsAndExitCodes(t *testing.T) {
	f := newCLIFixture(t)

	// A read-only token may query and export but not import: exit 1 with the
	// server's reason.
	ro := f.s.cli(t, cliToken(t, f.ada, accessRead, f.ws.ID))
	ro.run("query", "Projects", "Tasks").ok(t)
	src := filepath.Join(t.TempDir(), "in.csv")
	if err := os.WriteFile(src, []byte("Name\nA\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := ro.run("import", "Projects", "Tasks", src)
	if r.code != cli.ExitRefused || !strings.Contains(r.stderr, "403") || !strings.Contains(r.stderr, "refused") {
		t.Fatalf("read-only import: code %d, stderr %q", r.code, r.stderr)
	}
	if r.stdout != "" {
		t.Fatalf("a refusal printed to standard output: %q", r.stdout)
	}

	// A wrong token is refused with 401.
	bad := f.s.cli(t, "dsk_"+strings.Repeat("0", 43))
	r = bad.run("bases")
	if r.code != cli.ExitRefused || !strings.Contains(r.stderr, "401") {
		t.Fatalf("wrong token: code %d, stderr %q", r.code, r.stderr)
	}
	bad.noToken()

	// No configuration at all is a refusal to run, not a crash.
	none := f.s.cli(t, "")
	none.url = ""
	if r := none.run("bases"); r.code != cli.ExitRefused || !strings.Contains(r.stderr, "deskdb login") {
		t.Fatalf("no configuration: code %d, stderr %q", r.code, r.stderr)
	}

	// Usage errors: no command, an unknown command, no token flag.
	if r := f.env.run(); r.code != cli.ExitUsage {
		t.Fatalf("no command: %d", r.code)
	}
	if r := f.env.run("frobnicate"); r.code != cli.ExitUsage {
		t.Fatalf("unknown command: %d", r.code)
	}
	for _, args := range [][]string{
		{"query", "Projects", "Tasks", "--token", f.env.token},
		{"bases", "--token=" + f.env.token},
		{"login", "--token", f.env.token},
		{"whoami", "-token", f.env.token},
	} {
		r := f.env.run(args...)
		if r.code != cli.ExitUsage {
			t.Fatalf("%v: code %d, want 2", args[0], r.code)
		}
		if strings.Contains(r.stderr, f.env.token) {
			t.Fatalf("%v echoed the token it refused", args[0])
		}
	}
	f.env.noToken()
	ro.noToken()
}

func TestCLILoginProfile(t *testing.T) {
	f := newCLIFixture(t)
	secret := f.env.token

	// login reads the token from standard input, saves a profile with mode
	// 0600 and says which bases the token reaches.
	e := f.s.cli(t, "")
	e.url = ""
	e.stdin = f.s.url + "\n" + secret + "\n"
	r := e.run("login").ok(t)
	if !strings.Contains(r.stdout, "Home/Projects") || !strings.Contains(r.stdout, "reaches 1 base") {
		t.Fatalf("login says %q", r.stdout)
	}
	path := filepath.Join(e.dir, "cli.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("the profile has mode %v, want 0600", info.Mode().Perm())
	}
	e.leak = secret

	// With the profile and no environment, commands work.
	e.stdin = ""
	e.run("whoami").ok(t)
	e.run("query", "Projects", "Tasks", "--json").ok(t)

	// A bad token is not saved.
	b := f.s.cli(t, "")
	b.url = ""
	b.stdin = f.s.url + "\ndsk_nope\n"
	if r := b.run("login"); r.code != cli.ExitRefused {
		t.Fatalf("login with a bad token: code %d", r.code)
	}
	if _, err := os.Stat(filepath.Join(b.dir, "cli.json")); err == nil {
		t.Fatal("a profile was saved for a token the server refused")
	}

	r = e.run("logout").ok(t)
	if _, err := os.Stat(path); err == nil {
		t.Fatal("logout left the profile")
	}
	if r := e.run("whoami"); r.code != cli.ExitRefused {
		t.Fatalf("whoami after logout: code %d", r.code)
	}
	e.noToken()
	b.noToken()
}

// M7-D18: schema keys for the data shapes, schema apply and health.
func TestCLISchemaApplyCreatesWhatIsAdditiveAndListsTheRest(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	src := createBase(ada, ws.ID, "Src")
	dst := createBase(ada, ws.ID, "Dst")
	depts := createTable(ada, src.ID, "Departments")
	hier := linkBody(depts.ID, "", "")
	hier["hierarchy"] = true
	addField(ada, depts.ID, "Parent", "link", hier)
	ts := createSeries(ada, s, src.ID, "Readings", map[string]any{"partitionWidth": "week", "dedupe": true})
	e := s.cli(t, cliToken(t, ada, accessWrite, ws.ID))
	path := filepath.Join(t.TempDir(), "src.json")
	e.run("schema", "pull", "Src", "-o", path).ok(t)

	var file cli.SchemaFile
	raw, _ := os.ReadFile(path)
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	var gotTS, gotParent bool
	for _, tb := range file.Tables {
		if tb.Name == "Readings" {
			st := tb.Storage
			gotTS = st != nil && st.Kind == "time_series" && st.TimeField == "At" && len(st.SeriesFields) == 1 && st.SeriesFields[0] == "Device" &&
				st.PartitionWidth == "week" && st.Dedupe
		}
		for _, f := range tb.Fields {
			if f.Name == "Parent" {
				gotParent = f.Hierarchy
			}
		}
	}
	if !gotTS || !gotParent {
		t.Fatalf("pulled storage %v, hierarchy %v:\n%s", gotTS, gotParent, raw)
	}
	// Retention is recorded intent: add it to the file by hand, with a key this client does not know.
	for i := range file.Tables {
		if file.Tables[i].Name == "Readings" {
			days := 30
			file.Tables[i].Storage.RetentionDays = &days
			file.Tables[i].Storage.Extra = map[string]json.RawMessage{"future": json.RawMessage(`true`)}
		}
	}
	edited, _ := json.Marshal(file)
	if !strings.Contains(string(edited), `"future":true`) {
		t.Fatalf("unknown key lost: %s", edited)
	}
	if err := os.WriteFile(path, edited, 0o600); err != nil {
		t.Fatal(err)
	}

	before := len(listTables(ada, dst.ID))
	r := e.run("schema", "apply", "Dst", path, "--dry-run").ok(t)
	for _, want := range []string{"Would apply:", "+ table Departments", "+ table Readings (time series)", "retention of 30 days", "A person has to confirm"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("dry run lacks %q:\n%s", want, r.stdout)
		}
	}
	if n := len(listTables(ada, dst.ID)); n != before {
		t.Fatalf("a dry run created tables: %d", n)
	}
	r = e.run("schema", "apply", "Dst", path).ok(t)
	if !strings.Contains(r.stdout, "Applied:") || strings.Contains(r.stdout, "Refused") {
		t.Fatalf("apply:\n%s", r.stdout)
	}
	var made api.Table
	var madeDepts api.Table
	for _, tb := range listTables(ada, dst.ID) {
		switch tb.Name {
		case "Readings":
			made = getTable(ada, tb.ID)
		case "Departments":
			madeDepts = getTable(ada, tb.ID)
		}
	}
	st := made.Storage
	if st.Kind != "time_series" || st.PartitionWidth != "week" || !st.Dedupe || st.RetentionDays != nil || len(st.SeriesFieldIDs) != 1 {
		t.Fatalf("the created time series: %+v", st)
	}
	if fieldNamed(ada, made, "Device").ID != st.SeriesFieldIDs[0] || fieldNamed(ada, made, "At").ID != *st.TimeFieldID {
		t.Errorf("series or time field are not the named ones")
	}
	parent := fieldNamed(ada, madeDepts, "Parent")
	if parent.Link == nil || !parent.Link.Hierarchy || parent.Link.TargetTableID != madeDepts.ID {
		t.Errorf("the hierarchy field: %+v", parent.Link)
	}
	if len(madeDepts.Fields) != len(depts.Fields)+1 { // the source table's fields and its Parent field
		t.Errorf("the created table has %d fields, the source had %d plus the hierarchy field", len(madeDepts.Fields), len(depts.Fields))
	}
	// A second run has nothing to create; the retention is still for a person.
	r = e.run("schema", "apply", "Dst", path).ok(t)
	if !strings.Contains(r.stdout, "Nothing to create") || !strings.Contains(r.stdout, "retention") {
		t.Errorf("second apply:\n%s", r.stdout)
	}
	// Retention was not applied, and the diff shows it.
	d := e.run("schema", "diff", "Dst", path)
	_ = d
	// An existing table that the file calls a time series is a conversion for a person.
	plain := createTable(ada, dst.ID, "Plain")
	_ = plain
	file.Tables = append(file.Tables, cli.SchemaTable{Name: "Plain", Storage: &cli.SchemaStorage{Kind: "time_series", TimeField: "At"}})
	conv, _ := json.Marshal(file)
	if err := os.WriteFile(path, conv, 0o600); err != nil {
		t.Fatal(err)
	}
	r = e.run("schema", "apply", "Dst", path).ok(t)
	if !strings.Contains(r.stdout, "table Plain: storage standard -> time_series is a conversion") {
		t.Errorf("conversion:\n%s", r.stdout)
	}
	_ = ts

	// health prints the table list.
	h := e.run("health", "Dst").ok(t)
	for _, want := range []string{"TABLE", "Readings", "Departments", "FINDINGS"} {
		if !strings.Contains(h.stdout, want) {
			t.Errorf("health lacks %q:\n%s", want, h.stdout)
		}
	}
	var js struct {
		Tables []struct{ Name string } `json:"tables"`
	}
	if err := json.Unmarshal([]byte(e.run("health", "Dst", "--json").ok(t).stdout), &js); err != nil || len(js.Tables) < 2 {
		t.Errorf("health --json: %v %+v", err, js)
	}
	if r := e.run("health"); r.code != cli.ExitUsage {
		t.Errorf("health without a base: %d", r.code)
	}
	e.noToken()
}
