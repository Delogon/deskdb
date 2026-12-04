// Package targets stores backup archives (#83): a directory on the server's
// disk, or an S3-compatible bucket. Both take the archive as a stream, check
// size and checksum when it is complete, and list, open and delete what they
// hold, which is all that retention and the admin panel need.
package targets

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"time"
)

// Target kinds.
const (
	KindLocal = "local"
	KindS3    = "s3"
)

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
	// Kind is KindLocal or KindS3.
	Kind() string
	// Location names where an archive is, for people: a path or an s3 URL.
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
