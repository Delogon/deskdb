package attachments

import (
	"context"
	"io"
	"os"
)

// Blob storage for other modules that keep files beside attachments, such as
// base snapshots (#84). Keys are chosen by the caller, never by a client, and
// live in the same backend (local directory or S3) as attachments.

// PutBlob stores contents under key. A local key that exists is an error.
func (s *Service) PutBlob(ctx context.Context, key, contentType string, contents io.ReadSeeker, size int64) error {
	return s.store.put(ctx, key, contentType, contents, size)
}

// OpenBlob opens a stored object. A missing object returns os.ErrNotExist.
func (s *Service) OpenBlob(ctx context.Context, key string) (io.ReadCloser, error) {
	return s.store.open(ctx, key)
}

// DeleteBlob removes a stored object; a missing one is not an error.
func (s *Service) DeleteBlob(ctx context.Context, key string) error {
	return s.store.delete(ctx, key)
}

// CopyBlob duplicates an object, or returns os.ErrNotExist.
func (s *Service) CopyBlob(ctx context.Context, from, to, contentType string) error {
	return s.store.copy(ctx, from, to, contentType)
}

// Backend reports "local" or "s3", with the S3 settings, for code that must
// know whether files can be read from the data directory.
func (s *Service) Backend() (backend, bucket, endpoint, region string) {
	c := s.config
	if c.Backend == "" {
		return "local", "", "", ""
	}
	return c.Backend, c.S3Bucket, c.S3Endpoint, c.S3Region
}

var _ = os.ErrNotExist
