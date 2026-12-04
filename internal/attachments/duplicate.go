package attachments

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
)

// CopyFiles gives a duplicated table copies of attachment files of its own.
//
// A duplicated record must not share a file with the record it was copied
// from: removing a file deletes its blob, and the other record would lose it
// too. Each copy therefore gets a new attachment id and its own blob.
//
// When a file cannot be copied, what was copied so far is removed again and the
// error is returned, so the caller's transaction can fail without leaving
// files behind.
//
// The copies count against the workspace's attachment limit, all at once and
// before anything is copied, so a duplicate cannot grow storage past it.
func (s *Service) CopyFiles(ctx context.Context, workspaceID uuid.UUID, files []api.Attachment) ([]api.Attachment, error) {
	var total int64
	for _, file := range files {
		total += file.Size
	}
	if err := s.CheckCopy(ctx, workspaceID, total); err != nil {
		return nil, err
	}
	copied := make([]api.Attachment, 0, len(files))
	for _, file := range files {
		duplicate, err := s.copyFile(ctx, workspaceID, file)
		if err != nil {
			s.DiscardFiles(ctx, workspaceID, copied)
			return nil, err
		}
		copied = append(copied, duplicate)
	}
	return copied, nil
}

func (s *Service) copyFile(ctx context.Context, workspaceID uuid.UUID, file api.Attachment) (api.Attachment, error) {
	duplicate := file
	duplicate.ID = kernel.NewID()
	err := s.store.copy(ctx, blobKey(workspaceID, file.ID, false), blobKey(workspaceID, duplicate.ID, false), file.ContentType)
	if errors.Is(err, os.ErrNotExist) {
		return api.Attachment{}, kernel.Invalid("An attachment file is missing and cannot be copied.")
	}
	if err != nil {
		return api.Attachment{}, fmt.Errorf("attachments: copy file: %w", err)
	}
	if duplicate.HasThumbnail {
		err := s.store.copy(ctx, blobKey(workspaceID, file.ID, true), blobKey(workspaceID, duplicate.ID, true), "image/png")
		if err != nil {
			s.removeBlob(ctx, workspaceID, duplicate)
			return api.Attachment{}, fmt.Errorf("attachments: copy thumbnail: %w", err)
		}
	}
	return duplicate, nil
}

// DiscardFiles removes copies that no record ended up referencing.
func (s *Service) DiscardFiles(ctx context.Context, workspaceID uuid.UUID, files []api.Attachment) {
	for _, file := range files {
		s.removeBlob(ctx, workspaceID, file)
	}
}

// CheckCopy refuses copies of bytes in total when they would take the
// workspace past its attachment storage limit. A caller that copies many
// files calls it once for all of them first, because files copied inside a
// transaction that has not committed are not counted yet.
func (s *Service) CheckCopy(ctx context.Context, workspaceID uuid.UUID, bytes int64) error {
	if s.limits == nil || bytes <= 0 {
		return nil
	}
	return s.limits.CheckAttachment(ctx, workspaceID, bytes)
}
