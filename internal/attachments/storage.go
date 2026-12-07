package attachments

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"

	"github.com/Delogon/deskdb/internal/tlsseen"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// storage holds files outside the database. Callers use server-generated keys
// and never supply a filename as a storage path.
type storage interface {
	put(ctx context.Context, key, contentType string, contents io.ReadSeeker, size int64) error
	open(ctx context.Context, key string) (io.ReadCloser, error)
	delete(ctx context.Context, key string) error
	// copy duplicates a stored object without fetching it through the server
	// when the backend can, as S3 can.
	copy(ctx context.Context, from, to, contentType string) error
	// ping checks that the storage can be reached.
	ping(ctx context.Context) error
}

type localStorage struct {
	directory string
}

func (s localStorage) put(_ context.Context, key, _ string, contents io.ReadSeeker, _ int64) error {
	root, err := s.openRootCreate()
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	key = filepath.FromSlash(key)
	tmp, _, err := stageTemp(root, key, contents)
	if err != nil {
		return err
	}
	defer func() { _ = root.Remove(tmp) }()
	// A hard link fails when the key exists, as O_EXCL did. Where links are
	// not supported, a rename after a check does the same for fresh keys.
	if err := root.Link(tmp, key); err != nil {
		if errors.Is(err, os.ErrExist) {
			return err
		}
		if _, statErr := root.Lstat(key); statErr == nil {
			return fmt.Errorf("attachments: %s: %w", key, os.ErrExist)
		}
		return root.Rename(tmp, key)
	}
	return nil
}

// openRootCreate opens the storage directory, creating it first.
func (s localStorage) openRootCreate() (*os.Root, error) {
	if err := os.MkdirAll(s.directory, 0700); err != nil {
		return nil, err
	}
	return os.OpenRoot(s.directory)
}

// stageTemp copies contents into a temporary file next to key (in root) and
// returns its name and the SHA-256 of what was written. The file is synced
// and closed; the caller links or renames it into place, or removes it. The
// file is written under a temporary name and appears under its key only when
// complete, so a reader (a backup walking the directory) never sees half a
// file. Backups skip the temporary names.
func stageTemp(root *os.Root, key string, contents io.Reader) (tmp, sum string, err error) {
	if err := root.MkdirAll(filepath.Dir(key), 0700); err != nil {
		return "", "", err
	}
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return "", "", err
	}
	tmp = filepath.Join(filepath.Dir(key), UploadTempPrefix+hex.EncodeToString(suffix))
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", "", err
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(f, h), contents)
	if err := errors.Join(copyErr, f.Sync(), f.Close()); err != nil {
		_ = root.Remove(tmp)
		return "", "", err
	}
	return tmp, hex.EncodeToString(h.Sum(nil)), nil
}

// UploadTempPrefix starts the name of a local file that is still being
// written. Such files are not attachments yet.
const UploadTempPrefix = ".upload-"

func (s localStorage) open(_ context.Context, key string) (io.ReadCloser, error) {
	root, err := os.OpenRoot(s.directory)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.Open(filepath.FromSlash(key))
}

func (s localStorage) copy(ctx context.Context, from, to, contentType string) error {
	root, err := os.OpenRoot(s.directory)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	contents, err := root.Open(filepath.FromSlash(from))
	if errors.Is(err, os.ErrNotExist) {
		return os.ErrNotExist
	}
	if err != nil {
		return err
	}
	defer func() { _ = contents.Close() }()
	info, err := contents.Stat()
	if err != nil {
		return err
	}
	return s.put(ctx, to, contentType, contents, info.Size())
}

func (s localStorage) delete(_ context.Context, key string) error {
	root, err := os.OpenRoot(s.directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	err = root.Remove(filepath.FromSlash(key))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

type s3Storage struct {
	client *s3.Client
	bucket string
}

func newS3(ctx context.Context, bucket, endpoint, region string) (s3Storage, error) {
	var options []func(*awsconfig.LoadOptions) error
	if region != "" {
		options = append(options, awsconfig.WithRegion(region))
	}
	// M5-S15: the handshake's key exchange group is recorded, and the policy applies.
	options = append(options, awsconfig.WithHTTPClient(tlsseen.AWSClient(tlsseen.ClassAttachments)))
	cfg, err := awsconfig.LoadDefaultConfig(ctx, options...)
	if err != nil {
		return s3Storage{}, fmt.Errorf("attachments: load S3 config: %w", err)
	}
	client := s3.NewFromConfig(cfg, func(opts *s3.Options) {
		if endpoint != "" {
			opts.BaseEndpoint = aws.String(endpoint)
			opts.UsePathStyle = true
			opts.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
			opts.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
		}
	})
	return s3Storage{client: client, bucket: bucket}, nil
}

func (s s3Storage) put(ctx context.Context, key, contentType string, contents io.ReadSeeker, size int64) error {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(key), ContentType: aws.String(contentType),
		Body: contents, ContentLength: aws.Int64(size),
	})
	return err
}

func (s s3Storage) open(ctx context.Context, key string) (io.ReadCloser, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(key),
	})
	var missing *types.NoSuchKey
	if errors.As(err, &missing) {
		return nil, os.ErrNotExist
	}
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (s s3Storage) copy(ctx context.Context, from, to, contentType string) error {
	_, err := s.client.CopyObject(ctx, &s3.CopyObjectInput{
		Bucket:            aws.String(s.bucket),
		Key:               aws.String(to),
		CopySource:        aws.String(url.PathEscape(s.bucket + "/" + from)),
		ContentType:       aws.String(contentType),
		MetadataDirective: types.MetadataDirectiveReplace,
	})
	var missing *types.NoSuchKey
	if errors.As(err, &missing) {
		return os.ErrNotExist
	}
	return err
}

func (s s3Storage) delete(ctx context.Context, key string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(key),
	})
	return err
}

// ping checks that the storage can be reached, for /readyz.
func (s localStorage) ping(_ context.Context) error {
	if err := os.MkdirAll(s.directory, 0700); err != nil {
		return err
	}
	info, err := os.Stat(s.directory)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", s.directory)
	}
	return nil
}

func (s s3Storage) ping(ctx context.Context) error {
	_, err := s.client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(s.bucket)})
	return err
}
