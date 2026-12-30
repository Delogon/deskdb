package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/app"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/diskguard"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/secrets/secretstest"
	"github.com/Delogon/deskdb/internal/testutil"
)

// The disk-full guard (M5-S08): read-only mode, the ballast and the alerts.

// diskFake is the disk the guard sees: one volume that the test fills.
type diskFake struct {
	mu          sync.Mutex
	free, total int64
}

func (d *diskFake) set(free int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.free = free
}

func (d *diskFake) Usage(string) (diskguard.Usage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return diskguard.Usage{Free: d.free, Total: d.total, ID: "fake"}, nil
}

const (
	gib = int64(1 << 30)
	mib = int64(1 << 20)
)

// startWithDisk starts a server whose guard reads the fake disk: a 100 GiB
// volume with 50 GiB free, and a 1 MiB ballast in a directory of its own.
func startWithDisk(t *testing.T) (*server, *diskFake) {
	t.Helper()
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	relaxAdminSecondFactor(t, pool) // M5-S11
	cfg := testutil.Config(t, pool)
	cfg.DataDir = t.TempDir()
	cfg.DiskGuard = kernel.DefaultDiskGuard()
	cfg.DiskGuard.BallastBytes, cfg.DiskGuard.BallastSet = mib, true
	disk := &diskFake{free: 50 * gib, total: 100 * gib}
	log := testutil.Logger(t)

	a, err := app.New(app.Options{Cfg: cfg, Log: log, Pool: pool, Secrets: secretstest.Keyring(t, 7), DiskFS: disk})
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
	t.Cleanup(func() {
		cancel()
		a.Close()
		ts.Close()
	})
	return &server{t: t, pool: pool, app: a, url: ts.URL, router: router, mailbox: box}, disk
}

func fill(t *testing.T, s *server, disk *diskFake, free int64) diskguard.Status {
	t.Helper()
	disk.set(free)
	return s.app.DiskGuard.Check(context.Background())
}

func TestTheBallastIsMadeAtStart(t *testing.T) {
	s, _ := startWithDisk(t)
	// The guard's first run makes it, after the server started listening.
	testutil.Eventually(t, 10*time.Second, "the ballast file", func() bool { return s.app.DiskGuard.Status().Ballast.Exists })
	info, err := os.Stat(s.app.DiskGuard.Status().Ballast.Path)
	if err != nil || info.Size() != mib {
		t.Fatalf("the ballast: %v %v", info, err)
	}
}

// writeKey is how a route is named in the lists.
func writeKey(method, path string) string { return method + " " + path }

// TestEveryWriteRouteRefusesInReadOnlyMode drives every write operation of the
// API description while the disk is full. All answer 503 with the read-only
// problem type, except the ones httpx.ReadOnlyExempt lists, and those the list
// names must exist.
func TestEveryWriteRouteRefusesInReadOnlyMode(t *testing.T) {
	s, disk := startWithDisk(t)
	ada, _ := s.admin()
	if st := fill(t, s, disk, 100*mib); !st.ReadOnly {
		t.Fatalf("the instance is not read-only: %+v", st)
	}

	anonymous := s.browser()
	exemptSeen := map[string]bool{}
	refused, wrote := 0, 0
	for _, op := range apiOperations(t) {
		switch op.method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			continue
		}
		key := writeKey(op.method, op.path)
		var body any = map[string]any{}
		if op.method == http.MethodDelete {
			body = nil
		}
		for who, c := range map[string]*client{"anonymous": anonymous, "admin": ada} {
			r := c.sendWith(op.method, op.concrete(), body, http.Header{
				"Origin": {testutil.PublicOrigin}, "Sec-Fetch-Site": {"same-origin"}, "Accept-Language": {"en"},
			})
			if slices.Contains(httpx.ReadOnlyExempt, key) {
				exemptSeen[key] = true
				if r.status == http.StatusServiceUnavailable && strings.Contains(string(r.body), httpx.ProblemReadOnly) {
					t.Errorf("%s (%s, %s) is exempt but was refused as read-only", key, op.id, who)
				}
				wrote++
				continue
			}
			var p struct {
				Type   string `json:"type"`
				Status int    `json:"status"`
				Detail string `json:"detail"`
			}
			_ = json.Unmarshal(r.body, &p)
			if r.status != http.StatusServiceUnavailable || p.Type != httpx.ProblemReadOnly {
				t.Errorf("%s (%s, %s): status %d type %q, want 503 %s: %.200s", key, op.id, who, r.status, p.Type, httpx.ProblemReadOnly, r.body)
				continue
			}
			if r.header.Get("Retry-After") == "" || !strings.Contains(p.Detail, "read-only") {
				t.Errorf("%s: Retry-After %q, detail %q", key, r.header.Get("Retry-After"), p.Detail)
			}
			refused++
		}
	}
	for _, key := range httpx.ReadOnlyExempt {
		if !exemptSeen[key] {
			t.Errorf("ReadOnlyExempt lists %s, which the API does not have", key)
		}
	}
	if refused < 100 {
		t.Fatalf("only %d write routes were driven", refused)
	}
	t.Logf("%d refusals, %d exempt tries", refused, wrote)

	// German speakers get German words, with the same type.
	de := anonymous.sendWith(http.MethodPost, url("workspaces"), map[string]any{"name": "x"}, http.Header{
		"Origin": {testutil.PublicOrigin}, "Sec-Fetch-Site": {"same-origin"}, "Accept-Language": {"de"},
	})
	if de.status != http.StatusServiceUnavailable || !strings.Contains(string(de.body), "schreibgeschützt") || !strings.Contains(string(de.body), httpx.ProblemReadOnly) {
		t.Fatalf("German refusal: %d %s", de.status, de.body)
	}
}

func TestReadsAndSignInKeepWorkingInReadOnlyMode(t *testing.T) {
	s, disk := startWithDisk(t)
	ada, ws := s.admin()
	s.addAccount("grace@example.org", "Grace")
	if st := fill(t, s, disk, 100*mib); !st.ReadOnly {
		t.Fatalf("not read-only: %+v", st)
	}

	// Sign-in and sign-out of another person.
	grace := s.signIn("grace@example.org")
	grace.ok(http.MethodGet, "/api/v1/auth/session", nil, nil)
	grace.ok(http.MethodPost, "/api/v1/auth/sign-out", nil, nil)

	// Reads: the session, the workspace, the admin's own sections.
	ada.ok(http.MethodGet, "/api/v1/auth/session", nil, nil)
	ada.ok(http.MethodGet, url("workspaces", ws.ID.String()), nil, nil)
	ada.ok(http.MethodGet, adminURL("disk"), nil, nil)
	ada.ok(http.MethodGet, adminURL("alerts"), nil, nil)
	if r := ada.send(http.MethodGet, "/healthz", nil); r.status != http.StatusOK {
		t.Fatalf("/healthz: %d", r.status)
	}

	// A change is refused...
	r := ada.send(http.MethodPost, url("workspaces", ws.ID.String(), "bases"), map[string]any{"name": "Nope"})
	r.refused(http.StatusServiceUnavailable, "read-only")

	// ...and works again when the space is back above the warning line.
	fill(t, s, disk, 40*gib)
	ada.ok(http.MethodPost, url("workspaces", ws.ID.String(), "bases"), map[string]any{"name": "Fine"}, nil)
}

func TestTheDiskAlertsOpenAndClear(t *testing.T) {
	s, disk := startWithDisk(t)
	ada, _ := s.admin()

	fill(t, s, disk, gib) // below the 2 GiB warning line
	got := getAlerts(ada, "en")
	if len(got.Open) != 1 || got.Open[0].Key != diskguard.KeyWarning || got.Open[0].Severity != alerts.SeverityWarning ||
		!strings.Contains(got.Open[0].Message, "data") || got.Open[0].Path != "/admin/disk" {
		t.Fatalf("the warning: %+v", got.Open)
	}
	fill(t, s, disk, 100*mib)
	got = getAlerts(ada, "de")
	if len(got.Open) != 1 || got.Open[0].Key != diskguard.KeyCritical || got.Open[0].Severity != alerts.SeverityCritical ||
		!strings.Contains(got.Open[0].Title, "schreibgeschützt") {
		t.Fatalf("the critical alert: %+v", got.Open)
	}
	fill(t, s, disk, 40*gib)
	if got := getAlerts(ada, "en"); len(got.Open) != 0 {
		t.Fatalf("alerts after recovery: %+v", got.Open)
	}
}

func TestReleasingTheBallastIsAnAdminActionAndAudited(t *testing.T) {
	s, disk := startWithDisk(t)
	ada, _ := s.admin()
	grace := s.stranger("grace@example.org", "Grace")
	path := s.app.DiskGuard.Status().Ballast.Path
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("no ballast at start: %v", err)
	}
	fill(t, s, disk, 100*mib)

	// Nobody but an instance admin may.
	grace.send(http.MethodPost, adminURL("ballast", "release"), nil).refused(http.StatusNotFound, "not found")
	if _, err := os.Stat(path); err != nil {
		t.Fatal("a stranger released the ballast")
	}

	// In read-only mode the admin still can.
	var out struct {
		Released   bool  `json:"released"`
		FreedBytes int64 `json:"freedBytes"`
		Status     struct {
			ReadOnly        bool   `json:"readOnly"`
			RecoveryCommand string `json:"recoveryCommand"`
			Ballast         struct {
				Exists bool `json:"exists"`
			} `json:"ballast"`
		} `json:"status"`
	}
	ada.ok(http.MethodPost, adminURL("ballast", "release"), nil, &out)
	if !out.Released || out.FreedBytes != mib || !out.Status.ReadOnly || out.Status.Ballast.Exists || out.Status.RecoveryCommand != "deskdb ballast release" {
		t.Fatalf("release: %+v", out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the ballast file is still there: %v", err)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1 AND details->>'via' = 'admin'`, string(audit.AdminBallastRelease)); n != 1 {
		t.Fatalf("%d audit events", n)
	}

	// It is made again by itself when space is back above the warning line.
	fill(t, s, disk, 40*gib)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the ballast was not made again: %v", err)
	}
}

func TestTheControlSocketReleasesTheBallast(t *testing.T) {
	s, disk := startWithDisk(t)
	s.admin()
	fill(t, s, disk, 100*mib)
	h := s.app.Ops.ControlHandler()

	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/ballast", nil))
	if get.Code != http.StatusOK || !strings.Contains(get.Body.String(), `"readOnly":true`) {
		t.Fatalf("status: %d %s", get.Code, get.Body)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/ballast/release", bytes.NewReader(nil)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"released":true`) {
		t.Fatalf("release: %d %s", rec.Code, rec.Body)
	}
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1 AND details->>'via' = 'cli'`, string(audit.AdminBallastRelease)); n != 1 {
		t.Fatalf("%d audit events", n)
	}
}

// The job kinds that keep running in read-only mode, and those that pause the
// heavy lane, are declared where each kind is registered; this pins the sets.
func TestTheJobKindPoliciesAreTheKnownSets(t *testing.T) {
	s, _ := startWithDisk(t)
	kept := s.app.Jobs.ReadOnlyKept()
	wantKept := []string{"alerts.deliver", "audit.prune", "automations.prune", "history.prune", "invitations.cleanup",
		"mail.send", "notifications.cleanup", "pgconn.appdb", "pgconn.apply", "pgconn.check", "pgconn.dump_login", "pgconn.read_sweep", "scorecard.tick", "webhooks.sweep"}
	if !slices.Equal(kept, wantKept) {
		t.Errorf("kept in read-only mode: %v, want %v", kept, wantKept)
	}
	heavy := s.app.Jobs.HeavyPausingKinds()
	wantHeavy := []string{"backups.run", "backups.verify_restore", "pitr.base_backup",
		"snapshots.daily", "snapshots.fork", "snapshots.restore", "snapshots.take"}
	if !slices.Equal(heavy, wantHeavy) {
		t.Errorf("pausing the heavy lane: %v, want %v", heavy, wantHeavy)
	}
	for _, k := range []string{"backups.run", "backups.tick", "pgconn.final_backup"} {
		if !s.app.Jobs.PausesReadOnly(k, true) || s.app.Jobs.PausesReadOnly(k, false) {
			t.Errorf("%s must pause only when the backup volume is full", k)
		}
	}
}

func TestADisabledGuardNeverRefuses(t *testing.T) {
	s := startConfigured(t, func(c *kernel.Config) { c.DiskGuard.Enabled = false })
	ada, _ := s.admin()
	if s.app.DiskGuard.ReadOnly() {
		t.Fatal("read-only")
	}
	ada.send(http.MethodPost, adminURL("ballast", "release"), nil).refused(http.StatusConflict, "switched off")
}
