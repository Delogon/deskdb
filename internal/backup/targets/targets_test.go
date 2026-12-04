package targets_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/backup/targets/s3test"
)

func payload(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func store(t *testing.T, tg targets.Target, name string, data []byte) targets.Receipt {
	t.Helper()
	up, err := tg.Create(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	// Write in odd pieces so that parts are cut mid-write.
	for rest := data; len(rest) > 0; {
		n := min(len(rest), 7001)
		if _, err := up.Write(rest[:n]); err != nil {
			t.Fatal(err)
		}
		rest = rest[n:]
	}
	rec, err := up.Commit(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func read(t *testing.T, tg targets.Target, name string) []byte {
	t.Helper()
	r, size, err := tg.Open(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(b)) != size {
		t.Fatalf("size %d, read %d", size, len(b))
	}
	return b
}

func newS3(t *testing.T, srv *s3test.Server, prefix string) *targets.S3 {
	t.Helper()
	tg, err := targets.NewS3(context.Background(), targets.S3Config{
		Bucket: srv.Bucket, Endpoint: srv.URL, Region: "eu-test", Prefix: prefix,
		AccessKeyID: "AKIATEST", SecretAccessKey: "secret", PartSize: 20000,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tg
}

func TestLocalTargetStoresVerifiesListsAndDeletes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "backups")
	tg := &targets.Local{Dir: dir}
	if err := tg.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	data := payload(t, 100_000)
	rec := store(t, tg, "deskdb-backup-1.tar.gz", data)
	sum := sha256.Sum256(data)
	if rec.Size != int64(len(data)) || rec.SHA256 != hex.EncodeToString(sum[:]) || !rec.ChecksumVerified {
		t.Fatalf("receipt %+v", rec)
	}
	if !bytes.Equal(read(t, tg, "deskdb-backup-1.tar.gz"), data) {
		t.Fatal("content differs")
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o700 {
		t.Fatalf("directory mode %v", st.Mode().Perm())
	}
	objs, _ := tg.List(context.Background())
	if len(objs) != 1 || objs[0].Name != "deskdb-backup-1.tar.gz" {
		t.Fatalf("list %+v", objs)
	}
	if _, err := tg.Create(context.Background(), "deskdb-backup-1.tar.gz"); err == nil {
		t.Fatal("an existing archive was overwritten")
	}
	if err := tg.Delete(context.Background(), "deskdb-backup-1.tar.gz"); err != nil {
		t.Fatal(err)
	}
	if err := tg.Delete(context.Background(), "deskdb-backup-1.tar.gz"); err != nil {
		t.Fatalf("deleting a missing archive: %v", err)
	}
	if _, _, err := tg.Open(context.Background(), "deskdb-backup-1.tar.gz"); !errors.Is(err, targets.ErrNotFound) {
		t.Fatalf("open after delete: %v", err)
	}
}

func TestLocalAbortLeavesNothingBehind(t *testing.T) {
	tg := &targets.Local{Dir: t.TempDir()}
	up, err := tg.Create(context.Background(), "a.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = up.Write([]byte("partial"))
	up.Abort(context.Background())
	entries, _ := os.ReadDir(tg.Dir)
	if len(entries) != 0 {
		t.Fatalf("left behind: %v", entries)
	}
}

func TestNamesCannotEscapeTheTarget(t *testing.T) {
	tg := &targets.Local{Dir: t.TempDir()}
	for _, name := range []string{"../x", "a/b", "", ".hidden", strings.Repeat("a", 300)} {
		if _, err := tg.Create(context.Background(), name); err == nil {
			t.Errorf("accepted %q", name)
		}
		if _, _, err := tg.Open(context.Background(), name); err == nil {
			t.Errorf("opened %q", name)
		}
	}
}

func TestS3TargetStreamsMultipartAndVerifies(t *testing.T) {
	srv := s3test.New("bkt")
	defer srv.Close()
	tg := newS3(t, srv, "/deskdb/")
	if err := tg.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	data := payload(t, 95_000) // five parts of 20000
	rec := store(t, tg, "deskdb-backup-1.tar.gz", data)
	sum := sha256.Sum256(data)
	if rec.Size != int64(len(data)) || rec.SHA256 != hex.EncodeToString(sum[:]) || !rec.ChecksumVerified {
		t.Fatalf("receipt %+v", rec)
	}
	if srv.Parts() != 5 {
		t.Fatalf("parts %d", srv.Parts())
	}
	if keys := srv.Keys(); len(keys) != 1 || keys[0] != "deskdb/deskdb-backup-1.tar.gz" {
		t.Fatalf("keys %v", keys)
	}
	if !bytes.Equal(read(t, tg, "deskdb-backup-1.tar.gz"), data) {
		t.Fatal("content differs")
	}
	if srv.AccessKeys()["AKIATEST"] == 0 {
		t.Fatalf("the configured credentials were not used: %v", srv.AccessKeys())
	}
	srv.Put("deskdb/sub/other", []byte("x"))
	objs, err := tg.List(context.Background())
	if err != nil || len(objs) != 1 || objs[0].Name != "deskdb-backup-1.tar.gz" || objs[0].Size != int64(len(data)) {
		t.Fatalf("list %+v %v", objs, err)
	}
	if err := tg.Delete(context.Background(), "deskdb-backup-1.tar.gz"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tg.Open(context.Background(), "deskdb-backup-1.tar.gz"); !errors.Is(err, targets.ErrNotFound) {
		t.Fatalf("open after delete: %v", err)
	}
	if srv.OpenUploads() != 0 {
		t.Fatal("an upload is still open")
	}
}

func TestS3FailedPartAbortsTheUpload(t *testing.T) {
	srv := s3test.New("bkt")
	defer srv.Close()
	tg := newS3(t, srv, "")
	srv.FailParts = 100
	up, err := tg.Create(context.Background(), "a.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	var werr error
	for i := 0; i < 10 && werr == nil; i++ {
		_, werr = up.Write(payload(t, 10_000))
	}
	if werr == nil {
		t.Fatal("a failed part did not fail the write")
	}
	if _, err := up.Commit(context.Background()); err == nil {
		t.Fatal("commit succeeded after a failed part")
	}
	if srv.OpenUploads() != 0 || len(srv.Keys()) != 0 {
		t.Fatalf("left behind: uploads %d, keys %v", srv.OpenUploads(), srv.Keys())
	}
}

func TestS3VerificationCatchesAShortObject(t *testing.T) {
	srv := s3test.New("bkt")
	defer srv.Close()
	srv.Corrupt = true
	tg := newS3(t, srv, "")
	up, _ := tg.Create(context.Background(), "a.tar.gz")
	_, _ = up.Write(payload(t, 30_000))
	if _, err := up.Commit(context.Background()); err == nil || !strings.Contains(err.Error(), "verify") {
		t.Fatalf("a short object passed verification: %v", err)
	}
	if len(srv.Keys()) != 0 {
		t.Fatal("the bad object was kept")
	}
}

func TestS3WithoutServerChecksumComparesTheSize(t *testing.T) {
	srv := s3test.New("bkt")
	defer srv.Close()
	srv.OmitChecksums = true
	tg := newS3(t, srv, "")
	rec := store(t, tg, "a.tar.gz", payload(t, 30_000))
	if rec.ChecksumVerified {
		t.Fatal("a checksum that the server did not give was reported verified")
	}
}
