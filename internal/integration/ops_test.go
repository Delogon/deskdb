package integration

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/app"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/testutil"
)

// Operations (#86, docs/OPERATIONS.md): readiness, metrics, log levels,
// shutdown and the admin panel's Jobs, E-mail, Storage and System sections.

type jobsKind = jobs.Kind[struct{}]

// grepLines keeps the lines of text that contain needle.
func grepLines(text, needle string) string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if strings.Contains(l, needle) {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

func auditCount(s *server, action audit.Action) int {
	s.t.Helper()
	return s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1`, string(action))
}

// ------------------------------------------------------------- readiness

type readyAnswer struct {
	Status string            `json:"status"`
	Failed []string          `json:"failed"`
	Checks map[string]string `json:"checks"`
}

func readyz(t *testing.T, s *server) (int, readyAnswer) {
	t.Helper()
	resp, err := http.Get(s.url + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var a readyAnswer
	if err := json.NewDecoder(resp.Body).Decode(&a); err != nil {
		t.Fatalf("readyz is not JSON: %v", err)
	}
	return resp.StatusCode, a
}

func TestReadyzChecksDependenciesAndNamesTheFailure(t *testing.T) {
	s := start(t)
	code, a := readyz(t, s)
	if code != http.StatusOK || a.Status != "ready" || len(a.Failed) != 0 {
		t.Fatalf("a healthy server: %d %+v", code, a)
	}
	for _, name := range []string{"database", "migrations", "jobs", "storage"} {
		if a.Checks[name] != "ok" {
			t.Errorf("check %s = %q, want ok (%+v)", name, a.Checks[name], a)
		}
	}

	// A migration that is not applied fails the migrations check and nothing else.
	var version int
	var name string
	var checksum []byte
	if err := s.owner().QueryRow(context.Background(),
		`DELETE FROM deskdb.schema_migrations WHERE version = (SELECT max(version) FROM deskdb.schema_migrations)
		 RETURNING version, name, checksum`).Scan(&version, &name, &checksum); err != nil {
		t.Fatal(err)
	}
	code, a = readyz(t, s)
	if code != http.StatusServiceUnavailable || a.Status != "unavailable" || len(a.Failed) != 1 || a.Failed[0] != "migrations" {
		t.Fatalf("a pending migration: %d %+v", code, a)
	}
	if _, err := s.owner().Exec(context.Background(),
		`INSERT INTO deskdb.schema_migrations (version, name, checksum) VALUES ($1, $2, $3)`, version, name, checksum); err != nil {
		t.Fatal(err)
	}
	// Liveness never depends on any of it.
	resp, err := http.Get(s.url + "/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz: %v %v", err, resp)
	}
	_ = resp.Body.Close()
	if code, a = readyz(t, s); code != http.StatusOK {
		t.Fatalf("readyz did not recover: %d %+v", code, a)
	}
}

func TestReadyzFailsWhenAttachmentStorageIsUnreachable(t *testing.T) {
	// The attachment directory cannot be made inside a file.
	file := t.TempDir() + "/not-a-directory"
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.DataDir = file })
	code, a := readyz(t, s)
	if code != http.StatusServiceUnavailable || len(a.Failed) != 1 || a.Failed[0] != "storage" {
		t.Fatalf("unreachable storage: %d %+v", code, a)
	}
	if a.Checks["database"] != "ok" {
		t.Fatalf("the other checks still pass: %+v", a)
	}
}

// ---------------------------------------------------------------- metrics

func TestMetricsCoverOperations(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	s.app.Metrics.RecordBackupSuccess(time.Unix(1_700_000_000, 0), 123456)
	s.app.Metrics.ObserveMail(true)

	body := string(ada.send(http.MethodGet, "/metrics", nil).body)
	for _, want := range []string{
		`deskdb_http_requests_total{method="POST",route="/api/v1/setup",status_class="2xx"}`,
		`deskdb_http_request_duration_seconds_bucket{method="POST",route="/api/v1/setup",status_class="2xx",le="0.005"}`,
		`deskdb_db_pool_max_conns`,
		`deskdb_jobs{kind="mail.send",state="queued"}`,
		`deskdb_jobs{kind="mail.send",state="dead"}`,
		`deskdb_realtime_connections`,
		`deskdb_mail_sent_total 1`,
		`deskdb_mail_failed_total 0`,
		`deskdb_backup_last_success_timestamp_seconds 1.7e+09`,
		`deskdb_backup_last_size_bytes 123456`,
		`go_goroutines`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics lacks %q", want)
		}
	}
}

// ------------------------------------------------------------- log levels

func TestAdminsChangeLogLevelsAtRunTime(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()

	var state admin.LogLevelState
	ada.ok(http.MethodGet, adminURL("log-levels"), nil, &state)
	if state.Global != "info" || state.Start != "info" || len(state.Modules) == 0 {
		t.Fatalf("levels at start: %+v", state)
	}
	moduleLevel := func(st admin.LogLevelState, name string) admin.ModuleLevel {
		for _, m := range st.Modules {
			if m.Name == name {
				return m
			}
		}
		t.Fatalf("no module %s in %+v", name, st)
		return admin.ModuleLevel{}
	}
	if m := moduleLevel(state, "jobs"); m.Own || m.Level != "info" {
		t.Fatalf("jobs before: %+v", m)
	}

	ada.ok(http.MethodPut, adminURL("log-levels"),
		map[string]any{"global": "warn", "modules": map[string]string{"jobs": "debug"}}, &state)
	if state.Global != "warn" || state.Start != "info" {
		t.Fatalf("global after: %+v", state)
	}
	if m := moduleLevel(state, "jobs"); !m.Own || m.Level != "debug" {
		t.Fatalf("jobs after: %+v", m)
	}
	if m := moduleLevel(state, "mail"); m.Own || m.Level != "warn" {
		t.Fatalf("mail follows the global level: %+v", m)
	}
	if auditCount(s, audit.AdminLogLevelChange) != 1 {
		t.Fatal("the change is not in the audit log")
	}

	// A module goes back to the global level with an empty level.
	ada.ok(http.MethodPut, adminURL("log-levels"), map[string]any{"modules": map[string]string{"jobs": ""}}, &state)
	if m := moduleLevel(state, "jobs"); m.Own || m.Level != "warn" {
		t.Fatalf("jobs reset: %+v", m)
	}

	// Mistakes change nothing.
	ada.send(http.MethodPut, adminURL("log-levels"), map[string]any{"global": "loud"}).wantStatus(http.StatusUnprocessableEntity)
	ada.send(http.MethodPut, adminURL("log-levels"),
		map[string]any{"global": "error", "modules": map[string]string{"nope": "debug"}}).refused(http.StatusUnprocessableEntity, "nope")
	ada.ok(http.MethodGet, adminURL("log-levels"), nil, &state)
	if state.Global != "warn" {
		t.Fatalf("a refused change was applied: %+v", state)
	}
}

func TestEveryModuleLogsUnderItsOwnLevel(t *testing.T) {
	s := start(t)
	for _, name := range []string{"oauth", "tablehealth", "heavy", "retention", "pgext", "convert", "embeddings", "largetable"} {
		if !s.app.Levels.Knows(name) {
			t.Errorf("module %s is not registered, so its level cannot be changed", name)
		}
	}
}

func TestTheControlSocketChangesLogLevelsLikeThePanel(t *testing.T) {
	s := start(t)
	ts := httptest.NewServer(s.app.Ops.ControlHandler())
	defer ts.Close()

	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/loglevel", strings.NewReader(`{"global":"debug","modules":{"mail":"error"}}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var state admin.LogLevelState
	_ = json.NewDecoder(resp.Body).Decode(&state)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || state.Global != "debug" {
		t.Fatalf("PUT: %d %+v", resp.StatusCode, state)
	}
	if got := s.app.Levels.Level("mail"); got != slog.LevelError {
		t.Fatalf("mail level %v", got)
	}
	var via string
	if err := s.pool.QueryRow(context.Background(),
		`SELECT details->>'via' FROM deskdb.audit_events WHERE action = $1`, string(audit.AdminLogLevelChange)).Scan(&via); err != nil || via != "cli" {
		t.Fatalf("audit via = %q (%v)", via, err)
	}

	req, _ = http.NewRequest(http.MethodPut, ts.URL+"/loglevel", strings.NewReader(`{"global":"loud"}`))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("a bad level: %d", resp.StatusCode)
	}
}

// --------------------------------------------------------------- shutdown

// shutdownServer is a server that can be stopped the way main stops it.
type shutdownServer struct {
	*server
	router *httpx.Server
	ts     *httptest.Server
	app    *app.App
}

func startShutdownServer(t *testing.T, setup func(a *app.App, router *httpx.Server)) *shutdownServer {
	t.Helper()
	return startShutdownServerWith(t, nil, setup)
}

func startShutdownServerWith(t *testing.T, configure func(*kernel.Config), setup func(a *app.App, router *httpx.Server)) *shutdownServer {
	t.Helper()
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	relaxAdminSecondFactor(t, pool) // M5-S11
	cfg := testutil.Config(t, pool)
	if configure != nil {
		configure(cfg)
	}
	log := testutil.Logger(t)
	a, err := app.New(app.Options{Cfg: cfg, Log: log, Pool: pool, Secrets: testKeyring(t)})
	if err != nil {
		t.Fatal(err)
	}
	router := httpx.NewServer(cfg, log, "test")
	a.Routes(router)
	if setup != nil {
		setup(a, router)
	}
	ts := httptest.NewServer(router.Build(a.SessionMiddleware()))
	ctx, cancel := context.WithCancel(context.Background())
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		a.Close()
		ts.Close()
	})
	return &shutdownServer{server: &server{t: t, pool: pool, app: a, url: ts.URL}, router: router, ts: ts, app: a}
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestShutdownDrainsRequestsClosesRealtimeAndFinishesJobs(t *testing.T) {
	var jobStarted, jobFinished atomic.Bool
	var jobKind jobsKind
	s := startShutdownServer(t, func(a *app.App, router *httpx.Server) {
		router.Handle("GET /slow", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(500 * time.Millisecond)
			_, _ = io.WriteString(w, "finished")
		}))
		jobKind = jobs.Register(a.Jobs, "test.slow", jobs.KindOptions{MaxAttempts: 3},
			func(ctx context.Context, _ jobs.Job[struct{}]) error {
				jobStarted.Store(true)
				time.Sleep(600 * time.Millisecond)
				jobFinished.Store(true)
				return nil
			})
	})
	ada, _ := s.admin()

	// A realtime client is connected.
	wsCtx, cancelWS := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelWS()
	conn, _, err := websocket.Dial(wsCtx, "ws"+strings.TrimPrefix(s.url, "http")+apiPrefix+"/realtime",
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {testutil.PublicOrigin}}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }()
	data, _ := json.Marshal(map[string]string{"type": "ticket", "ticket": ticket(t, ada).Ticket})
	if err := conn.Write(wsCtx, websocket.MessageText, data); err != nil {
		t.Fatal(err)
	}
	closeCode := make(chan websocket.StatusCode, 1)
	go func() {
		for {
			if _, _, err := conn.Read(wsCtx); err != nil {
				closeCode <- websocket.CloseStatus(err)
				return
			}
		}
	}()
	waitUntil(t, "the realtime connection", func() bool { return s.app.Realtime.Stats().ActiveConnections == 1 })

	// A request and a job are running when the signal comes.
	slow := make(chan string, 1)
	go func() {
		resp, err := http.Get(s.url + "/slow")
		if err != nil {
			slow <- "error: " + err.Error()
			return
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		slow <- string(body)
	}()
	if _, err := jobKind.Enqueue(context.Background(), s.pool, struct{}{}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the job to start", jobStarted.Load)
	time.Sleep(100 * time.Millisecond) // the request has surely arrived

	// Not ready from the moment the server drains.
	s.router.Drain()
	if code, a := readyz(t, s.server); code != http.StatusServiceUnavailable || len(a.Failed) == 0 || a.Failed[0] != "shutdown" {
		t.Fatalf("readyz while draining: %d %+v", code, a)
	}

	begun := time.Now()
	if err := s.app.Shutdown(10*time.Second, s.router.Drain, s.ts.Config); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if took := time.Since(begun); took > 8*time.Second {
		t.Fatalf("shutdown took %s", took)
	}

	if got := <-slow; got != "finished" {
		t.Errorf("the running request was cut off: %q", got)
	}
	select {
	case code := <-closeCode:
		if code != websocket.StatusGoingAway {
			t.Errorf("the realtime connection closed with %d, want going away (1001)", code)
		}
	case <-time.After(5 * time.Second):
		t.Error("the realtime connection stayed open")
	}
	if !jobFinished.Load() {
		t.Error("the running job did not finish")
	}
	if n := s.count(`SELECT count(*) FROM deskdb.jobs WHERE kind = 'test.slow' AND state = 'done'`); n != 1 {
		t.Errorf("%d finished test jobs, want 1", n)
	}
	// The pool is still open for the caller to close, and nothing listens.
	if err := s.pool.Ping(context.Background()); err != nil {
		t.Errorf("the pool was closed too early: %v", err)
	}
	if resp, err := http.Get(s.url + "/healthz"); err == nil {
		_ = resp.Body.Close()
		t.Error("the server still accepts connections")
	}
}

func TestShutdownHandsBackJobsThatOutliveTheTimeout(t *testing.T) {
	var jobKind jobsKind
	var started atomic.Bool
	s := startShutdownServer(t, func(a *app.App, _ *httpx.Server) {
		jobKind = jobs.Register(a.Jobs, "test.forever", jobs.KindOptions{MaxAttempts: 3},
			func(ctx context.Context, _ jobs.Job[struct{}]) error {
				started.Store(true)
				<-ctx.Done()
				return ctx.Err()
			})
	})
	if _, err := jobKind.Enqueue(context.Background(), s.pool, struct{}{}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the job to start", started.Load)

	if err := s.app.Shutdown(500*time.Millisecond, s.router.Drain, s.ts.Config); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	var state string
	var attempts int
	if err := s.pool.QueryRow(context.Background(),
		`SELECT state, attempts FROM deskdb.jobs WHERE kind = 'test.forever'`).Scan(&state, &attempts); err != nil {
		t.Fatal(err)
	}
	if state != "queued" || attempts != 0 {
		t.Errorf("an unfinished job is %s after %d attempts, want queued without a spent attempt", state, attempts)
	}
}

// P5: /readyz answers 503 while the listeners are still open, for the drain delay, so that a
// load balancer can see it; then the listeners close.
func TestShutdownKeepsListeningWhileReadyzFailsForTheDrainDelay(t *testing.T) {
	s := startShutdownServerWith(t, func(c *kernel.Config) { c.ShutdownDelay = 700 * time.Millisecond }, nil)
	done := make(chan error, 1)
	go func() { done <- s.app.Shutdown(5*time.Second, s.router.Drain, s.ts.Config) }()

	time.Sleep(250 * time.Millisecond)
	if code, a := readyz(t, s.server); code != http.StatusServiceUnavailable || len(a.Failed) == 0 || a.Failed[0] != "shutdown" {
		t.Fatalf("readyz during the drain delay: %d %+v, want 503 naming shutdown", code, a)
	}
	if err := <-done; err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if resp, err := http.Get(s.url + "/healthz"); err == nil {
		_ = resp.Body.Close()
		t.Error("the server still accepts connections after the delay")
	}
}

// P5: the whole shutdown stays inside the timeout, also when a job ignores its context.
func TestShutdownStaysWithinTheTimeoutWhenAJobIgnoresCancellation(t *testing.T) {
	var jobKind jobsKind
	var started atomic.Bool
	s := startShutdownServer(t, func(a *app.App, _ *httpx.Server) {
		jobKind = jobs.Register(a.Jobs, "test.deaf", jobs.KindOptions{MaxAttempts: 3},
			func(_ context.Context, _ jobs.Job[struct{}]) error {
				started.Store(true)
				time.Sleep(6 * time.Second) // does not look at its context
				return nil
			})
	})
	if _, err := jobKind.Enqueue(context.Background(), s.pool, struct{}{}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the job to start", started.Load)

	begun := time.Now()
	if err := s.app.Shutdown(2*time.Second, s.router.Drain, s.ts.Config); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	// Before the fix this took the timeout plus a fixed 5 s wait for the cancelled handler.
	if took := time.Since(begun); took > 3*time.Second {
		t.Fatalf("shutdown took %s with a 2s timeout", took)
	}
}

// -------------------------------------------------------------------- jobs

func seedJob(t *testing.T, s *server, kind, state string, attempts int, lastError string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	finished := "NULL"
	if state == "dead" {
		finished = "now()"
	}
	if _, err := s.pool.Exec(context.Background(), `
		INSERT INTO deskdb.jobs (id, kind, payload, state, attempts, max_attempts, last_error, finished_at, run_at)
		VALUES ($1, $2, '{"to":"someone@example.org"}', $3, $4, 5, $5, `+finished+`, now() + interval '1 hour')`,
		id, kind, state, attempts, lastError); err != nil {
		t.Fatal(err)
	}
	return id
}

func jobState(s *server, id uuid.UUID) (state string, attempts int, found bool) {
	s.t.Helper()
	err := s.pool.QueryRow(context.Background(), `SELECT state, attempts FROM deskdb.jobs WHERE id = $1`, id).Scan(&state, &attempts)
	return state, attempts, err == nil
}

func TestAdminsSeeFailedJobsAndRetryOrDiscardThem(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	dead := seedJob(t, s, "test.report", "dead", 5, "the report server said no")
	failed := seedJob(t, s, "test.report", "failed", 2, "timeout")
	queued := seedJob(t, s, "test.report", "queued", 0, "")
	seedJob(t, s, "test.other", "done", 1, "")

	var overview admin.JobsOverview
	ada.ok(http.MethodGet, adminURL("jobs"), nil, &overview)
	if overview.Total != 2 || len(overview.Items) != 2 {
		t.Fatalf("problems: %+v", overview)
	}
	byID := map[uuid.UUID]jobs.Problem{}
	for _, p := range overview.Items {
		byID[p.ID] = p
	}
	if p := byID[dead]; p.State != "dead" || p.Attempts != 5 || p.MaxAttempts != 5 || p.LastError != "the report server said no" || p.Kind != "test.report" {
		t.Errorf("the dead job: %+v", p)
	}
	if p := byID[failed]; p.State != "failed" || p.Attempts != 2 {
		t.Errorf("the failed job: %+v", p)
	}
	counts := map[string]int64{}
	for _, c := range overview.Counts {
		counts[c.Kind+"/"+c.State] = c.Count
	}
	if counts["test.report/dead"] != 1 || counts["test.report/failed"] != 1 || counts["test.report/queued"] != 1 || counts["test.other/done"] != 1 {
		t.Errorf("counts: %v", counts)
	}
	var onlyDead admin.JobsOverview
	ada.ok(http.MethodGet, adminURL("jobs")+"?state=dead", nil, &onlyDead)
	if onlyDead.Total != 1 || onlyDead.Items[0].ID != dead {
		t.Errorf("filtered: %+v", onlyDead)
	}
	// The payload, which can hold addresses, is never shown.
	if r := ada.send(http.MethodGet, adminURL("jobs"), nil); strings.Contains(string(r.body), "someone@example.org") {
		t.Error("a job's payload is shown")
	}

	// Retry puts a dead job back with its attempts reset.
	ada.send(http.MethodPost, adminURL("jobs", dead.String(), "retry"), nil).wantStatus(http.StatusNoContent)
	if state, attempts, _ := jobState(s, dead); state != "queued" || attempts != 0 {
		t.Errorf("after retry: %s, %d attempts", state, attempts)
	}
	// Discard removes a failed one.
	ada.send(http.MethodDelete, adminURL("jobs", failed.String()), nil).wantStatus(http.StatusNoContent)
	if _, _, found := jobState(s, failed); found {
		t.Error("the discarded job is still there")
	}
	if auditCount(s, audit.AdminJobRetry) != 1 || auditCount(s, audit.AdminJobDiscard) != 1 {
		t.Error("retry and discard are not both audited")
	}
	var kind string
	_ = s.pool.QueryRow(context.Background(), `SELECT details->>'kind' FROM deskdb.audit_events WHERE action = $1`,
		string(audit.AdminJobDiscard)).Scan(&kind)
	if kind != "test.report" {
		t.Errorf("the audit event names kind %q", kind)
	}

	// A job that is not failed or dead is left alone; one that is not there is not found.
	ada.send(http.MethodPost, adminURL("jobs", queued.String(), "retry"), nil).refused(http.StatusConflict, "queued")
	ada.send(http.MethodDelete, adminURL("jobs", queued.String()), nil).refused(http.StatusConflict, "queued")
	ada.send(http.MethodDelete, adminURL("jobs", uuid.NewString()), nil).wantStatus(http.StatusNotFound)
	if _, _, found := jobState(s, queued); !found {
		t.Error("a queued job was discarded")
	}
}

// ------------------------------------------------------------------- email

// fakeSMTP is a plain SMTP server that keeps what it is sent.
type fakeSMTP struct {
	ln   net.Listener
	mu   sync.Mutex
	data []string
	to   []string
}

func startFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeSMTP) port() int { return f.ln.Addr().(*net.TCPAddr).Port }

func (f *fakeSMTP) messages() (to, data []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.to...), append([]string(nil), f.data...)
}

func (f *fakeSMTP) serve(c net.Conn) {
	defer func() { _ = c.Close() }()
	r := bufio.NewReader(c)
	say := func(s string) { _, _ = io.WriteString(c, s+"\r\n") }
	say("220 fake ESMTP")
	var rcpt string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			say("250 fake")
		case strings.HasPrefix(cmd, "RCPT TO:"):
			rcpt = strings.TrimSpace(line[len("RCPT TO:"):])
			say("250 ok")
		case strings.HasPrefix(cmd, "DATA"):
			say("354 go")
			var sb strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				sb.WriteString(l)
			}
			f.mu.Lock()
			f.to = append(f.to, rcpt)
			f.data = append(f.data, sb.String())
			f.mu.Unlock()
			say("250 queued")
		case strings.HasPrefix(cmd, "QUIT"):
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func emailForm(host string, port int, tls, user, from string) map[string]any {
	return map[string]any{"host": host, "port": port, "tls": tls, "user": user, "from": from}
}

func TestAdminsSetUpEmailWithoutARestart(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	smtp := startFakeSMTP(t)

	var st admin.EmailSettings
	ada.ok(http.MethodGet, adminURL("email"), nil, &st)
	if st.Configured || st.Locked || st.PasswordSet || !st.CanStorePassword {
		t.Fatalf("before: %+v", st)
	}
	// Without a server a test message is refused with a reason.
	ada.send(http.MethodPost, adminURL("email", "test"), map[string]any{"to": "x@example.org"}).refused(http.StatusConflict, "SMTP")

	ada.ok(http.MethodPut, adminURL("email"), emailForm("127.0.0.1", smtp.port(), "none", "", "DeskDB <db@example.org>"), &st)
	if !st.Configured || st.Host != "127.0.0.1" || st.Port != smtp.port() || st.TLS != "none" || st.From != `"DeskDB" <db@example.org>` && st.From != "DeskDB <db@example.org>" {
		t.Fatalf("after: %+v", st)
	}

	// A test message to any address, sent at once.
	var res admin.EmailTestResult
	ada.ok(http.MethodPost, adminURL("email", "test"), map[string]any{"to": "anyone@elsewhere.example", "lang": "de"}, &res)
	if !res.OK {
		t.Fatalf("test message: %+v", res)
	}
	to, data := smtp.messages()
	if len(to) != 1 || !strings.Contains(to[0], "anyone@elsewhere.example") || !strings.Contains(data[0], "Subject:") {
		t.Fatalf("the server got %v", to)
	}

	// Mail in the queue uses the new settings too, with no restart.
	if _, err := s.app.Mail.Send(context.Background(), s.pool, mail.Message{To: "queued@example.org", Template: "test", Data: map[string]any{"Name": "Queue"}}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the queued message", func() bool { to, _ := smtp.messages(); return len(to) == 2 })

	// A test that fails says why and is still audited.
	ada.ok(http.MethodPut, adminURL("email"), emailForm("127.0.0.1", 1, "none", "", "db@example.org"), &st)
	ada.ok(http.MethodPost, adminURL("email", "test"), map[string]any{"to": "anyone@elsewhere.example"}, &res)
	if res.OK || res.Error == "" {
		t.Fatalf("a refused connection reported as %+v", res)
	}
	if auditCount(s, audit.AdminEmailTestSent) != 2 {
		t.Fatalf("%d test events, want 2", auditCount(s, audit.AdminEmailTestSent))
	}
	// A bad address is a mistake in the request.
	ada.send(http.MethodPost, adminURL("email", "test"), map[string]any{"to": "not an address"}).wantStatus(http.StatusUnprocessableEntity)

	body := string(ada.send(http.MethodGet, "/metrics", nil).body)
	if !strings.Contains(body, "deskdb_mail_sent_total 2") || !strings.Contains(body, "deskdb_mail_failed_total 1") {
		t.Errorf("mail metrics:\n%s", grepLines(body, "deskdb_mail"))
	}
	// Setting changes are audited like any setting.
	if auditCount(s, audit.AdminSettingUpdate) == 0 {
		t.Error("no setting update events")
	}
}

func TestTheSMTPPasswordIsStoredEncrypted(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	const secret = "correct-horse-smtp-pw"
	pw := secret

	form := emailForm("mail.example.org", 0, "starttls", "mailer", "db@example.org")
	form["password"] = pw
	var st admin.EmailSettings
	ada.ok(http.MethodPut, adminURL("email"), form, &st)
	if !st.PasswordSet || st.Port != 587 || st.User != "mailer" {
		t.Fatalf("saved: %+v", st)
	}
	// The password is neither answered nor kept in the clear.
	if r := ada.send(http.MethodGet, adminURL("email"), nil); strings.Contains(string(r.body), secret) {
		t.Error("the answer holds the password")
	}
	var sealed []byte
	if err := s.pool.QueryRow(context.Background(), `SELECT password FROM deskdb.smtp_secret`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sealed), secret) || len(sealed) <= len(secret) {
		t.Fatal("the stored password is not encrypted")
	}
	if n := s.count(`SELECT count(*) FROM deskdb.instance_settings WHERE value::text LIKE '%' || $1 || '%'`, secret); n != 0 {
		t.Fatal("the password is in the plain settings")
	}
	cfg, err := s.app.Ops.SMTPConfig(context.Background())
	if err != nil || cfg.Password != secret || cfg.User != "mailer" || cfg.Port != 587 {
		t.Fatalf("effective config: %+v %v", cfg, err)
	}
	if auditCount(s, audit.AdminEmailPasswordSet) != 1 {
		t.Error("the password change is not audited")
	}
	assertNoSecretsInTheLog(t, s)
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE details::text LIKE '%' || $1 || '%'`, secret); n != 0 {
		t.Error("the password is in the audit log")
	}

	// Omitting the password keeps it while the server and user stay; a
	// stored password does not follow another host (M4 review S5). The system
	// section masks it.
	ada.ok(http.MethodPut, adminURL("email"), emailForm("mail.example.org", 587, "starttls", "mailer", "other@example.org"), &st)
	if cfg, _ = s.app.Ops.SMTPConfig(context.Background()); cfg.Password != secret || cfg.From != "other@example.org" {
		t.Fatalf("the password was not kept: %+v", cfg)
	}
	ada.send(http.MethodPut, adminURL("email"), emailForm("mail2.example.org", 465, "tls", "mailer", "db@example.org")).refused(http.StatusUnprocessableEntity, "Enter the password again")
	ada.ok(http.MethodPut, adminURL("email"), func() map[string]any {
		f := emailForm("mail2.example.org", 465, "tls", "mailer", "db@example.org")
		f["password"] = secret
		return f
	}(), &st)
	if cfg, _ = s.app.Ops.SMTPConfig(context.Background()); cfg.Password != secret || cfg.Host != "mail2.example.org" {
		t.Fatalf("the password was not stored for the new host: %+v", cfg)
	}
	if r := ada.send(http.MethodGet, adminURL("system"), nil); strings.Contains(string(r.body), secret) {
		t.Error("the system section shows the password")
	}

	// A user needs a password, and a password never goes without encryption.
	other := emailForm("mail.example.org", 0, "starttls", "newuser", "db@example.org")
	_, _ = s.pool.Exec(context.Background(), `DELETE FROM deskdb.smtp_secret`)
	ada.send(http.MethodPut, adminURL("email"), other).refused(http.StatusUnprocessableEntity, "password")
	other["password"] = "x"
	other["tls"] = "none"
	ada.send(http.MethodPut, adminURL("email"), other).refused(http.StatusUnprocessableEntity, "unencrypted")
	ada.send(http.MethodPut, adminURL("email"), emailForm("bad host!", 0, "starttls", "", "db@example.org")).wantStatus(http.StatusUnprocessableEntity)
	ada.send(http.MethodPut, adminURL("email"), emailForm("mail.example.org", 0, "starttls", "", "nonsense")).wantStatus(http.StatusUnprocessableEntity)

	// Removing the user removes the stored password.
	form = emailForm("mail.example.org", 0, "starttls", "mailer", "db@example.org")
	form["password"] = pw
	ada.ok(http.MethodPut, adminURL("email"), form, &st)
	ada.ok(http.MethodPut, adminURL("email"), emailForm("mail.example.org", 0, "starttls", "", "db@example.org"), &st)
	if st.PasswordSet || s.count(`SELECT count(*) FROM deskdb.smtp_secret`) != 0 {
		t.Fatalf("the password stayed: %+v", st)
	}
}

func TestEmailSettingsNeedAKeyForThePasswordAndYieldToTheEnvironment(t *testing.T) {
	// No secret key: everything but a password can be set.
	s := startWithKeys(t, nil, nil)
	ada, _ := s.admin()
	var st admin.EmailSettings
	ada.ok(http.MethodGet, adminURL("email"), nil, &st)
	if st.CanStorePassword {
		t.Fatalf("a server without a key says it can store a password: %+v", st)
	}
	form := emailForm("mail.example.org", 0, "starttls", "mailer", "db@example.org")
	form["password"] = "pw"
	ada.send(http.MethodPut, adminURL("email"), form).refused(http.StatusConflict, "secret key")
	ada.ok(http.MethodPut, adminURL("email"), emailForm("mail.example.org", 0, "starttls", "", "db@example.org"), nil)

}

func TestTheEnvironmentWinsOverTheEmailSettings(t *testing.T) {
	var st admin.EmailSettings
	env := startConfigured(t, func(cfg *kernel.Config) {
		cfg.SMTP = kernel.SMTPConfig{Host: "smtp.env.example", Port: 2525, TLS: kernel.SMTPTLSStartTLS, User: "u", Password: "env-secret-pw", From: "env@example.org"}
	})
	ada, _ := env.admin()
	ada.ok(http.MethodGet, adminURL("email"), nil, &st)
	if !st.Locked || st.Host != "smtp.env.example" || st.Port != 2525 || !st.PasswordSet || st.Env != "DESKDB_SMTP_HOST" {
		t.Fatalf("environment settings: %+v", st)
	}
	ada.send(http.MethodPut, adminURL("email"), emailForm("other.example", 0, "starttls", "", "db@example.org")).refused(http.StatusConflict, "DESKDB_SMTP_HOST")
	if cfg, _ := env.app.Ops.SMTPConfig(context.Background()); cfg.Host != "smtp.env.example" {
		t.Fatalf("the environment lost: %+v", cfg)
	}
	var sys admin.SystemInfo
	r := ada.ok(http.MethodGet, adminURL("system"), nil, &sys)
	if strings.Contains(string(r.body), "env-secret-pw") {
		t.Error("the effective configuration shows a secret")
	}
	// The generic settings API does not change mail settings at all.
	updateAdminSettings(ada, map[string]any{"mail.host": "x.example"}).refused(http.StatusUnprocessableEntity, "email section")
}

// ------------------------------------------------------- storage and system

func TestStorageShowsDatabaseWorkspacesAndLargestBases(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	big := createBase(ada, ws.ID, "Big base")
	table := getTable(ada, firstTable(ada, big.ID).ID)
	var names []string
	for i := 0; i < 200; i++ {
		names = append(names, strings.Repeat("row", 20))
	}
	addRecords(ada, table, names...)
	createBase(ada, ws.ID, "Small base")

	var report admin.StorageReport
	ada.ok(http.MethodGet, adminURL("storage"), nil, &report)
	if report.DatabaseBytes <= 0 {
		t.Fatalf("database size %d", report.DatabaseBytes)
	}
	if len(report.Workspaces) != 1 || report.Workspaces[0].ID != ws.ID || report.Workspaces[0].Bases != 2 || report.Workspaces[0].DataBytes <= 0 {
		t.Fatalf("workspaces: %+v", report.Workspaces)
	}
	if len(report.LargestBases) != 2 || report.LargestBases[0].ID != big.ID || report.LargestBases[0].WorkspaceName != ws.Name ||
		report.LargestBases[0].DataBytes < report.LargestBases[1].DataBytes {
		t.Fatalf("largest bases: %+v", report.LargestBases)
	}
	if report.Workspaces[0].DataBytes != report.LargestBases[0].DataBytes+report.LargestBases[1].DataBytes {
		t.Errorf("workspace data %d is not the sum of its bases", report.Workspaces[0].DataBytes)
	}
}

func TestSystemShowsVersionRuntimeAndMaskedConfiguration(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.MetricsToken = "metrics-token-secret"
	})
	ada, _ := s.admin()
	var sys admin.SystemInfo
	r := ada.ok(http.MethodGet, adminURL("system"), nil, &sys)
	if sys.GoVersion == "" || !strings.HasPrefix(sys.GoVersion, "go") || sys.PostgresVersion == "" || sys.Profile == "" || sys.StartedAt.IsZero() || sys.UptimeSeconds < 0 {
		t.Fatalf("system: %+v", sys)
	}
	entries := map[string]admin.ConfigEntry{}
	for _, e := range sys.Config {
		entries[e.Key] = e
	}
	if e := entries["metricsToken"]; !e.Secret || e.Value != "REDACTED" {
		t.Errorf("metricsToken: %+v", e)
	}
	if e := entries["publicOrigin"]; e.Value != testutil.PublicOrigin {
		t.Errorf("publicOrigin: %+v", e)
	}
	body := string(r.body)
	if strings.Contains(body, "metrics-token-secret") {
		t.Error("the configuration shows a secret")
	}
}
