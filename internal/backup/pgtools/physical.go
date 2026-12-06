package pgtools

// M5-S12: the programs of physical backups (docs/PITR.md): pg_basebackup
// takes a base backup over a replication connection, pg_verifybackup checks
// it against its manifest and parses its WAL with pg_waldump, which must sit
// in the same directory.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ErrPhysicalNotFound means pg_basebackup, pg_verifybackup or pg_waldump is
// missing.
var ErrPhysicalNotFound = errors.New("pgtools: a program of physical backups was not found")

// FindProgram finds a client program the way pg_amcheck is found: next to
// pg_dump (PgDump or the pg_dump in PATH), else in PATH.
func (t *Tools) FindProgram(name string) (string, error) {
	var dirs []string
	if t.PgDump != "" {
		dirs = append(dirs, filepath.Dir(t.PgDump))
	} else if p, err := exec.LookPath("pg_dump"); err == nil {
		dirs = append(dirs, filepath.Dir(p))
	}
	for _, d := range dirs {
		cand := filepath.Join(d, name)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() && st.Mode().Perm()&0o111 != 0 {
			return cand, nil
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", &Error{Kind: ErrPhysicalNotFound, Msg: fmt.Sprintf("%s was not found next to pg_dump or in PATH; install the PostgreSQL client programs (postgresql-client-19)", name)}
}

// PhysicalInfo says where the physical backup programs are and which major
// version they have.
type PhysicalInfo struct {
	BaseBackup, VerifyBackup, WALDump string
	Major                             int
}

// CheckPhysical finds the three programs and reads their version. pg_waldump
// must be in the directory of pg_verifybackup, which runs it from there.
func (t *Tools) CheckPhysical(ctx context.Context) (*PhysicalInfo, error) {
	bb, err := t.FindProgram("pg_basebackup")
	if err != nil {
		return nil, err
	}
	vb, err := t.FindProgram("pg_verifybackup")
	if err != nil {
		return nil, err
	}
	wd := filepath.Join(filepath.Dir(vb), "pg_waldump")
	if st, err := os.Stat(wd); err != nil || st.IsDir() {
		return nil, &Error{Kind: ErrPhysicalNotFound, Msg: "pg_waldump was not found next to " + vb + "; pg_verifybackup needs it to check the WAL of a base backup"}
	}
	major, err := programMajor(ctx, bb)
	if err != nil {
		return nil, err
	}
	vmajor, err := programMajor(ctx, vb)
	if err != nil {
		return nil, err
	}
	return &PhysicalInfo{BaseBackup: bb, VerifyBackup: vb, WALDump: wd, Major: min(major, vmajor)}, nil
}

// BaseBackupOptions describe one base backup.
type BaseBackupOptions struct {
	// ReplicationURL is the connection of a role with REPLICATION. Its
	// password goes in the environment, never on the command line.
	ReplicationURL string
	// Dir is created by pg_basebackup and must not exist.
	Dir string
	// Label names the backup in the server's backup history file.
	Label string
	// MaxRate limits the transfer, such as "32M"; empty means no limit.
	MaxRate string
}

// BaseBackup runs pg_basebackup in tar format, with the WAL streamed into
// the backup (pg_wal.tar.gz), compressed by the client with gzip at level 1
// and a manifest with SHA-256 checksums of every file. A fast checkpoint
// starts it at once.
func (t *Tools) BaseBackup(ctx context.Context, o BaseBackupOptions) error {
	path, err := t.FindProgram("pg_basebackup")
	if err != nil {
		return err
	}
	rt := &Tools{DatabaseURL: o.ReplicationURL}
	conn, env, err := rt.connection()
	if err != nil {
		return err
	}
	args := []string{
		"--dbname=" + conn, "--pgdata=" + o.Dir, "--format=tar", "--wal-method=stream",
		"--compress=client-gzip:1", "--checkpoint=fast", "--label=" + o.Label,
		"--manifest-checksums=SHA256", "--no-password",
	}
	if o.MaxRate != "" {
		args = append(args, "--max-rate="+o.MaxRate)
	}
	return t.run(ctx, "pg_basebackup", path, args, env, nil, nil)
}

// VerifyBackup runs pg_verifybackup on a base backup directory: every file
// against the manifest, and the WAL the backup needs, parsed with pg_waldump.
func (t *Tools) VerifyBackup(ctx context.Context, dir string) error {
	path, err := t.FindProgram("pg_verifybackup")
	if err != nil {
		return err
	}
	var out strings.Builder
	err = t.run(ctx, "pg_verifybackup", path, []string{dir}, nil, nil, &limited{w: &out, max: maxStderr})
	if err != nil && out.Len() > 0 {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(out.String()))
	}
	return err
}
