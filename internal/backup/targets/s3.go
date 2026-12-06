package targets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/url"
	"strings"

	"github.com/Delogon/deskdb/internal/tlsseen"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// S3Config describes a bucket. Backups have a target of their own: it need
// not be the bucket of the attachments.
type S3Config struct {
	Bucket   string
	Endpoint string // empty for AWS
	Region   string
	// Prefix is a folder in the bucket, without leading or trailing slash.
	Prefix string
	// AccessKeyID and SecretAccessKey are the credentials. Both empty uses
	// the AWS default chain (environment, shared files, instance role).
	AccessKeyID     string
	SecretAccessKey string
	// PartSize is the size of one multipart part. Default 16 MiB; S3 needs
	// at least 5 MiB for every part but the last.
	PartSize int
}

// S3 keeps archives in an S3-compatible bucket. An archive is streamed as a
// multipart upload, so memory use is one part whatever the archive's size.
type S3 struct {
	client *s3.Client
	cfg    S3Config
}

const (
	defaultPartSize = 16 << 20
	maxParts        = 10000
	// The part size doubles every partsPerStep parts, so an archive can grow
	// to about a terabyte within S3's limit of 10000 parts.
	partsPerStep = 2000
)

// NewS3 creates the client. It does not contact the bucket; Check does.
func NewS3(ctx context.Context, cfg S3Config) (*S3, error) {
	if cfg.Bucket == "" {
		return nil, errors.New("targets: no S3 bucket")
	}
	if cfg.Endpoint != "" {
		u, err := url.Parse(cfg.Endpoint)
		if err != nil || u.Host == "" {
			return nil, errors.New("targets: S3 endpoint must be an HTTP or HTTPS URL")
		}
		if err := CheckEndpointScheme(u); err != nil {
			return nil, fmt.Errorf("targets: S3 endpoint %s", err)
		}
	}
	cfg.Prefix = strings.Trim(cfg.Prefix, "/")
	if cfg.PartSize <= 0 {
		cfg.PartSize = defaultPartSize
	}
	region := cfg.Region
	if region == "" && cfg.Endpoint != "" {
		region = "us-east-1" // S3-compatible servers rarely care, the signature needs one
	}
	var options []func(*awsconfig.LoadOptions) error
	if region != "" {
		options = append(options, awsconfig.WithRegion(region))
	}
	if cfg.AccessKeyID != "" || cfg.SecretAccessKey != "" {
		creds := aws.Credentials{AccessKeyID: cfg.AccessKeyID, SecretAccessKey: cfg.SecretAccessKey, Source: "deskdb backup settings"}
		options = append(options, awsconfig.WithCredentialsProvider(aws.CredentialsProviderFunc(
			func(context.Context) (aws.Credentials, error) { return creds, nil })))
	}
	// M5-S15: the handshake's key exchange group is recorded, and the policy applies.
	options = append(options, awsconfig.WithHTTPClient(tlsseen.AWSClient(tlsseen.ClassBackupS3)))
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, options...)
	if err != nil {
		return nil, fmt.Errorf("targets: load S3 config: %w", err)
	}
	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		if cfg.Endpoint != "" {
			o.BaseEndpoint = aws.String(cfg.Endpoint)
			o.UsePathStyle = true
		}
		// Checksums are computed and sent explicitly where they matter.
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	return &S3{client: client, cfg: cfg}, nil
}

// Kind implements Target.
func (s *S3) Kind() string { return KindS3 }

func (s *S3) key(name string) string {
	if s.cfg.Prefix == "" {
		return name
	}
	return s.cfg.Prefix + "/" + name
}

// Location implements Target.
func (s *S3) Location(name string) string { return "s3://" + s.cfg.Bucket + "/" + s.key(name) }

// Check implements Target: the bucket must exist and accept the credentials.
func (s *S3) Check(ctx context.Context) error {
	_, err := s.client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(s.cfg.Bucket)})
	if err != nil {
		return fmt.Errorf("targets: bucket %s: %w", s.cfg.Bucket, err)
	}
	return nil
}

type s3Upload struct {
	s     *S3
	ctx   context.Context
	key   string
	id    *string
	buf   []byte
	parts []types.CompletedPart
	// sums holds the SHA-256 of each part, to compute the composite
	// checksum that S3 reports for a multipart object.
	sums  [][]byte
	whole hash.Hash
	n     int64
	err   error
}

// Create implements Target.
func (s *S3) Create(ctx context.Context, name string) (Upload, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	if _, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(s.cfg.Bucket), Key: aws.String(s.key(name))}); err == nil {
		return nil, fmt.Errorf("targets: %s already exists", s.Location(name))
	} else if !notFound(err) {
		return nil, fmt.Errorf("targets: look for %s: %w", s.Location(name), err)
	}
	out, err := s.client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: aws.String(s.cfg.Bucket), Key: aws.String(s.key(name)),
		ContentType:       aws.String("application/octet-stream"),
		ChecksumAlgorithm: types.ChecksumAlgorithmSha256,
	})
	if err != nil {
		return nil, fmt.Errorf("targets: start the upload to %s: %w", s.Location(name), err)
	}
	return &s3Upload{s: s, ctx: ctx, key: s.key(name), id: out.UploadId, whole: sha256.New()}, nil
}

func (u *s3Upload) partSize() int {
	step := min(len(u.parts)/partsPerStep, 6)
	return u.s.cfg.PartSize << step
}

func (u *s3Upload) Write(p []byte) (int, error) {
	if u.err != nil {
		return 0, u.err
	}
	total := len(p)
	for len(p) > 0 {
		room := u.partSize() - len(u.buf)
		take := min(room, len(p))
		u.buf = append(u.buf, p[:take]...)
		p = p[take:]
		if len(u.buf) >= u.partSize() {
			if u.err = u.flushPart(); u.err != nil {
				return total - len(p), u.err
			}
		}
	}
	return total, nil
}

func (u *s3Upload) flushPart() error {
	if len(u.parts) >= maxParts {
		return errors.New("targets: the archive is larger than S3 allows")
	}
	sum := sha256.Sum256(u.buf)
	number := int32(len(u.parts) + 1)
	encoded := base64.StdEncoding.EncodeToString(sum[:])
	out, err := u.s.client.UploadPart(u.ctx, &s3.UploadPartInput{
		Bucket: aws.String(u.s.cfg.Bucket), Key: aws.String(u.key), UploadId: u.id,
		PartNumber: aws.Int32(number), Body: bytes.NewReader(u.buf), ContentLength: aws.Int64(int64(len(u.buf))),
		ChecksumAlgorithm: types.ChecksumAlgorithmSha256, ChecksumSHA256: aws.String(encoded),
	})
	if err != nil {
		return fmt.Errorf("targets: upload part %d: %w", number, err)
	}
	u.whole.Write(u.buf)
	u.n += int64(len(u.buf))
	u.parts = append(u.parts, types.CompletedPart{ETag: out.ETag, PartNumber: aws.Int32(number), ChecksumSHA256: aws.String(encoded)})
	u.sums = append(u.sums, sum[:])
	u.buf = u.buf[:0]
	return nil
}

func (u *s3Upload) Abort(ctx context.Context) {
	// The caller's context may be the one that was cancelled.
	ctx = context.WithoutCancel(ctx)
	_, _ = u.s.client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
		Bucket: aws.String(u.s.cfg.Bucket), Key: aws.String(u.key), UploadId: u.id,
	})
}

// Commit uploads the last part, completes the upload and compares the size
// and the checksum S3 reports for the object with what was sent.
func (u *s3Upload) Commit(ctx context.Context) (Receipt, error) {
	if u.err == nil && (len(u.buf) > 0 || len(u.parts) == 0) {
		u.err = u.flushPart()
	}
	if u.err != nil {
		u.Abort(ctx)
		return Receipt{}, u.err
	}
	_, err := u.s.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: aws.String(u.s.cfg.Bucket), Key: aws.String(u.key), UploadId: u.id,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: u.parts},
	})
	if err != nil {
		u.Abort(ctx)
		return Receipt{}, fmt.Errorf("targets: complete the upload: %w", err)
	}
	head, err := u.s.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(u.s.cfg.Bucket), Key: aws.String(u.key), ChecksumMode: types.ChecksumModeEnabled,
	})
	if err != nil {
		return Receipt{}, fmt.Errorf("targets: verify the upload: %w", err)
	}
	if got := aws.ToInt64(head.ContentLength); got != u.n {
		_ = u.remove(ctx)
		return Receipt{}, fmt.Errorf("targets: verify: the object has %d bytes, %d were sent", got, u.n)
	}
	rec := Receipt{Size: u.n, SHA256: hex.EncodeToString(u.whole.Sum(nil))}
	if got := aws.ToString(head.ChecksumSHA256); got != "" {
		composite := sha256.New()
		for _, s := range u.sums {
			composite.Write(s)
		}
		want := fmt.Sprintf("%s-%d", base64.StdEncoding.EncodeToString(composite.Sum(nil)), len(u.sums))
		if got != want {
			_ = u.remove(ctx)
			return Receipt{}, fmt.Errorf("targets: verify: the checksum of the stored object is %s, expected %s", got, want)
		}
		rec.ChecksumVerified = true
	}
	return rec, nil
}

func (u *s3Upload) remove(ctx context.Context) error {
	_, err := u.s.client.DeleteObject(context.WithoutCancel(ctx), &s3.DeleteObjectInput{
		Bucket: aws.String(u.s.cfg.Bucket), Key: aws.String(u.key),
	})
	return err
}

func notFound(err error) bool {
	var api interface{ ErrorCode() string }
	if errors.As(err, &api) {
		switch api.ErrorCode() {
		case "NoSuchKey", "NotFound", "NoSuchBucket":
			return true
		}
	}
	return false
}

// Open implements Target.
func (s *S3) Open(ctx context.Context, name string) (io.ReadCloser, int64, error) {
	if err := ValidName(name); err != nil {
		return nil, 0, err
	}
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.cfg.Bucket), Key: aws.String(s.key(name))})
	if notFound(err) {
		return nil, 0, ErrNotFound
	}
	if err != nil {
		return nil, 0, fmt.Errorf("targets: read %s: %w", s.Location(name), err)
	}
	return out.Body, aws.ToInt64(out.ContentLength), nil
}

// Delete implements Target.
func (s *S3) Delete(ctx context.Context, name string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(s.cfg.Bucket), Key: aws.String(s.key(name))})
	if err != nil && !notFound(err) {
		return fmt.Errorf("targets: delete %s: %w", s.Location(name), err)
	}
	return nil
}

// List implements Target.
func (s *S3) List(ctx context.Context) ([]Object, error) {
	prefix := ""
	if s.cfg.Prefix != "" {
		prefix = s.cfg.Prefix + "/"
	}
	var out []Object
	pages := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{Bucket: aws.String(s.cfg.Bucket), Prefix: aws.String(prefix)})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("targets: list %s: %w", s.Location(""), err)
		}
		for _, o := range page.Contents {
			name := strings.TrimPrefix(aws.ToString(o.Key), prefix)
			if name == "" || strings.Contains(name, "/") {
				continue // only the folder's own objects
			}
			out = append(out, Object{Name: name, Size: aws.ToInt64(o.Size), Modified: aws.ToTime(o.LastModified)})
		}
	}
	return out, nil
}

// Protection implements Protector: whether the bucket keeps old versions of
// objects or has Object Lock on. A service or an account that does not answer
// leaves it unknown.
func (s *S3) Protection(ctx context.Context) (Protection, error) {
	v, err := s.client.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{Bucket: aws.String(s.cfg.Bucket)})
	if err != nil {
		return Protection{}, fmt.Errorf("targets: read the versioning of bucket %s: %w", s.cfg.Bucket, err)
	}
	p := Protection{Known: true, Versioning: v.Status == types.BucketVersioningStatusEnabled}
	lock, err := s.client.GetObjectLockConfiguration(ctx, &s3.GetObjectLockConfigurationInput{Bucket: aws.String(s.cfg.Bucket)})
	switch {
	case err == nil && lock.ObjectLockConfiguration != nil:
		p.ObjectLock = lock.ObjectLockConfiguration.ObjectLockEnabled == types.ObjectLockEnabledEnabled
	case err != nil && !notFoundLock(err):
		p.Known = false // the account may not read the lock, so nothing is claimed
	}
	return p, nil
}

// notFoundLock is the answer of a bucket that never had Object Lock.
func notFoundLock(err error) bool {
	var api interface{ ErrorCode() string }
	return errors.As(err, &api) && api.ErrorCode() == "ObjectLockConfigurationNotFoundError"
}
