// Package targets stores backup archives (#83, M5-S07): a directory on the
// server's disk, an S3-compatible bucket, an SFTP server or a WebDAV
// collection. Every target takes the archive as a stream, check size and
// checksum when it is complete, and list, open and delete what they hold,
// which is all that retention and the admin panel need.
//
// # Contract for every target
//
//   - Create starts an upload under a name that does not exist yet. Nothing
//     that looks like an archive is visible until Commit succeeded: the bytes
//     go to a temporary name (".deskdb-partial-*", never listed) or into a
//     multipart upload, and are renamed or completed at the end. Commit reads
//     back or compares what arrived (size and SHA-256, or the checksum the
//     service reports) before the archive becomes visible under its name.
//   - Abort, or a process that dies, leaves nothing that List returns.
//   - List returns the regular objects of the target's folder whose names do
//     not start with a dot. It may return objects that are not DeskDB's;
//     retention only ever deletes names it recorded itself (OwnArchive).
//   - Delete of a missing archive is not an error.
//   - A target never retries or reconnects behind the caller's back: errors
//     are returned with the step that failed, as written for an admin.
//
// Test runs the same write, read back, delete cycle for every kind and is
// what the admin panel's "Test" button shows. Build makes a Target from the
// plain field values the admin panel stores (see Kinds).
//
// The shared conformance tests (conformance_test.go) run against every kind.
// A new kind is added by implementing Target, listing its fields in Kinds
// and adding it to the conformance table.
package targets

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
)

// Target kinds.
const (
	KindLocal  = "local"
	KindS3     = "s3"
	KindSFTP   = "sftp"
	KindWebDAV = "webdav"
)

// ArchivePrefix starts the name of every archive DeskDB writes.
const ArchivePrefix = "deskdb-backup-"

// OwnArchive reports whether name is the name of an archive DeskDB wrote.
// Retention deletes only such names, so that a folder shared with other
// files, or a bucket prefix used for something else, is never touched.
func OwnArchive(name string) bool {
	return strings.HasPrefix(name, ArchivePrefix) && ValidName(name) == nil
}

// Protection says how well a target protects stored archives from being
// deleted or overwritten by mistake or by an attacker who holds the target's
// credentials. Only S3 can tell.
type Protection struct {
	// Known is false when the service did not say, or the credentials may not
	// ask.
	Known bool
	// Versioning is true when old versions of an object are kept.
	Versioning bool
	// ObjectLock is true when the bucket has Object Lock switched on.
	ObjectLock bool
}

// Protector is implemented by a target that can report its Protection.
type Protector interface {
	Protection(ctx context.Context) (Protection, error)
}

// Receipt is what a finished and verified upload reports.
type Receipt struct {
	// Size is the number of bytes stored.
	Size int64
	// SHA256 is the checksum of the stored bytes, in hex.
	SHA256 string
	// ChecksumVerified is false only when an S3 server gave no checksum for
	// the object, so that just its size could be compared.
	ChecksumVerified bool
}

// Object is a stored archive.
type Object struct {
	Name     string
	Size     int64
	Modified time.Time
}

// Upload is an archive being written. Write streams it out; Commit makes it
// visible under its name after checking what arrived; Abort throws it away.
// Exactly one of Commit and Abort is called.
type Upload interface {
	io.Writer
	Commit(ctx context.Context) (Receipt, error)
	Abort(ctx context.Context)
}

// Target is a place that keeps archives.
type Target interface {
	// Kind is one of the Kind constants.
	Kind() string
	// Location names where an archive is, for people: a path or a URL. It
	// never holds a secret.
	Location(name string) string
	// Create starts an upload under name. A name that exists is an error.
	Create(ctx context.Context, name string) (Upload, error)
	// Open reads an archive and reports its size. A missing one returns an
	// error that satisfies errors.Is(err, ErrNotFound).
	Open(ctx context.Context, name string) (io.ReadCloser, int64, error)
	// Delete removes an archive; a missing one is not an error.
	Delete(ctx context.Context, name string) error
	// List returns the archives the target holds.
	List(ctx context.Context) ([]Object, error)
	// Check reports whether the target can be written to.
	Check(ctx context.Context) error
}

// ErrNotFound is returned for an archive the target does not hold.
var ErrNotFound = errors.New("targets: no such archive")

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,200}$`)

// ValidName reports whether name is a safe archive name: letters, digits,
// dots, dashes and underscores, never a path.
func ValidName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("targets: %q is not a valid archive name", name)
	}
	return nil
}
