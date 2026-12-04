package attachments

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"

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
	if err := os.MkdirAll(s.directory, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(s.directory)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	key = filepath.FromSlash(key)
	if err := root.MkdirAll(filepath.Dir(key), 0700); err != nil {
		return err
	}
	f, err := root.OpenFile(key, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(f, contents)
	if err := errors.Join(copyErr, f.Close()); err != nil {
		_ = root.Remove(key)
		return err
	}
	return nil
}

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
