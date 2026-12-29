// Package hba writes the pg_hba.conf include file of the database logins that
// DeskDB makes for other programs (docs/POSTGRES.md). The main pg_hba.conf
// (deploy/postgres-conf/pg_hba.conf, or the one of the all-in-one image) reads
// it with include_if_exists, after the rules of DeskDB's own roles and before
// the final reject.
//
// A line that PostgreSQL cannot read keeps the old rules on reload but stops
// the server from starting, so every value is checked before it is written,
// and the file is replaced atomically.
package hba

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
)

// ReadRolePrefix begins the name of every role of a read connection. One rule
// admits all of them to DeskDB's database, so a new connection needs no new line.
const ReadRolePrefix = "deskdb_c_"

var (
	appDatabaseName = regexp.MustCompile(`^app_[a-z][a-z0-9_]{0,40}$`)
	appRoleName     = regexp.MustCompile(`^deskdb_a_[a-z2-7]{12}$`)
	plainName       = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)
)

// AppDatabase is one app database and the role that may sign in to it.
type AppDatabase struct {
	Database string
	Role     string
}

// Render returns the include file: one line per app database, then the line of
// the read roles on dataDB (DeskDB's own database). The order of apps does not
// matter. It fails on a name outside the rules, so that nothing from a row in
// the database can widen a rule.
func Render(dataDB string, apps []AppDatabase) ([]byte, error) {
	db, err := databaseField(dataDB)
	if err != nil {
		return nil, err
	}
	sorted := slices.Clone(apps)
	slices.SortFunc(sorted, func(a, b AppDatabase) int { return strings.Compare(a.Database, b.Database) })

	var out bytes.Buffer
	out.WriteString("# Written by DeskDB (deskdb maintain). Changes made here are lost.\n")
	for i, a := range sorted {
		switch {
		case !appDatabaseName.MatchString(a.Database):
			return nil, fmt.Errorf("pg_hba: %q is not the name of an app database", a.Database)
		case !appRoleName.MatchString(a.Role):
			return nil, fmt.Errorf("pg_hba: %q is not the name of an app database's role", a.Role)
		case i > 0 && sorted[i-1].Database == a.Database:
			return nil, fmt.Errorf("pg_hba: app database %q is listed twice", a.Database)
		}
		fmt.Fprintf(&out, "hostssl %s %s all scram-sha-256\n", a.Database, a.Role)
	}
	fmt.Fprintf(&out, "hostssl %s /^%s all scram-sha-256\n", db, ReadRolePrefix)
	return out.Bytes(), nil
}

// databaseField quotes a database name for pg_hba.conf where it has to. A
// quoted keyword ("all", "replication") is a plain name there; a leading slash
// makes a regular expression even when quoted, so it is refused.
func databaseField(name string) (string, error) {
	if name == "" || len(name) > 63 || strings.HasPrefix(name, "/") ||
		strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r == 0x7f || r == '"' }) {
		return "", fmt.Errorf("pg_hba: the database name %q cannot be written to pg_hba.conf", name)
	}
	switch name {
	case "all", "sameuser", "samerole", "samegroup", "replication":
		return `"` + name + `"`, nil
	}
	if plainName.MatchString(name) {
		return name, nil
	}
	return `"` + name + `"`, nil
}

// Write replaces the include file at path. PostgreSQL never sees half a file:
// the content goes to a temporary file in the same directory, which is then
// renamed. The file is readable by everyone (it names databases and roles, no
// secret), because PostgreSQL runs as another user than the writer.
func Write(path string, content []byte) (err error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("pg_hba: %w", err)
	}
	defer func() {
		if rerr := os.Remove(tmp.Name()); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) && err == nil {
			err = fmt.Errorf("pg_hba: %w", rerr)
		}
	}()
	_, werr := tmp.Write(content)
	if err := errors.Join(werr, tmp.Chmod(0o644), tmp.Sync(), tmp.Close()); err != nil {
		return fmt.Errorf("pg_hba: write %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("pg_hba: %w", err)
	}
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("pg_hba: %w", err)
	}
	if err := errors.Join(d.Sync(), d.Close()); err != nil {
		return fmt.Errorf("pg_hba: sync %s: %w", dir, err)
	}
	return nil
}

// Querier is a connection or pool of the owner role.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Reload makes PostgreSQL read its configuration again. The owner role needs
// EXECUTE on pg_reload_conf(), which the deploy files grant (docs/POSTGRES.md).
// PostgreSQL keeps the old rules when a file has an error, and reports that in
// its log only.
func Reload(ctx context.Context, q Querier) error {
	var ok bool
	if err := q.QueryRow(ctx, "SELECT pg_catalog.pg_reload_conf()").Scan(&ok); err != nil {
		return fmt.Errorf("pg_hba: reload PostgreSQL's configuration: %w", err)
	}
	if !ok {
		return errors.New("pg_hba: PostgreSQL did not accept the request to reload its configuration")
	}
	return nil
}

// File is the include file of one server. Use one File per process: it
// serialises its writers.
type File struct {
	// Path is the include file (DESKDB_PGCONN_HBA_FILE).
	Path string
	// DataDB is DeskDB's own database, current_database() of the owner.
	DataDB string

	mu sync.Mutex
}

// Sync renders, writes and reloads. list is called while the file is locked,
// so that of two concurrent changes the later list is the one that stays.
func (f *File) Sync(ctx context.Context, q Querier, list func(context.Context) ([]AppDatabase, error)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	apps, err := list(ctx)
	if err != nil {
		return fmt.Errorf("pg_hba: list the app databases: %w", err)
	}
	content, err := Render(f.DataDB, apps)
	if err != nil {
		return err
	}
	if err := Write(f.Path, content); err != nil {
		return err
	}
	return Reload(ctx, q)
}
