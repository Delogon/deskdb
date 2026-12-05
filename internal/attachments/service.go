package attachments

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
)

type Service struct {
	records *records.Service
	store   storage
	config  kernel.AttachmentConfig
	log     *slog.Logger
	signing [32]byte
	limits  StorageLimiter
}

// StorageLimiter refuses a file that would take a workspace past its
// attachment storage limit (#77). internal/quota implements it.
type StorageLimiter interface {
	CheckAttachment(ctx context.Context, workspaceID uuid.UUID, size int64) error
	// LockAttachments serialises the uploads of a workspace that has a limit,
	// so that parallel uploads cannot each pass the check; call the returned
	// function once the file is referenced.
	LockAttachments(ctx context.Context, workspaceID uuid.UUID) (func(), error)
}

// Ping checks that attachment storage can be reached (the directory exists or
// the bucket answers). /readyz reports it.
func (s *Service) Ping(ctx context.Context) error { return s.store.ping(ctx) }

// SetLimiter wires the workspace limit on attachment storage.
func (s *Service) SetLimiter(l StorageLimiter) { s.limits = l }

func New(ctx context.Context, cfg *kernel.Config, records *records.Service, log *slog.Logger) (*Service, error) {
	s := &Service{records: records, config: cfg.Attachments, log: log}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.config.MaxBytes == 0 {
		s.config = kernel.Defaults().Attachments
	}
	if s.config.Backend == "s3" {
		store, err := newS3(ctx, s.config.S3Bucket, s.config.S3Endpoint, s.config.S3Region)
		if err != nil {
			return nil, err
		}
		s.store = store
	} else {
		s.store = localStorage{directory: filepath.Join(cfg.DataDir, "attachments")}
	}
	if _, err := rand.Read(s.signing[:]); err != nil {
		return nil, err
	}
	return s, nil
}

func blobKey(workspace, file uuid.UUID, thumbnail bool) string {
	name := file.String()
	if thumbnail {
		name += ".png"
	}
	return workspace.String() + "/" + name
}

func cleanFilename(raw string) string {
	name := path.Base(strings.ReplaceAll(raw, "\\", "/"))
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name))
	if name == "" || name == "." || name == ".." || name == "/" {
		return "attachment"
	}
	if runes := []rune(name); len(runes) > 160 {
		name = string(runes[:160])
	}
	return name
}

func sniff(contents io.ReadSeeker) (string, error) {
	var buf [512]byte
	n, err := io.ReadFull(contents, buf[:])
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", err
	}
	if _, err := contents.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	mimeType, _, err := mime.ParseMediaType(http.DetectContentType(buf[:n]))
	return mimeType, err
}

func matchesType(choices []string, contentType string) bool {
	for _, choice := range choices {
		if choice == contentType || (strings.HasSuffix(choice, "/*") &&
			strings.HasPrefix(contentType, strings.TrimSuffix(choice, "*"))) {
			return true
		}
	}
	return false
}

func isPreviewable(contentType string) bool { return inlineTypes[contentType] }

func thumbnail(contents io.ReadSeeker, contentType string) []byte {
	if contentType != "image/jpeg" && contentType != "image/png" && contentType != "image/gif" && contentType != "image/webp" {
		return nil
	}
	defer func() { _, _ = contents.Seek(0, io.SeekStart) }()
	config, _, err := image.DecodeConfig(contents)
	if err != nil || config.Width < 1 || config.Height < 1 ||
		config.Width > 16000 || config.Height > 16000 || int64(config.Width)*int64(config.Height) > 40_000_000 {
		return nil
	}
	if _, err := contents.Seek(0, io.SeekStart); err != nil {
		return nil
	}
	source, _, err := image.Decode(contents)
	if err != nil {
		return nil
	}
	bounds := source.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	longest := max(width, height)
	if longest > 320 {
		width = max(1, width*320/longest)
		height = max(1, height*320/longest)
	}
	output := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.ApproxBiLinear.Scale(output, output.Bounds(), source, bounds, draw.Src, nil)
	var encoded bytes.Buffer
	if png.Encode(&encoded, output) != nil {
		return nil
	}
	return encoded.Bytes()
}

func (s *Service) uploadFile(ctx context.Context, actor auth.Actor, ref CellPath, name string,
	contents io.ReadSeeker, size int64,
) (api.Attachment, error) {
	if size < 1 || size > s.config.MaxBytes {
		return api.Attachment{}, kernel.Invalid(fmt.Sprintf("Choose a non-empty file of at most %d bytes.", s.config.MaxBytes))
	}
	// Refuse a member who may not change the cell before anything is stored.
	workspace, _, err := s.records.AttachmentCell(ctx, actor, ref.TableID, ref.RecordID, ref.FieldID, authz.ActionRecordWrite)
	if err != nil {
		return api.Attachment{}, err
	}
	if s.limits != nil {
		// The limit counts files that records reference, so the check and
		// the reference must happen under one lock.
		unlock, err := s.limits.LockAttachments(ctx, workspace)
		if err != nil {
			return api.Attachment{}, err
		}
		defer unlock()
	}
	file, err := s.Store(ctx, workspace, name, contents, size)
	if err != nil {
		return api.Attachment{}, err
	}
	if err := s.records.AddAttachment(ctx, actor, ref.TableID, ref.RecordID, ref.FieldID, file); err != nil {
		// If the commit outcome is unclear, keep the object until we can confirm
		// the record does not reference it.
		checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, files, lookupErr := s.records.AttachmentCell(checkCtx, actor, ref.TableID, ref.RecordID, ref.FieldID, authz.ActionRead)
		for _, current := range files {
			if current.ID == file.ID {
				return file, nil
			}
		}
		if lookupErr == nil || kernel.AsNotFound(lookupErr) {
			s.removeBlob(ctx, workspace, file)
		}
		return api.Attachment{}, err
	}
	return file, nil
}

// MaxBytes is the largest file Store accepts.
func (s *Service) MaxBytes() int64 {
	if s == nil {
		return kernel.Defaults().Attachments.MaxBytes
	}
	return s.config.MaxBytes
}

// Store checks a file against the attachment limits and allowed types and
// keeps it, with a thumbnail when it is an image, in the workspace's storage.
// The caller references the returned attachment somewhere, or removes it
// again with DiscardFiles. Record fields and comments (internal/comments)
// share this storage and its limits.
func (s *Service) Store(ctx context.Context, workspace uuid.UUID, name string, contents io.ReadSeeker, size int64) (api.Attachment, error) {
	if size < 1 || size > s.config.MaxBytes {
		return api.Attachment{}, kernel.Invalid(fmt.Sprintf("Choose a non-empty file of at most %d bytes.", s.config.MaxBytes))
	}
	if s.limits != nil {
		if err := s.limits.CheckAttachment(ctx, workspace, size); err != nil {
			return api.Attachment{}, err
		}
	}
	contentType, err := sniff(contents)
	if err != nil {
		return api.Attachment{}, fmt.Errorf("attachments: read media type: %w", err)
	}
	if matchesType(s.config.BlockTypes, contentType) || !matchesType(s.config.AllowTypes, contentType) {
		return api.Attachment{}, kernel.Invalid("This kind of file is not allowed.")
	}
	preview := thumbnail(contents, contentType)
	if _, err := contents.Seek(0, io.SeekStart); err != nil {
		return api.Attachment{}, fmt.Errorf("attachments: rewind file: %w", err)
	}
	// The checksum the scrub compares the stored bytes against (M5-S06).
	sum := sha256.New()
	if _, err := io.Copy(sum, contents); err != nil {
		return api.Attachment{}, fmt.Errorf("attachments: checksum file: %w", err)
	}
	if _, err := contents.Seek(0, io.SeekStart); err != nil {
		return api.Attachment{}, fmt.Errorf("attachments: rewind file: %w", err)
	}
	file := api.Attachment{ID: kernel.NewID(), Name: cleanFilename(name), ContentType: contentType, Size: size,
		HasThumbnail: len(preview) > 0, UploadedAt: time.Now().UTC(), SHA256: hex.EncodeToString(sum.Sum(nil))}
	if err := s.store.put(ctx, blobKey(workspace, file.ID, false), contentType, contents, size); err != nil {
		return api.Attachment{}, fmt.Errorf("attachments: store file: %w", err)
	}
	if file.HasThumbnail {
		err := s.store.put(ctx, blobKey(workspace, file.ID, true), "image/png", bytes.NewReader(preview), int64(len(preview)))
		if err != nil {
			s.removeBlob(ctx, workspace, file)
			return api.Attachment{}, fmt.Errorf("attachments: store thumbnail: %w", err)
		}
	}
	return file, nil
}

func (s *Service) removeBlob(ctx context.Context, workspace uuid.UUID, file api.Attachment) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := s.store.delete(ctx, blobKey(workspace, file.ID, false))
	if file.HasThumbnail {
		err = errors.Join(err, s.store.delete(ctx, blobKey(workspace, file.ID, true)))
	}
	if err != nil {
		s.log.Warn("attachment storage cleanup failed", "attachment_id", file.ID, "err", err)
	}
}

func (s *Service) file(ctx context.Context, actor auth.Actor, ref CellPath, fileID uuid.UUID) (uuid.UUID, api.Attachment, error) {
	workspace, files, err := s.records.AttachmentCell(ctx, actor, ref.TableID, ref.RecordID, ref.FieldID, authz.ActionRead)
	if err != nil {
		return uuid.Nil, api.Attachment{}, err
	}
	for _, file := range files {
		if file.ID == fileID {
			return workspace, file, nil
		}
	}
	return uuid.Nil, api.Attachment{}, kernel.NotFound("attachment")
}

func (s *Service) open(ctx context.Context, workspace, fileID uuid.UUID, thumbnail bool) (io.ReadCloser, error) {
	contents, err := s.store.open(ctx, blobKey(workspace, fileID, thumbnail))
	if errors.Is(err, os.ErrNotExist) {
		return nil, kernel.NotFound("attachment file")
	}
	if err != nil {
		return nil, fmt.Errorf("attachments: open media: %w", err)
	}
	return contents, nil
}
