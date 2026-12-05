package targets_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/backup/targets/s3test"
	"github.com/Delogon/deskdb/internal/backup/targets/sftptest"
	"github.com/Delogon/deskdb/internal/backup/targets/webdavtest"
)

// fixture is a target with a way to look behind it, at what its storage
// really holds, and to put files there that DeskDB did not write.
type fixture struct {
	tg targets.Target
	// stray lists every name in the target's folder, hidden temporary files
	// included.
	stray func() []string
	// foreign adds a file that is not DeskDB's.
	foreign func(name string)
}

func dirFixture(t *testing.T, dir string, tg targets.Target) fixture {
	return fixture{
		tg: tg,
		stray: func() []string {
			entries, _ := os.ReadDir(dir)
			var out []string
			for _, e := range entries {
				out = append(out, e.Name())
			}
			return out
		},
		foreign: func(name string) {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte("not ours"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	}
}

func sftpTarget(t *testing.T, srv *sftptest.Server, dir string) *targets.SFTP {
	t.Helper()
	host, port, _ := strings.Cut(srv.Addr, ":")
	n := 0
	for _, c := range port {
		n = n*10 + int(c-'0')
	}
	tg, err := targets.NewSFTP(targets.SFTPConfig{Host: host, Port: n, User: srv.User, Password: srv.Password, Dir: dir, HostKey: srv.Fingerprint})
	if err != nil {
		t.Fatal(err)
	}
	return tg
}

var kinds = map[string]func(t *testing.T) fixture{
	"local": func(t *testing.T) fixture {
		dir := filepath.Join(t.TempDir(), "backups")
		return dirFixture(t, dir, &targets.Local{Dir: dir})
	},
	"sftp": func(t *testing.T) fixture {
		srv, err := sftptest.New("alice", "pw")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(srv.Close)
		dir := filepath.Join(t.TempDir(), "backups")
		return dirFixture(t, dir, sftpTarget(t, srv, dir))
	},
	"webdav": func(t *testing.T) fixture {
		root := t.TempDir()
		srv := webdavtest.New(root, "alice", "pw")
		t.Cleanup(srv.Close)
		tg, err := targets.NewWebDAV(targets.WebDAVConfig{URL: srv.URL + "/deep/backups", User: "alice", Password: "pw"})
		if err != nil {
			t.Fatal(err)
		}
		return dirFixture(t, filepath.Join(root, "deep", "backups"), tg)
	},
	"s3": func(t *testing.T) fixture {
		srv := s3test.New("bkt")
		t.Cleanup(srv.Close)
		tg := newS3(t, srv, "nightly")
		return fixture{
			tg: tg,
			stray: func() []string {
				var out []string
				for _, k := range srv.Keys() {
					out = append(out, strings.TrimPrefix(k, "nightly/"))
				}
				return out
			},
			foreign: func(name string) { srv.Put("nightly/"+name, []byte("not ours")) },
		}
	},
}

// forEachKind runs a subtest against every kind of target.
func forEachKind(t *testing.T, f func(t *testing.T, fx fixture)) {
	for name, make := range kinds {
		t.Run(name, func(t *testing.T) { f(t, make(t)) })
	}
}

func listNames(t *testing.T, tg targets.Target) []string {
	t.Helper()
	objs, err := tg.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, o := range objs {
		names = append(names, o.Name)
	}
	slices.Sort(names)
	return names
}

func TestConformanceStoreReadListDelete(t *testing.T) {
	forEachKind(t, func(t *testing.T, fx fixture) {
		ctx := context.Background()
		tg := fx.tg
		if err := tg.Check(ctx); err != nil {
			t.Fatal(err)
		}
		if got := listNames(t, tg); len(got) != 0 {
			t.Fatalf("a new target lists %v", got)
		}
		data := payload(t, 3<<20+123) // several parts and buffers, an odd size
		rec := store(t, tg, "deskdb-backup-a.tar.gz.enc", data)
		if rec.Size != int64(len(data)) || rec.SHA256 == "" {
			t.Fatalf("receipt %+v", rec)
		}
		if !bytes.Equal(read(t, tg, "deskdb-backup-a.tar.gz.enc"), data) {
			t.Fatal("content differs")
		}
		store(t, tg, "deskdb-backup-b.tar.gz.enc", []byte("second"))
		if got := listNames(t, tg); !slices.Equal(got, []string{"deskdb-backup-a.tar.gz.enc", "deskdb-backup-b.tar.gz.enc"}) {
			t.Fatalf("list %v", got)
		}
		objs, _ := tg.List(ctx)
		for _, o := range objs {
			if o.Name == "deskdb-backup-a.tar.gz.enc" && o.Size != int64(len(data)) {
				t.Fatalf("listed size %d", o.Size)
			}
		}
		if _, err := tg.Create(ctx, "deskdb-backup-a.tar.gz.enc"); err == nil {
			t.Fatal("an existing archive can be overwritten")
		}
		if err := tg.Delete(ctx, "deskdb-backup-a.tar.gz.enc"); err != nil {
			t.Fatal(err)
		}
		if err := tg.Delete(ctx, "deskdb-backup-a.tar.gz.enc"); err != nil {
			t.Fatalf("deleting a missing archive: %v", err)
		}
		if _, _, err := tg.Open(ctx, "deskdb-backup-a.tar.gz.enc"); !errors.Is(err, targets.ErrNotFound) {
			t.Fatalf("open after delete: %v", err)
		}
		if got := listNames(t, tg); !slices.Equal(got, []string{"deskdb-backup-b.tar.gz.enc"}) {
			t.Fatalf("list after delete %v", got)
		}
		for _, bad := range []string{"../x", "a/b", "", ".hidden", strings.Repeat("a", 300)} {
			if _, err := tg.Create(ctx, bad); err == nil {
				t.Errorf("created %q", bad)
			}
			if _, _, err := tg.Open(ctx, bad); err == nil {
				t.Errorf("opened %q", bad)
			}
			if err := tg.Delete(ctx, bad); err == nil {
				t.Errorf("deleted %q", bad)
			}
		}
	})
}

// An upload that is aborted, or that is cut off because the process died,
// leaves nothing that List shows or that has the name of an archive.
func TestConformanceInterruptedUploadLeavesNothingPlausible(t *testing.T) {
	forEachKind(t, func(t *testing.T, fx fixture) {
		ctx := context.Background()
		tg := fx.tg
		if err := tg.Check(ctx); err != nil {
			t.Fatal(err)
		}
		// Aborted.
		up, err := tg.Create(ctx, "deskdb-backup-x.tar.gz.enc")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := up.Write(payload(t, 2<<20)); err != nil {
			t.Fatal(err)
		}
		up.Abort(ctx)
		if got := listNames(t, tg); len(got) != 0 {
			t.Fatalf("an aborted upload is listed: %v", got)
		}
		if got := fx.stray(); len(got) != 0 {
			t.Fatalf("an aborted upload left %v", got)
		}
		if _, _, err := tg.Open(ctx, "deskdb-backup-x.tar.gz.enc"); !errors.Is(err, targets.ErrNotFound) {
			t.Fatalf("an aborted upload can be opened: %v", err)
		}
		// Cut off: neither Commit nor Abort happens.
		up, err = tg.Create(ctx, "deskdb-backup-y.tar.gz.enc")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := up.Write(payload(t, 2<<20)); err != nil {
			t.Fatal(err)
		}
		if got := listNames(t, tg); len(got) != 0 {
			t.Fatalf("an unfinished upload is listed: %v", got)
		}
		if _, _, err := tg.Open(ctx, "deskdb-backup-y.tar.gz.enc"); !errors.Is(err, targets.ErrNotFound) {
			t.Fatalf("an unfinished upload can be opened: %v", err)
		}
		for _, name := range fx.stray() {
			if targets.OwnArchive(name) {
				t.Fatalf("an unfinished upload has the name of an archive: %s", name)
			}
		}
		up.Abort(ctx)
		// The name is free for a real upload afterwards.
		store(t, tg, "deskdb-backup-y.tar.gz.enc", []byte("complete"))
	})
}

// Files that are not DeskDB's are never touched by what retention does:
// deleting an archive by name removes that archive only, and OwnArchive tells
// retention which listed names it may consider.
func TestConformanceForeignFilesAreLeftAlone(t *testing.T) {
	forEachKind(t, func(t *testing.T, fx fixture) {
		ctx := context.Background()
		tg := fx.tg
		if err := tg.Check(ctx); err != nil {
			t.Fatal(err)
		}
		fx.foreign("holiday-photos.zip")
		fx.foreign("deskdb-notes.txt")
		store(t, tg, "deskdb-backup-1.tar.gz", []byte("one"))
		store(t, tg, "deskdb-backup-2.tar.gz", []byte("two"))
		var own []string
		for _, name := range listNames(t, tg) {
			if targets.OwnArchive(name) {
				own = append(own, name)
			}
		}
		if !slices.Equal(own, []string{"deskdb-backup-1.tar.gz", "deskdb-backup-2.tar.gz"}) {
			t.Fatalf("own archives %v", own)
		}
		for _, name := range own {
			if err := tg.Delete(ctx, name); err != nil {
				t.Fatal(err)
			}
		}
		left := fx.stray()
		slices.Sort(left)
		if !slices.Equal(left, []string{"deskdb-notes.txt", "holiday-photos.zip"}) {
			t.Fatalf("left after deleting the archives: %v", left)
		}
	})
}

func TestConformanceProbePassesAndCleansUp(t *testing.T) {
	forEachKind(t, func(t *testing.T, fx fixture) {
		if err := targets.Probe(context.Background(), fx.tg); err != nil {
			t.Fatal(err)
		}
		if got := fx.stray(); len(got) != 0 {
			t.Fatalf("the probe left %v", got)
		}
	})
}

func TestOwnArchive(t *testing.T) {
	for name, want := range map[string]bool{
		"deskdb-backup-20261205T010203Z-abcd1234.tar.gz.enc": true, "deskdb-backup-x": true,
		"deskdb-test-1.txt": false, "other.tar.gz": false, "deskdb-backup-../x": false, ".deskdb-backup-x": false, "": false,
	} {
		if got := targets.OwnArchive(name); got != want {
			t.Errorf("OwnArchive(%q) = %v", name, got)
		}
	}
}

func TestSFTPRefusesAnUnpinnedHostKeyAndShowsTheFingerprint(t *testing.T) {
	srv, err := sftptest.New("alice", "pw")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	// Another server's fingerprint is pinned.
	other, _ := sftptest.New("alice", "pw")
	defer other.Close()
	tg := sftpTarget(t, srv, filepath.Join(t.TempDir(), "d"))
	bad, err := targets.NewSFTP(targets.SFTPConfig{Host: "127.0.0.1", Port: portOf(srv.Addr), User: "alice", Password: "pw", HostKey: other.Fingerprint})
	if err != nil {
		t.Fatal(err)
	}
	err = targets.Probe(context.Background(), bad)
	var pe *targets.ProbeError
	var hk *targets.HostKeyError
	if !errors.As(err, &pe) || pe.Step != targets.StepConnect || !errors.As(err, &hk) {
		t.Fatalf("probe error %v", err)
	}
	if hk.Presented != srv.Fingerprint || hk.Pinned != other.Fingerprint {
		t.Fatalf("host key error %+v, server %s", hk, srv.Fingerprint)
	}
	if err := targets.Probe(context.Background(), tg); err != nil {
		t.Fatalf("with the right key: %v", err)
	}
	if _, err := targets.NewSFTP(targets.SFTPConfig{Host: "h", User: "u", Password: "p"}); err == nil {
		t.Fatal("a target without a pinned host key was accepted")
	}
}

func portOf(addr string) int {
	_, p, _ := strings.Cut(addr, ":")
	n := 0
	for _, c := range p {
		n = n*10 + int(c-'0')
	}
	return n
}

func TestSFTPWrongPasswordAndPrivateKey(t *testing.T) {
	srv, _ := sftptest.New("alice", "pw")
	defer srv.Close()
	bad, _ := targets.NewSFTP(targets.SFTPConfig{Host: "127.0.0.1", Port: portOf(srv.Addr), User: "alice", Password: "nope", HostKey: srv.Fingerprint})
	err := targets.Probe(context.Background(), bad)
	if err == nil || !strings.Contains(err.Error(), "connect: ") || !strings.Contains(err.Error(), "sign in") {
		t.Fatalf("wrong password: %v", err)
	}
	// Key login.
	pemKey, pub := newKey(t)
	srv.PublicKey = pub
	srv.Password = ""
	tg, err := targets.NewSFTP(targets.SFTPConfig{Host: "127.0.0.1", Port: portOf(srv.Addr), User: "alice", PrivateKey: pemKey, HostKey: srv.Fingerprint, Dir: filepath.Join(t.TempDir(), "k")})
	if err != nil {
		t.Fatal(err)
	}
	if err := targets.Probe(context.Background(), tg); err != nil {
		t.Fatalf("key login: %v", err)
	}
}

func newKey(t *testing.T) (string, ssh.PublicKey) {
	t.Helper()
	return genKey(t)
}

func TestWebDAVExplainsWhatIsWrong(t *testing.T) {
	root := t.TempDir()
	srv := webdavtest.New(root, "alice", "pw")
	defer srv.Close()
	bad, _ := targets.NewWebDAV(targets.WebDAVConfig{URL: srv.URL + "/b", User: "alice", Password: "wrong"})
	err := targets.Probe(context.Background(), bad)
	var pe *targets.ProbeError
	if !errors.As(err, &pe) || pe.Step != targets.StepConnect || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "user and password") {
		t.Fatalf("wrong password: %v", err)
	}
	if _, err := targets.NewWebDAV(targets.WebDAVConfig{URL: "http://nas.example.org/dav", User: "a", Password: "p"}); err == nil ||
		!strings.Contains(err.Error(), "https") {
		t.Fatalf("a password over plain http to another host: %v", err)
	}
	if _, err := targets.NewWebDAV(targets.WebDAVConfig{URL: "https://u:p@nas.example.org/dav"}); err == nil {
		t.Fatal("credentials in the URL were accepted")
	}
	// The location never shows credentials.
	good, _ := targets.NewWebDAV(targets.WebDAVConfig{URL: srv.URL + "/b/", User: "alice", Password: "pw"})
	if loc := good.Location("a.tar.gz"); strings.Contains(loc, "pw") || strings.Contains(loc, "alice") || !strings.HasSuffix(loc, "/b/a.tar.gz") {
		t.Fatalf("location %q", loc)
	}
}

func TestBuildAndValidate(t *testing.T) {
	ctx := context.Background()
	if _, err := targets.Build(ctx, "local", map[string]string{"dir": "relative"}, targets.Options{}); err == nil {
		t.Fatal("a relative directory was accepted")
	}
	if _, err := targets.Build(ctx, "ftp", nil, targets.Options{}); err == nil {
		t.Fatal("an unknown kind was accepted")
	}
	if _, err := targets.Build(ctx, "sftp", map[string]string{"host": "h", "user": "u", "password": "p", "hostKey": "nope"}, targets.Options{}); err == nil {
		t.Fatal("a bad fingerprint was accepted")
	}
	var fe *targets.FieldError
	if err := targets.Validate("s3", map[string]string{"bucket": "ok-bucket", "accessKeyId": "x"}); !errors.As(err, &fe) || fe.Field != "secretAccessKey" {
		t.Fatalf("half a key pair: %v", err)
	}
	if err := targets.Validate("webdav", map[string]string{"url": "https://x.example/dav", "bogus": "1"}); err == nil {
		t.Fatal("an unknown field was accepted")
	}
	tg, err := targets.Build(ctx, "local", map[string]string{"dir": "/tmp/x"}, targets.Options{})
	if err != nil || tg.Kind() != targets.KindLocal {
		t.Fatalf("%v %v", tg, err)
	}
	if !targets.IsRemote("sftp") || targets.IsRemote("local") || targets.IsRemote("zzz") {
		t.Fatal("IsRemote")
	}
}

func TestS3ReportsVersioningAndObjectLock(t *testing.T) {
	srv := s3test.New("bkt")
	defer srv.Close()
	tg := newS3(t, srv, "")
	p, err := tg.Protection(context.Background())
	if err != nil || !p.Known || p.Versioning || p.ObjectLock {
		t.Fatalf("plain bucket: %+v %v", p, err)
	}
	srv.Versioning, srv.ObjectLock = true, true
	p, err = tg.Protection(context.Background())
	if err != nil || !p.Known || !p.Versioning || !p.ObjectLock {
		t.Fatalf("protected bucket: %+v %v", p, err)
	}
}
