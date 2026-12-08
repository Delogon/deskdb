package bigdata

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/app"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

// Account is the person the generated data belongs to: the first account of
// the instance, an admin, owner of the workspace.
type Account struct {
	Actor       auth.Actor
	WorkspaceID uuid.UUID
	Email       string
	Password    string
}

// DefaultEmail and DefaultPassword are the account Bootstrap makes.
const (
	DefaultEmail    = "scale@example.org"
	DefaultPassword = "scale test password 4711"
)

// Bootstrap makes the first account and its workspace through the real
// setup, the way a person does on first start. It fails when an account
// already exists: a scale test starts from an empty database.
func Bootstrap(ctx context.Context, a *app.App, pool *pgxpool.Pool, email, password string) (Account, error) {
	if email == "" {
		email = DefaultEmail
	}
	if password == "" {
		password = DefaultPassword
	}
	needs, err := a.Auth.NeedsSetup(ctx)
	if err != nil {
		return Account{}, err
	}
	if !needs {
		return Account{}, errors.New("the database already has an account; a scale test needs an empty (migrated) database")
	}
	// The setup of the instance is not what is measured: do not make the
	// harness enrol a second factor for its admin.
	if _, err := pool.Exec(ctx, `
		INSERT INTO deskdb.instance_settings (key, value) VALUES ('security.admin_second_factor', 'false'::jsonb)
		ON CONFLICT (key) DO UPDATE SET value = 'false'::jsonb`); err != nil {
		return Account{}, fmt.Errorf("relax the admin second factor: %w", err)
	}
	// Settings are cached, and services read them while the app starts.
	a.Settings.Reload()
	token, err := a.Auth.EnsureSetupToken(ctx)
	if err != nil {
		return Account{}, err
	}
	session, err := a.Auth.CompleteSetup(ctx, token.Token, email, "Scale Test", password, "Scale", auth.Client{IP: "127.0.0.1", UserAgent: "deskdb-scale"})
	if err != nil {
		return Account{}, err
	}
	workspaces, err := a.Authz.Workspaces(ctx, session.Actor.UserID)
	if err != nil || len(workspaces) == 0 {
		return Account{}, fmt.Errorf("the new account has no workspace: %v", err)
	}
	return Account{Actor: session.Actor, WorkspaceID: workspaces[0].ID, Email: email, Password: password}, nil
}

// Options says what to generate.
type Options struct {
	// Pool is the connection pool of the application (the runtime role).
	Pool  *pgxpool.Pool
	Shape Shape
	// Records is the size of the main table: readings, orders, nodes or
	// articles. The tables next to it (devices, customers) follow from it.
	Records int64
	Seed    int64
	// Parallel is the number of connections that COPY at once; 0 means as many
	// as there are processors, at most 4.
	Parallel int
	// BaseName names the base; empty means "Scale <shape>".
	BaseName string
	// PartitionWidth is the partition width of a time series (the telemetry
	// shape): day, week, month or year. Empty means month.
	PartitionWidth string
	// NoVacuum skips VACUUM ANALYZE after loading. A table that was just
	// loaded has no statistics and no visibility map, which no installation
	// stays in for long, so the default is to do it.
	NoVacuum bool
	// Maintenance is a pool of the database owner, used to ANALYZE the links
	// table (the runtime role may not). Nil: the runtime pool is tried and a
	// refusal is only logged.
	Maintenance *pgxpool.Pool
	// Log receives progress lines; nil is silent.
	Log func(format string, args ...any)
}

func (o Options) logf(format string, args ...any) {
	if o.Log != nil {
		o.Log(format, args...)
	}
}

// Seed creates a base, fills it and returns the manifest.
func Seed(ctx context.Context, a *app.App, acc Account, opt Options) (*Manifest, error) {
	if opt.Pool == nil {
		return nil, errors.New("Options.Pool is required")
	}
	if opt.Records < 1 {
		return nil, errors.New("records must be at least 1")
	}
	if opt.Seed == 0 {
		opt.Seed = 1
	}
	if opt.Parallel <= 0 {
		opt.Parallel = min(runtime.NumCPU(), 4)
	}
	started := time.Now()
	e := &env{a: a, acc: acc, opt: opt, pool: opt.Pool}
	m := &Manifest{
		Version: ManifestVersion, Shape: opt.Shape, Seed: opt.Seed, Records: opt.Records, Created: time.Now().UTC(),
		WorkspaceID: acc.WorkspaceID.String(), Email: acc.Email, Password: acc.Password,
	}

	var err error
	switch opt.Shape {
	case Orders:
		err = e.buildOrders(ctx, m)
	case Readings:
		err = e.buildReadings(ctx, m)
	case Organisation:
		err = e.buildOrganisation(ctx, m)
	case Articles:
		err = e.buildArticles(ctx, m)
	case Telemetry:
		err = e.buildTelemetry(ctx, m)
	case Events:
		err = e.buildEvents(ctx, m)
	default:
		err = fmt.Errorf("unknown shape %q", opt.Shape)
	}
	if err != nil {
		return nil, err
	}
	m.BaseID = e.baseID.String()

	m.LoadSeconds = time.Since(started).Seconds()
	if main, ok := m.MainTable(); ok {
		m.RecordsPerSecond = main.RecordsPerSecond
	}

	token, err := a.Auth.CreateToken(ctx, acc.Actor, api.APITokenCreate{
		Name: "scale test", ExpiresInDays: 30,
		Grants: []api.TokenGrant{{WorkspaceID: acc.WorkspaceID, Capabilities: []string{"read", "records", "schema", "delete", "manage"}}},
	})
	if err != nil {
		return nil, fmt.Errorf("make the access token: %w", err)
	}
	m.Token = token.Secret
	return m, nil
}

// env is one run of Seed.
type env struct {
	a      *app.App
	acc    Account
	opt    Options
	pool   *pgxpool.Pool
	baseID uuid.UUID
}

// fieldRef is a field of a table that exists.
type fieldRef struct {
	tables.Field
}

// selectOptions returns the ids of the options of a select field, in order.
func (f fieldRef) selectOptions() []string {
	var o struct {
		Options []struct {
			ID string `json:"id"`
		} `json:"options"`
	}
	_ = json.Unmarshal(f.Options, &o)
	ids := make([]string, len(o.Options))
	for i, opt := range o.Options {
		ids[i] = opt.ID
	}
	return ids
}

// newBase makes the base and its first table.
func (e *env) newBase(ctx context.Context, firstTable string) (api.Base, error) {
	name := e.opt.BaseName
	if name == "" {
		name = "Scale " + string(e.opt.Shape)
	}
	base, err := e.a.Bases.Create(ctx, e.acc.Actor, e.acc.WorkspaceID, name, "", "", firstTable)
	if err != nil {
		return api.Base{}, fmt.Errorf("create the base: %w", err)
	}
	e.baseID = base.ID
	return base, nil
}

// firstTable returns the table a new base starts with.
func (e *env) firstTable(ctx context.Context) (tables.Table, error) {
	list, err := e.a.Tables.List(ctx, e.acc.Actor, e.baseID)
	if err != nil || len(list) == 0 {
		return tables.Table{}, fmt.Errorf("the new base has no table: %v", err)
	}
	return e.a.Tables.Load(ctx, list[0].ID)
}

// newTable makes a table next to the first.
func (e *env) newTable(ctx context.Context, name string) (tables.Table, error) {
	t, err := e.a.Tables.Create(ctx, e.acc.Actor, e.baseID, name)
	if err != nil {
		return tables.Table{}, fmt.Errorf("create table %s: %w", name, err)
	}
	return e.a.Tables.Load(ctx, t.ID)
}

// addField adds a field through the table service.
func (e *env) addField(ctx context.Context, t tables.Table, name string, typ fieldtypes.ID, options string) error {
	nf := tables.NewField{Name: name, Type: typ}
	if options != "" {
		nf.Options = json.RawMessage(options)
	}
	if _, err := e.a.Tables.AddField(ctx, e.acc.Actor, t.ID, nf); err != nil {
		return fmt.Errorf("add field %s.%s: %w", t.Name, name, err)
	}
	return nil
}

// reshape renames a field every new table starts with and gives it new
// options, so that the table does not carry a column it does not use.
func (e *env) reshape(ctx context.Context, t tables.Table, field, newName, options string) error {
	var id uuid.UUID
	for _, f := range t.Fields {
		if f.Name == field {
			id = f.ID
		}
	}
	if id == uuid.Nil {
		return fmt.Errorf("table %s has no field %s", t.Name, field)
	}
	changes := tables.FieldChanges{}
	if newName != "" {
		changes.Name = &newName
	}
	if options != "" {
		changes.Options = json.RawMessage(options)
	}
	if _, err := e.a.Tables.UpdateField(ctx, e.acc.Actor, id, changes); err != nil {
		return fmt.Errorf("change field %s.%s: %w", t.Name, field, err)
	}
	return nil
}

// selectNames writes the options of a select field.
func selectNames(names ...string) string {
	type opt struct {
		Name  string `json:"name"`
		Color string `json:"color"`
	}
	palette := []string{"#3b82f6", "#22c55e", "#f59e0b", "#ef4444", "#8b5cf6", "#06b6d4", "#ec4899", "#84cc16", "#f97316", "#64748b", "#14b8a6", "#a855f7"}
	opts := make([]opt, len(names))
	for i, n := range names {
		opts[i] = opt{Name: n, Color: palette[i%len(palette)]}
	}
	raw, _ := json.Marshal(map[string]any{"options": opts})
	return string(raw)
}

// reload reads a table and its fields again.
func (e *env) reload(ctx context.Context, t tables.Table) (tables.Table, map[string]fieldRef, error) {
	t, err := e.a.Tables.Load(ctx, t.ID)
	if err != nil {
		return t, nil, err
	}
	byName := make(map[string]fieldRef, len(t.Fields))
	for _, f := range t.Fields {
		byName[f.Name] = fieldRef{f}
	}
	return t, byName, nil
}

// info turns a loaded table into its manifest entry.
func info(t tables.Table, fields map[string]fieldRef, records, links int64) TableInfo {
	out := TableInfo{Name: t.Name, ID: t.ID.String(), Records: records, Links: links, Fields: map[string]FieldInfo{}}
	for name, f := range fields {
		out.Fields[name] = FieldInfo{ID: f.ID.String(), Type: string(f.Type), Options: f.Options}
	}
	return out
}

// tableJob is one table to fill.
type tableJob struct {
	table  tables.Table
	fields map[string]fieldRef
	salt   uint64
	n      int64
	// cols names the fields that row writes, in order.
	cols []string
	// row appends the values of cols for record i, separated by tabs.
	row func(b []byte, i int64) []byte
	// links are the link fields filled from this table.
	links []linkJob
	// id appends the id of record i, created the time it was created; nil means
	// the ids and times every shape but a time series has (appendID, and a
	// record every 30 seconds). A time series' id is made of its time.
	id      func(b []byte, i int64) []byte
	created func(i int64) time.Time
}

// linkJob fills a link field. edges appends the lines (field, source, target,
// ordinal) of record i; it returns how many edges it wrote.
type linkJob struct {
	field uuid.UUID
	edges func(b []byte, i int64) ([]byte, int)
}

// load fills the table, and its links, with COPY.
func (e *env) load(ctx context.Context, j *tableJob, linkCount *int64, seconds *float64) error {
	physical := make([]string, len(j.cols))
	for i, c := range j.cols {
		f, ok := j.fields[c]
		if !ok || f.PhysicalName == "" {
			return fmt.Errorf("table %s has no stored field %s", j.table.Name, c)
		}
		physical[i] = f.PhysicalName
	}
	cols := `"id","created_at","created_by","updated_at","updated_by"`
	for _, p := range physical {
		cols += `,"` + p + `"`
	}
	copySQL := `COPY "` + j.table.SchemaName + `"."` + j.table.PhysicalName + `" (` + cols + `) FROM STDIN`
	createdBy := e.acc.Actor.UserID.String()
	seed := e.opt.Seed

	rowFor := func(b []byte, i int64) []byte {
		if j.id != nil {
			b = j.id(b, i)
		} else {
			b = appendID(b, seed, j.salt, i)
		}
		b = append(b, '\t')
		ts := epoch.Add(time.Duration(i) * 30 * time.Second)
		if j.created != nil {
			ts = j.created(i)
		}
		b = appendTimestamp(b, ts)
		b = append(b, '\t')
		b = append(b, createdBy...)
		b = append(b, '\t')
		b = appendTimestamp(b, ts)
		b = append(b, '\t')
		b = append(b, null...)
		b = append(b, '\t')
		b = j.row(b, i)
		return append(b, '\n')
	}

	workers := int(min(int64(e.opt.Parallel), (j.n+99_999)/100_000))
	workers = max(workers, 1)
	var done, linkRows, edgeCount atomic.Int64
	stop := make(chan struct{})
	defer close(stop)
	started := time.Now()
	go func() {
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				n, l := done.Load(), linkRows.Load()
				e.opt.logf("  %s: %d of %d records (%.0f per second), links for %d records", j.table.Name, n, j.n, float64(n)/time.Since(started).Seconds(), l)
			}
		}
	}()

	// The rows of the table and the rows of its links go in side by side: the
	// links table's trigger and three indexes cost more than the table.
	g, gctx := newGroup(ctx)
	per := (j.n + int64(workers) - 1) / int64(workers)
	for w := 0; w < workers; w++ {
		lo, hi := int64(w)*per, min(int64(w+1)*per, j.n)
		if lo >= hi {
			continue
		}
		g.Go(func() error {
			if err := e.copyChunk(gctx, copySQL, lo, hi, rowFor, &done, true); err != nil {
				return fmt.Errorf("fill %s: %w", j.table.Name, err)
			}
			return nil
		})
		for _, l := range j.links {
			g.Go(func() error {
				gen := func(b []byte, i int64) []byte {
					var n int
					b, n = l.edges(b, i)
					edgeCount.Add(int64(n))
					return b
				}
				const edgeSQL = `COPY deskdb.links (field_id, source_record_id, target_record_id, ordinal) FROM STDIN`
				if err := e.copyChunk(gctx, edgeSQL, lo, hi, gen, &linkRows, false); err != nil {
					return fmt.Errorf("fill the links of %s: %w", j.table.Name, err)
				}
				return nil
			})
		}
	}
	if err := g.Wait(); err != nil {
		return err
	}
	*linkCount += edgeCount.Load()
	*seconds = time.Since(started).Seconds()
	e.opt.logf("  %s: %d records, %d links in %.1f s (%.0f records per second)", j.table.Name, j.n, edgeCount.Load(), *seconds, float64(j.n)/(*seconds))
	return nil
}

// copyChunk copies records [lo, hi) in one transaction. Tables of a base
// belong to deskdb_bases, so the rows go in as that role; the links table
// belongs to the application's schema and does not.
func (e *env) copyChunk(ctx context.Context, sql string, lo, hi int64, gen func(b []byte, i int64) []byte, done *atomic.Int64, asBases bool) error {
	conn, err := e.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The generator is not a request: a chunk of millions of links takes longer
	// than the role's statement timeout, and the links trigger of a one-to-many
	// field takes a lock per field until commit, so the workers that copy the
	// same field's links wait for each other longer than the lock timeout.
	if err := db.SetLocalTimeouts(ctx, tx, 0, 0); err != nil {
		return err
	}
	if asBases {
		if err := db.SetBasesRole(ctx, tx); err != nil {
			return err
		}
	}
	r := &genReader{i: lo, hi: hi, gen: gen, done: done}
	if _, err := tx.Conn().PgConn().CopyFrom(ctx, r, sql); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// genReader turns a generator into the reader COPY reads from, writing a few
// hundred kilobytes at a time.
type genReader struct {
	buf   []byte
	pos   int
	i, hi int64
	gen   func(b []byte, i int64) []byte
	done  *atomic.Int64
}

func (r *genReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.buf) {
		r.buf, r.pos = r.buf[:0], 0
		var n int64
		for len(r.buf) < 256<<10 && r.i < r.hi {
			r.buf = r.gen(r.buf, r.i)
			r.i++
			n++
		}
		if r.done != nil {
			r.done.Add(n)
		}
		if len(r.buf) == 0 {
			return 0, io.EOF
		}
	}
	n := copy(p, r.buf[r.pos:])
	r.pos += n
	return n, nil
}

// settle makes the planner's statistics and the visibility map of the new
// tables what they would be in an installation that has run for a while.
func (e *env) settle(ctx context.Context, jobs []*tableJob) error {
	if e.opt.NoVacuum {
		return nil
	}
	conn, err := e.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT set_config('role', CASE WHEN to_regrole('deskdb_bases') IS NOT NULL AND pg_has_role(current_user, 'deskdb_bases', 'MEMBER') THEN 'deskdb_bases' ELSE current_user END, false)`); err != nil {
		return err
	}
	defer func() { _, _ = conn.Exec(context.WithoutCancel(ctx), `RESET ROLE`) }()
	for _, j := range jobs {
		start := time.Now()
		if _, err := conn.Exec(ctx, `VACUUM (ANALYZE) "`+j.table.SchemaName+`"."`+j.table.PhysicalName+`"`); err != nil {
			return fmt.Errorf("vacuum %s: %w", j.table.Name, err)
		}
		e.opt.logf("  vacuumed %s in %.1f s", j.table.Name, time.Since(start).Seconds())
	}
	maint := e.opt.Maintenance
	if maint == nil {
		maint = e.pool
	}
	for _, stmt := range []string{`VACUUM (ANALYZE) deskdb.links`} {
		if _, err := maint.Exec(ctx, stmt); err != nil {
			e.opt.logf("  %s was not run (%v); the statistics of the links table come with autovacuum", stmt, err)
		}
	}
	return nil
}

// run loads every job in order, then settles the tables.
func (e *env) run(ctx context.Context, m *Manifest, jobs []*tableJob) error {
	for _, j := range jobs {
		e.opt.logf("loading %s: %d records", j.table.Name, j.n)
		var links int64
		var seconds float64
		if err := e.load(ctx, j, &links, &seconds); err != nil {
			return err
		}
		ti := info(j.table, j.fields, j.n, links)
		ti.LoadSeconds = seconds
		if seconds > 0 {
			ti.RecordsPerSecond = float64(j.n) / seconds
		}
		m.Tables = append(m.Tables, ti)
	}
	return e.settle(ctx, jobs)
}

// deepCursor makes the cursor that continues in the middle of the table
// under a sort: the sort key of the record at half of the table, in the
// form the API gives it. The page after it is what a client sees when it
// has scrolled halfway. (Scrolling there page by page would take thousands
// of requests.)
func (e *env) deepCursor(ctx context.Context, j *tableJob, field string, asc bool) (string, error) {
	f, ok := j.fields[field]
	if !ok {
		return "", fmt.Errorf("no field %s", field)
	}
	typ, ok := e.a.FieldTypes.Get(f.Type)
	if !ok {
		return "", fmt.Errorf("no field type %s", f.Type)
	}
	dir := "ASC"
	if !asc {
		dir = "DESC"
	}
	col := `"` + f.PhysicalName + `"`
	if f.Type == fieldtypes.SingleSelect || f.Type == fieldtypes.MultiSelect {
		return "", fmt.Errorf("sort %s: select fields are not used as a deep sort", field)
	}
	q := `SELECT "id", ` + col + ` FROM "` + j.table.SchemaName + `"."` + j.table.PhysicalName + `"
		ORDER BY ` + col + ` ` + dir + ` NULLS LAST, "id" ` + dir + ` OFFSET $1 LIMIT 1`
	var (
		id  uuid.UUID
		val any
	)
	if err := e.pool.QueryRow(ctx, q, j.n/2).Scan(&id, &val); err != nil {
		return "", fmt.Errorf("find the middle of %s: %w", field, err)
	}
	key, err := typ.Decode(f.Options, val)
	if err != nil {
		return "", fmt.Errorf("decode the middle of %s: %w", field, err)
	}
	return encodeCursor(id.String(), key)
}

// encodeCursor writes a page cursor the way internal/records reads it: the
// sort keys and the id of the record the page continues after. (records keeps
// the format private; it is small enough that the harness repeats it here, in
// one place.)
func encodeCursor(id string, keys ...json.RawMessage) (string, error) {
	raw, err := json.Marshal(struct {
		K  []json.RawMessage `json:"k"`
		ID string            `json:"id"`
	}{K: append([]json.RawMessage{}, keys...), ID: id})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// group runs functions side by side, stops the rest at the first error and
// returns it.
type group struct {
	wg     sync.WaitGroup
	cancel context.CancelFunc
	once   sync.Once
	err    error
}

func newGroup(ctx context.Context) (*group, context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	return &group{cancel: cancel}, ctx
}

func (g *group) Go(f func() error) {
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		if err := f(); err != nil {
			g.once.Do(func() { g.err = err; g.cancel() })
		}
	}()
}

func (g *group) Wait() error {
	g.wg.Wait()
	g.cancel()
	return g.err
}

// EmptyDatabase drops the database of dbURL and creates it again, owned by
// the user of dbURL, through the superuser connection adminURL. The restore
// measurement needs an empty database for every run.
func EmptyDatabase(ctx context.Context, adminURL, dbURL string) error {
	target, err := url.Parse(dbURL)
	if err != nil {
		return err
	}
	name := strings.TrimPrefix(target.Path, "/")
	owner := target.User.Username()
	if name == "" || owner == "" {
		return fmt.Errorf("the restore database URL needs a database name and a user")
	}
	conn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	q := func(s string) string { return sqlbuilder.Ident(s) }
	if _, err := conn.Exec(ctx, `DROP DATABASE IF EXISTS `+q(name)+` WITH (FORCE)`); err != nil {
		return err
	}
	_, err = conn.Exec(ctx, `CREATE DATABASE `+q(name)+` OWNER `+q(owner))
	return err
}
