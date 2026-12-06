package targets_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/backup/targets/sftptest"
	"github.com/Delogon/deskdb/internal/tlsseen"
)

// M5-S15: an SFTP target records its SSH key exchange, and "require hybrid"
// applies to it as well.
func TestSFTPRecordsTheKeyExchange(t *testing.T) {
	srv, err := sftptest.New("alice", "pw")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	tg := sftpTarget(t, srv, filepath.Join(t.TempDir(), "d"))
	if err := targets.Probe(context.Background(), tg); err != nil {
		t.Fatal(err)
	}
	var got *tlsseen.Observation
	for _, o := range tlsseen.Default.Snapshot() {
		if o.Class == tlsseen.ClassBackupSFTP && o.Destination == "127.0.0.1" {
			got = &o
		}
	}
	if got == nil || got.Transport != tlsseen.TransportSSH || !got.Hybrid || !strings.HasPrefix(got.Group, "mlkem768x25519") {
		t.Fatalf("recorded: %+v", got)
	}
}

func TestSFTPRequireHybridRefusesAClassicalKeyExchange(t *testing.T) {
	// The test server and the client both offer the hybrid, so the policy
	// passes; what the policy does with a classical kex is tested in tlsseen.
	tlsseen.Default.SetRequire(tlsseen.ClassBackupSFTP, func() bool { return true })
	t.Cleanup(func() { tlsseen.Default.SetRequire(tlsseen.ClassBackupSFTP, nil) })
	srv, err := sftptest.New("alice", "pw")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if err := targets.Probe(context.Background(), sftpTarget(t, srv, filepath.Join(t.TempDir(), "d"))); err != nil {
		t.Fatalf("a hybrid ssh key exchange with the policy on: %v", err)
	}
}

// With the policy on, a server that offers only a classical key exchange fails
// the negotiation: no credentials are sent to it.
func TestSFTPRequireHybridFailsBeforeAuthentication(t *testing.T) {
	tlsseen.Default.SetRequire(tlsseen.ClassBackupSFTP, func() bool { return true })
	t.Cleanup(func() { tlsseen.Default.SetRequire(tlsseen.ClassBackupSFTP, nil) })
	srv, err := sftptest.New("alice", "pw")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.OnlyKeyExchanges("curve25519-sha256")
	if err := targets.Probe(context.Background(), sftpTarget(t, srv, filepath.Join(t.TempDir(), "d"))); err == nil {
		t.Fatal("a classical key exchange with the policy on was accepted")
	} else if !tlsseen.IsRequireError(err) {
		t.Fatalf("the error does not name the policy: %v", err)
	}
	if n := srv.AuthAttempts.Load(); n != 0 {
		t.Fatalf("the server saw %d login attempts; credentials must not be sent", n)
	}
}
