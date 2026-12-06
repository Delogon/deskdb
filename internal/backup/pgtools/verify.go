package pgtools

// What restore verification needs from the client programs (M5-S06):
// `pg_restore --list` to read an archive's dump, a restore into a scratch
// database, and `pg_amcheck` to check that copy.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ErrAmcheckNotFound means pg_amcheck is not installed next to pg_dump or in PATH.
var ErrAmcheckNotFound = errors.New("pgtools: pg_amcheck not found")

// WithDatabase returns tools that talk to the same server as t but to
// another database. The programs found and the version check are shared.
func (t *Tools) WithDatabase(name string) (*Tools, error) {
	raw, err := DatabaseURLFor(t.DatabaseURL, name)
	if err != nil {
		return nil, err
	}
	c := *t
	c.DatabaseURL = raw
	return &c, nil
}

// DatabaseURLFor returns the connection URL raw with another database name,
// keeping the server, the credentials and the parameters.
func DatabaseURLFor(raw, name string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		// Never echo the URL: it carries the password.
		return "", errors.New("pgtools: the database URL is not a postgres:// URL")
	}
	u.Path = "/" + name
	u.RawPath = ""
	return u.String(), nil
}

// List runs `pg_restore --list` on a custom-format dump read from r and
// returns the number of entries of its table of contents. pg_restore parses
// the whole table of contents, so a dump that is not a pg_dump archive, was
// cut short or is damaged at its start fails.
func (t *Tools) List(ctx context.Context, r io.Reader) (entries int, err error) {
	path, err := t.find("pg_restore", t.PgRestore, "DESKDB_PG_RESTORE")
	if err != nil {
		return 0, err
	}
	var out countLines
	if err := t.run(ctx, "pg_restore", path, []string{"--list"}, nil, r, &out); err != nil {
		return 0, err
	}
	return out.entries, nil
}

// ListText runs `pg_restore --list` on a custom-format dump read from r and
// returns the table of contents as text, in the form `--use-list` reads.
func (t *Tools) ListText(ctx context.Context, r io.Reader) (string, error) {
	path, err := t.find("pg_restore", t.PgRestore, "DESKDB_PG_RESTORE")
	if err != nil {
		return "", err
	}
	var out bytes.Buffer
	if err := t.run(ctx, "pg_restore", path, []string{"--list"}, nil, r, &out); err != nil {
		return "", err
	}
	return out.String(), nil
}

// countLines counts the lines of pg_restore --list that are entries, not
// comments (";").
type countLines struct {
	entries int
	partial []byte
}

func (c *countLines) Write(p []byte) (int, error) {
	data := append(c.partial, p...)
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		if line := data[:i]; len(line) > 0 && line[0] != ';' {
			c.entries++
		}
		data = data[i+1:]
	}
	c.partial = append(c.partial[:0], data...)
	return len(p), nil
}

// FindAmcheck finds pg_amcheck the way pg_dump is found: the explicit path,
// else the directory of the pg_dump that is used (PgDump or DESKDB_PG_DUMP's
// directory), else PATH.
func (t *Tools) FindAmcheck() (string, error) {
	if t.PgAmcheck != "" {
		if st, err := os.Stat(t.PgAmcheck); err != nil || st.IsDir() {
			return "", &Error{Kind: ErrAmcheckNotFound, Msg: fmt.Sprintf("%q is not a program (pg_amcheck not found)", t.PgAmcheck)}
		}
		return t.PgAmcheck, nil
	}
	if dump := t.PgDump; dump != "" {
		cand := filepath.Join(filepath.Dir(dump), "pg_amcheck")
		if st, err := os.Stat(cand); err == nil && !st.IsDir() && st.Mode().Perm()&0o111 != 0 {
			return cand, nil
		}
	}
	if p, err := exec.LookPath("pg_amcheck"); err == nil {
		return p, nil
	}
	return "", &Error{Kind: ErrAmcheckNotFound, Msg: "pg_amcheck was not found next to pg_dump or in PATH; install the PostgreSQL client tools that include it (postgresql-client-19)"}
}

// Amcheck runs pg_amcheck with --heapallindexed on the database t points at,
// checking every heap relation and B-tree index, and returns what it printed
// when it found corruption. The amcheck extension must be installed in the
// database. The error is nil when nothing was found.
func (t *Tools) Amcheck(ctx context.Context) (output string, err error) {
	path, err := t.FindAmcheck()
	if err != nil {
		return "", err
	}
	conn, env, err := t.connection()
	if err != nil {
		return "", err
	}
	var out strings.Builder
	// pg_amcheck has no --dbname: the database, a connection string here, is
	// its one operand.
	args := []string{"--heapallindexed", "--", conn}
	err = t.run(ctx, "pg_amcheck", path, args, env, nil, &limited{w: &out, max: maxStderr})
	return out.String(), err
}

// limited writes at most max bytes and swallows the rest.
type limited struct {
	w   *strings.Builder
	max int
}

func (l *limited) Write(p []byte) (int, error) {
	if room := l.max - l.w.Len(); room > 0 {
		l.w.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}
