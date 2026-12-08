// Package integration exercises the whole server the way a client sees it:
// through HTTP, against a real PostgreSQL. Each test starts from an empty
// database and its own server.
//
// The tests are skipped unless DESKDB_TEST_DATABASE_URL is set.
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/app"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/secrets/secretstest"
	"github.com/Delogon/deskdb/internal/testutil"
	"github.com/Delogon/deskdb/internal/timeseries/manage"
)

const (
	password    = "correct horse battery staple"
	adminEmail  = "admin@example.org"
	adminName   = "Ada"
	cookieName  = "deskdb_session"
	primaryName = "Name"
)

// server is the whole application in front of the test database.
type server struct {
	t    testing.TB
	pool *pgxpool.Pool
	app  *app.App
	url  string
	// router is the server the application is mounted on.
	router *httpx.Server
	// mailbox holds every e-mail the server enqueued, as sent to a person.
	mailbox *mailbox
}

// capturedMail is one e-mail as it was rendered.
type capturedMail struct {
	To, Template string
	mail.Rendered
}

// mailbox collects the e-mails of a test server. The jobs table keeps the
// text of a message only until the message is delivered, so tests read it
// here.
type mailbox struct {
	mu   sync.Mutex
	sent []capturedMail
}

func (b *mailbox) add(m capturedMail) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sent = append(b.sent, m)
}

// mailsTo returns the e-mails of the template to the address, oldest first.
func (s *server) mailsTo(template, to string) []capturedMail {
	s.mailbox.mu.Lock()
	defer s.mailbox.mu.Unlock()
	var out []capturedMail
	for _, m := range s.mailbox.sent {
		if m.Template == template && m.To == to {
			out = append(out, m)
		}
	}
	return out
}

// mailedLink returns the first match of re in the latest e-mail of the
// template to the address, and how many such e-mails there are.
func (s *server) mailedLink(template, to string, re *regexp.Regexp) (string, int) {
	s.t.Helper()
	mails := s.mailsTo(template, to)
	if len(mails) == 0 {
		return "", 0
	}
	m := re.FindStringSubmatch(mails[len(mails)-1].Text)
	if m == nil {
		return "", len(mails)
	}
	return m[1], len(mails)
}

// relaxAdminSecondFactor switches off the M5-S11 requirement that instance
// admins enrol a second factor, which most tests are not about. The sign-in
// defaults tests turn it back on (requireAdminSecondFactor).
func relaxAdminSecondFactor(t testing.TB, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO deskdb.instance_settings (key, value) VALUES ('security.admin_second_factor', 'false'::jsonb)
		ON CONFLICT (key) DO UPDATE SET value = 'false'::jsonb`); err != nil {
		t.Fatalf("relax the admin second factor: %v", err)
	}
}

// start empties the database and starts a server on it.
func start(t testing.TB) *server {
	return startConfigured(t, nil)
}

func startConfigured(t testing.TB, configure func(*kernel.Config)) *server {
	t.Helper()
	return startWithKeys(t, configure, secretstest.Keyring(t, 7))
}

// startWithKeys starts a server that seals secrets with keys, or without a
// secret key when keys is nil.
func startWithKeys(t testing.TB, configure func(*kernel.Config), keys *secrets.Keyring) *server {
	t.Helper()
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	relaxAdminSecondFactor(t, pool)
	cfg := testutil.Config(t, pool)
	if configure != nil {
		configure(cfg)
	}
	log := testutil.Logger(t)

	a, err := app.New(app.Options{Cfg: cfg, Log: log, Pool: pool, Secrets: keys})
	if err != nil {
		t.Fatalf("build the application: %v", err)
	}
	box := &mailbox{}
	a.Mail.SetTap(func(to string, m mail.Message, r mail.Rendered) {
		box.add(capturedMail{To: to, Template: m.Template, Rendered: r})
	})
	router := httpx.NewServer(cfg, log, "test")
	a.Routes(router)
	ts := httptest.NewServer(router.Build(a.SessionMiddleware()))

	ctx, cancel := context.WithCancel(context.Background())
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	poolsByURL.Store(ts.URL, pool)
	t.Cleanup(func() {
		poolsByURL.Delete(ts.URL)
		cancel()
		a.Close()
		ts.Close()
	})
	return &server{t: t, pool: pool, app: a, url: ts.URL, router: router, mailbox: box}
}

// owner is a pool that connects as deskdb_owner (M5-S09), for the test
// setups that change DeskDB's own tables, which the runtime role cannot.
func (s *server) owner() *pgxpool.Pool { return testutil.OwnerPool(s.t, s.pool) }

// ------------------------------------------------------------- requests

// response is the answer to a request.
type response struct {
	t      testing.TB
	status int
	header http.Header
	body   []byte
}

func (r response) wantStatus(status int) {
	r.t.Helper()
	if r.status != status {
		r.t.Fatalf("status %d, want %d: %s", r.status, status, r.body)
	}
}

// into decodes the JSON body.
func (r response) into(v any) {
	r.t.Helper()
	if err := json.Unmarshal(r.body, v); err != nil {
		r.t.Fatalf("decode %s: %v", r.body, err)
	}
}

// refused asserts an error answer and that it says what it is about. The
// detail or any of its error messages must contain about.
func (r response) refused(status int, about string) {
	r.t.Helper()
	if r.status != status {
		r.t.Fatalf("status %d, want %d: %s", r.status, status, r.body)
	}
	var p struct {
		Title  string `json:"title"`
		Detail string `json:"detail"`
		Errors []struct {
			Message  string `json:"message"`
			Location string `json:"location"`
		} `json:"errors"`
	}
	_ = json.Unmarshal(r.body, &p)
	said := p.Title + " " + p.Detail
	for _, e := range p.Errors {
		said += " " + e.Message + " " + e.Location
	}
	if !strings.Contains(said, about) {
		r.t.Fatalf("the answer says %q, want it to mention %q", strings.TrimSpace(said), about)
	}
	// An error a client can act on is a problem details document.
	if ct := r.header.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		r.t.Fatalf("Content-Type %q, want a problem details document", ct)
	}
}

// poolsByURL maps a test server's URL to its database pool, so that a client
// built anywhere can describe the database when a request fails.
var poolsByURL sync.Map

// logDatabaseActivity logs the sessions of the server's database and the
// locks they hold or wait for. A request that times out is most often stuck
// behind a lock, and this names the session that holds it.
func logDatabaseActivity(t testing.TB, base string) {
	t.Helper()
	p, ok := poolsByURL.Load(base)
	if !ok {
		return
	}
	pool := p.(*pgxpool.Pool)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := pool.Query(ctx, `
		SELECT a.pid, coalesce(a.state, ''), coalesce(a.wait_event_type || ':' || a.wait_event, ''),
		       coalesce(now() - a.xact_start, '0'::interval)::text, pg_blocking_pids(a.pid)::text,
		       coalesce(a.application_name, ''), left(coalesce(a.query, ''), 300),
		       coalesce((SELECT string_agg(l.mode || CASE WHEN l.granted THEN '' ELSE ' (waiting)' END
		                 || ' on ' || coalesce(l.relation::regclass::text, l.locktype), ', ')
		                 FROM pg_locks l WHERE l.pid = a.pid AND l.locktype IN ('relation', 'advisory', 'transactionid')), '')
		FROM pg_stat_activity a
		WHERE a.datname = current_database() AND a.pid <> pg_backend_pid()
		ORDER BY a.xact_start NULLS LAST`)
	if err != nil {
		t.Logf("database activity: %v", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var pid int
		var state, wait, age, blockedBy, app, query, locks string
		if err := rows.Scan(&pid, &state, &wait, &age, &blockedBy, &app, &query, &locks); err != nil {
			t.Logf("database activity: %v", err)
			return
		}
		t.Logf("pid %d %s wait=%s xact=%s blocked by %s app=%q locks=[%s] query=%q",
			pid, state, wait, age, blockedBy, app, locks, query)
	}
	if err := rows.Err(); err != nil {
		t.Logf("database activity: %v", err)
	}
}

// client is one browser: it keeps the cookies it is given.
type client struct {
	t    testing.TB
	base string
	http *http.Client
}

func (s *server) browser() *client {
	s.t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		s.t.Fatal(err)
	}
	return &client{t: s.t, base: s.url, http: &http.Client{Jar: jar, Timeout: 20 * time.Second}}
}

// send makes a request with a JSON body, unless body is nil. It carries the
// headers a browser sends from the web app's own origin.
func (c *client) send(method, path string, body any) response {
	c.t.Helper()
	return c.sendWith(method, path, body, http.Header{
		"Origin":         {testutil.PublicOrigin},
		"Sec-Fetch-Site": {"same-origin"},
	})
}

// sendWith is send with the request headers of the caller's choosing.
func (c *client) sendWith(method, path string, body any, headers http.Header) response {
	c.t.Helper()
	var in io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			c.t.Fatalf("encode the body of %s %s: %v", method, path, err)
		}
		in = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, c.base+path, in)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header = headers
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		logDatabaseActivity(c.t, c.base)
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatalf("%s %s: read the answer: %v", method, path, err)
	}
	return response{t: c.t, status: resp.StatusCode, header: resp.Header, body: data}
}

// ok is send for a request that must succeed. The body is decoded into out
// when it is not nil.
func (c *client) ok(method, path string, body, out any) response {
	c.t.Helper()
	r := c.send(method, path, body)
	if r.status < 200 || r.status > 299 {
		c.t.Fatalf("%s %s: status %d, want success: %s", method, path, r.status, r.body)
	}
	if out != nil {
		r.into(out)
	}
	return r
}

// -------------------------------------------------------------- accounts

// setupToken is the token the server log shows while nobody has an account.
func (s *server) setupToken() string {
	s.t.Helper()
	token, err := s.app.Auth.EnsureSetupToken(context.Background())
	if err != nil || token.Token == "" {
		s.t.Fatalf("get a setup token: %v %q", err, token.Token)
	}
	return token.Token
}

func setupBody(token, email, name, workspace string) map[string]string {
	return map[string]string{
		"token": token, "email": email, "name": name, "password": password, "workspaceName": workspace,
	}
}

// admin creates the first account through the real setup and returns a browser
// signed in as it, with the workspace the account owns.
func (s *server) admin() (*client, api.WorkspaceInfo) {
	s.t.Helper()
	c := s.browser()
	var session api.SessionInfo
	c.ok(http.MethodPost, "/api/v1/setup", setupBody(s.setupToken(), adminEmail, adminName, "Home"), &session)
	if len(session.Workspaces) != 1 {
		s.t.Fatalf("the first account belongs to %d workspaces, want 1", len(session.Workspaces))
	}
	return c, session.Workspaces[0]
}

// addAccount creates a further account with the first account's password.
// Setup makes only the first one and registration is closed, so the row is
// written directly.
func (s *server) addAccount(email, name string) {
	s.t.Helper()
	tag, err := s.pool.Exec(context.Background(), `
		INSERT INTO deskdb.users (id, email, name, password_hash)
		SELECT $1, $2, $3, password_hash FROM deskdb.users WHERE email = $4`,
		uuid.New(), email, name, adminEmail)
	if err != nil || tag.RowsAffected() != 1 {
		s.t.Fatalf("create the account %s: %v (%d rows)", email, err, tag.RowsAffected())
	}
}

// stranger is a browser signed in as a further account that belongs to no
// workspace.
func (s *server) stranger(email, name string) *client {
	s.t.Helper()
	s.addAccount(email, name)
	return s.signIn(email)
}

// signIn returns a browser signed in as an account created by addAccount.
func (s *server) signIn(email string) *client {
	s.t.Helper()
	c := s.browser()
	c.ok(http.MethodPost, "/api/v1/auth/sign-in",
		map[string]string{"email": email, "password": password}, nil)
	return c
}

// session is what the server knows about the browser's session.
func (c *client) session() api.SessionInfo {
	c.t.Helper()
	var session api.SessionInfo
	c.ok(http.MethodGet, "/api/v1/auth/session", nil, &session)
	return session
}

// ------------------------------------------------------------ API objects

const apiPrefix = "/api/v1"

func createBase(c *client, workspaceID uuid.UUID, name string) api.Base {
	c.t.Helper()
	var b api.Base
	c.ok(http.MethodPost, apiPrefix+"/workspaces/"+workspaceID.String()+"/bases", map[string]string{"name": name}, &b)
	return b
}

func listTables(c *client, baseID uuid.UUID) []api.TableSummary {
	c.t.Helper()
	var tables []api.TableSummary
	c.ok(http.MethodGet, apiPrefix+"/bases/"+baseID.String()+"/tables", nil, &tables)
	return tables
}

func getTable(c *client, tableID uuid.UUID) api.Table {
	c.t.Helper()
	var table api.Table
	c.ok(http.MethodGet, apiPrefix+"/tables/"+tableID.String(), nil, &table)
	return table
}

// createTable adds a table to a base and returns it with its fields.
func createTable(c *client, baseID uuid.UUID, name string) api.Table {
	c.t.Helper()
	var created api.TableSummary
	c.ok(http.MethodPost, apiPrefix+"/bases/"+baseID.String()+"/tables", map[string]string{"name": name}, &created)
	return getTable(c, created.ID)
}

// firstTable is the table a new base starts with.
func firstTable(c *client, baseID uuid.UUID) api.TableSummary {
	c.t.Helper()
	tables := listTables(c, baseID)
	if len(tables) != 1 {
		c.t.Fatalf("a new base has %d tables, want 1", len(tables))
	}
	return tables[0]
}

// addField adds a field. options may be nil.
func addField(c *client, tableID uuid.UUID, name, typ string, options any) api.Field {
	c.t.Helper()
	body := map[string]any{"name": name, "type": typ}
	if options != nil {
		body["options"] = options
	}
	var field api.Field
	c.ok(http.MethodPost, apiPrefix+"/tables/"+tableID.String()+"/fields", body, &field)
	return field
}

// updateField changes a field. A nil value in changes leaves that part alone;
// options replaces the options when not nil.
func updateField(c *client, fieldID uuid.UUID, changes map[string]any) response {
	c.t.Helper()
	return c.send(http.MethodPatch, apiPrefix+"/fields/"+fieldID.String(), changes)
}

// fieldNamed finds a field of a table by name.
func fieldNamed(c *client, table api.Table, name string) api.Field {
	c.t.Helper()
	return tableField(c.t, table, name)
}

// tableField is fieldNamed for a test that has no client at hand.
func tableField(t testing.TB, table api.Table, name string) api.Field {
	t.Helper()
	for _, f := range table.Fields {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("the table has no field %q", name)
	return api.Field{}
}

// recordNamed finds the record of a table by its primary value.
func recordNamed(c *client, table api.Table, name string) api.Record {
	c.t.Helper()
	main := primary(c, table).ID.String()
	for _, r := range query(c, table.ID, api.RecordsQuery{}).Records {
		if value, _ := r.Values[main].(string); value == name {
			return r
		}
	}
	c.t.Fatalf("%s has no record %q", table.Name, name)
	return api.Record{}
}

// toJSON encodes a test value; a value that cannot be encoded is a bug of the
// test.
func toJSON(v any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return raw
}

// jsonOf is toJSON as text.
func jsonOf(v any) string { return string(toJSON(v)) }

// primary is the field whose value stands for the record.
func primary(c *client, table api.Table) api.Field {
	c.t.Helper()
	for _, f := range table.Fields {
		if f.IsPrimary {
			return f
		}
	}
	c.t.Fatal("the table has no primary field")
	return api.Field{}
}

// addRecords stores records, each with a value for the primary field, and
// returns them as the server stored them.
func addRecords(c *client, table api.Table, names ...string) []api.Record {
	c.t.Helper()
	main := primary(c, table)
	inputs := make([]api.RecordInput, len(names))
	for i, name := range names {
		inputs[i] = api.RecordInput{Values: map[string]any{main.ID.String(): name}}
	}
	return addRecordsWith(c, table.ID, inputs)
}

// addRecordsWith stores the given records and returns them as stored.
func addRecordsWith(c *client, tableID uuid.UUID, inputs []api.RecordInput) []api.Record {
	c.t.Helper()
	var stored []api.Record
	c.ok(http.MethodPost, apiPrefix+"/tables/"+tableID.String()+"/records",
		api.RecordsCreate{Records: inputs}, &stored)
	if len(stored) != len(inputs) {
		c.t.Fatalf("%d records were stored, want %d", len(stored), len(inputs))
	}
	return stored
}

func getRecord(c *client, tableID, recordID uuid.UUID) response {
	c.t.Helper()
	return c.send(http.MethodGet, apiPrefix+"/tables/"+tableID.String()+"/records/"+recordID.String(), nil)
}

func deleteRecords(c *client, tableID uuid.UUID, ids ...uuid.UUID) int {
	c.t.Helper()
	var out struct {
		Deleted int `json:"deleted"`
	}
	c.ok(http.MethodPost, apiPrefix+"/tables/"+tableID.String()+"/records/delete",
		map[string]any{"ids": ids}, &out)
	return out.Deleted
}

// query selects a page of records.
func query(c *client, tableID uuid.UUID, q api.RecordsQuery) api.RecordsPage {
	c.t.Helper()
	var page api.RecordsPage
	c.ok(http.MethodPost, apiPrefix+"/tables/"+tableID.String()+"/records/query", q, &page)
	return page
}

// names lists the primary values of a page, in the order the server sent them.
func names(c *client, table api.Table, page api.RecordsPage) []string {
	c.t.Helper()
	main := primary(c, table).ID.String()
	out := make([]string, 0, len(page.Records))
	for _, r := range page.Records {
		name, _ := r.Values[main].(string)
		out = append(out, name)
	}
	return out
}

func createView(c *client, tableID uuid.UUID, name string) api.View {
	c.t.Helper()
	var view api.View
	c.ok(http.MethodPost, apiPrefix+"/tables/"+tableID.String()+"/views", map[string]string{"name": name}, &view)
	return view
}

func listTrash(c *client, workspaceID uuid.UUID) []api.TrashItem {
	c.t.Helper()
	var items []api.TrashItem
	c.ok(http.MethodGet, apiPrefix+"/workspaces/"+workspaceID.String()+"/trash", nil, &items)
	return items
}

// trashItem finds the trash entry of an object. It fails when there is none.
func trashItem(c *client, workspaceID uuid.UUID, kind string, objectID uuid.UUID) api.TrashItem {
	c.t.Helper()
	for _, item := range listTrash(c, workspaceID) {
		if item.Kind == kind && item.ObjectID == objectID {
			return item
		}
	}
	c.t.Fatalf("nothing of kind %s for %s is in the trash", kind, objectID)
	return api.TrashItem{}
}

func restore(c *client, item api.TrashItem) response {
	c.t.Helper()
	return c.send(http.MethodPost, apiPrefix+"/trash/"+item.ID.String()+"/restore", nil)
}

func purge(c *client, item api.TrashItem) response {
	c.t.Helper()
	return c.send(http.MethodDelete, apiPrefix+"/trash/"+item.ID.String(), nil)
}

// ------------------------------------------------------- storage layout

// schemaOf is the PostgreSQL schema a base owns.
func (s *server) schemaOf(baseID uuid.UUID) string {
	s.t.Helper()
	var name string
	if err := s.pool.QueryRow(context.Background(),
		`SELECT schema_name FROM deskdb.bases WHERE id = $1`, baseID).Scan(&name); err != nil {
		s.t.Fatalf("find base %s: %v", baseID, err)
	}
	return name
}

// analyzeWhenReported runs ANALYZE on a base table so that the statistics
// hold exactly the rows it has. Backends report their inserts, updates and
// deletes with a delay of several seconds, and a report that lands after
// ANALYZE changes the n_live_tup that ANALYZE set: a size class or an "about
// n records" read from it would then depend on how fast the machine is. So
// the pool's connections are closed first (a backend reports everything when
// it ends), and ANALYZE is repeated until n_live_tup, partitions included,
// is the row count.
func (s *server) analyzeWhenReported(tableID uuid.UUID) {
	s.t.Helper()
	ctx := context.Background()
	schema, physical := s.physical(tableID)
	rel := pgx.Identifier{schema, physical}.Sanitize()
	s.pool.Reset()
	var rows int64
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM `+rel).Scan(&rows); err != nil {
		s.t.Fatal(err)
	}
	testutil.EventuallyState(s.t, 30*time.Second, "the statistics of "+rel+" to hold "+fmt.Sprint(rows)+" live rows", func() (bool, string) {
		if _, err := s.pool.Exec(ctx, `ANALYZE `+rel); err != nil {
			s.t.Fatal(err)
		}
		var live int64
		if err := s.pool.QueryRow(ctx, `
			SELECT coalesce(sum(n_live_tup), 0)::bigint FROM pg_stat_user_tables
			 WHERE relid = $1::regclass OR relid IN (SELECT inhrelid FROM pg_inherits WHERE inhparent = $1::regclass)`,
			rel).Scan(&live); err != nil {
			s.t.Fatal(err)
		}
		return live == rows, fmt.Sprintf("they hold %d", live)
	})
}

// physical is where a table lives in PostgreSQL: its schema and its name.
func (s *server) physical(tableID uuid.UUID) (schema, table string) {
	s.t.Helper()
	if err := s.pool.QueryRow(context.Background(), `
		SELECT b.schema_name, t.physical_name FROM deskdb.tables t
		JOIN deskdb.bases b ON b.id = t.base_id WHERE t.id = $1`, tableID).Scan(&schema, &table); err != nil {
		s.t.Fatalf("find table %s: %v", tableID, err)
	}
	return schema, table
}

// column is what PostgreSQL knows about one column.
type column struct {
	Type       string
	Default    string
	IsIdentity bool
}

// columns lists the columns a table has in PostgreSQL, by name.
func (s *server) columns(tableID uuid.UUID) map[string]column {
	s.t.Helper()
	schema, table := s.physical(tableID)
	rows, err := s.pool.Query(context.Background(), `
		SELECT column_name, data_type, COALESCE(column_default, ''), is_identity = 'YES'
		FROM information_schema.columns WHERE table_schema = $1 AND table_name = $2`, schema, table)
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]column{}
	for rows.Next() {
		var name string
		var col column
		if err := rows.Scan(&name, &col.Type, &col.Default, &col.IsIdentity); err != nil {
			s.t.Fatal(err)
		}
		out[name] = col
	}
	if err := rows.Err(); err != nil {
		s.t.Fatal(err)
	}
	return out
}

// schemaExists reports whether a schema of that name is still in PostgreSQL.
func (s *server) schemaExists(schema string) bool {
	s.t.Helper()
	var exists bool
	if err := s.pool.QueryRow(context.Background(),
		`SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)`, schema).Scan(&exists); err != nil {
		s.t.Fatal(err)
	}
	return exists
}

// sqlTableExists reports whether a table of that name is still in a schema.
// The names are taken before a purge, which deletes the metadata that says
// where a table lived.
func (s *server) sqlTableExists(schema, table string) bool {
	s.t.Helper()
	var exists bool
	if err := s.pool.QueryRow(context.Background(), `
		SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = $1 AND table_name = $2)`,
		schema, table).Scan(&exists); err != nil {
		s.t.Fatal(err)
	}
	return exists
}

// count is how many rows a query of the server's own tables returns.
// eventuallyWithJobs is testutil.Eventually for a wait on the job queue: while
// cond does not hold, the jobs of kinds matching kindLike that wait for their
// backoff are made due at once.
func (s *server) eventuallyWithJobs(timeout time.Duration, what, kindLike string, cond func() bool) {
	s.t.Helper()
	testutil.Eventually(s.t, timeout, what, func() bool {
		if cond() {
			return true
		}
		s.hurryJobs(kindLike)
		return false
	})
}

// waitSummaryCurrent refreshes a summary until the server says it is current.
func (s *server) waitSummaryCurrent(c *client, baseID, summaryID uuid.UUID) {
	s.t.Helper()
	testutil.EventuallyState(s.t, 30*time.Second, "the summary to be current", func() (bool, string) {
		if err := s.app.Summaries.Refresh(context.Background(), summaryID); err != nil {
			s.t.Fatalf("refresh the summary: %v", err)
		}
		var st manage.SummaryState
		c.ok(http.MethodGet, retentionURL(summaryID, baseID, "/summary"), nil, &st)
		return st.State == "current", "it is " + st.State
	})
}

// hurryJobs makes the queued and failed jobs of the kinds due now.
func (s *server) hurryJobs(kindLike string) {
	_, _ = s.pool.Exec(context.Background(),
		`UPDATE deskdb.jobs SET run_at = now() WHERE kind LIKE $1 AND state IN ('queued', 'failed')`, kindLike)
}

func (s *server) count(sql string, args ...any) int {
	s.t.Helper()
	var n int
	if err := s.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		s.t.Fatalf("count: %v", err)
	}
	return n
}
