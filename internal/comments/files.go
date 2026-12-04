package comments

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Files of a comment live in the attachment storage, with its limits and
// allowed types (internal/attachments). Only the author adds or removes them.

// AddFile stores a file and adds it to the author's comment.
func (s *Service) AddFile(ctx context.Context, actor auth.Actor, commentID uuid.UUID, name string, contents io.ReadSeeker, size int64) (api.Attachment, error) {
	// Refuse whoever may not change the comment before anything is stored.
	var workspace uuid.UUID
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		c, p, err := s.openComment(ctx, tx, actor, commentID, authz.ActionComment, false)
		if err != nil {
			return err
		}
		if err := s.mayChangeFiles(ctx, actor, c, p); err != nil {
			return err
		}
		if len(c.files) >= maxFiles {
			return kernel.Invalid(fmt.Sprintf("A comment can have at most %d files.", maxFiles))
		}
		workspace = p.table.WorkspaceID
		return nil
	})
	if err != nil {
		return api.Attachment{}, err
	}
	file, err := s.files.Store(ctx, workspace, name, contents, size)
	if err != nil {
		return api.Attachment{}, err
	}
	_, err = s.editFiles(ctx, actor, commentID, "attachment_add", func(files []api.Attachment) ([]api.Attachment, error) {
		if len(files) >= maxFiles {
			return nil, kernel.Invalid(fmt.Sprintf("A comment can have at most %d files.", maxFiles))
		}
		return append(files, file), nil
	})
	if err != nil {
		s.files.DiscardFiles(ctx, workspace, []api.Attachment{file})
		return api.Attachment{}, err
	}
	return file, nil
}

// RemoveFile removes a file from the author's comment and from the storage.
func (s *Service) RemoveFile(ctx context.Context, actor auth.Actor, commentID, fileID uuid.UUID) error {
	var removed api.Attachment
	workspace, err := s.editFiles(ctx, actor, commentID, "attachment_remove", func(files []api.Attachment) ([]api.Attachment, error) {
		for i, f := range files {
			if f.ID == fileID {
				removed = f
				return append(files[:i:i], files[i+1:]...), nil
			}
		}
		return nil, kernel.NotFound("attachment")
	})
	if err != nil {
		return err
	}
	s.files.DiscardFiles(ctx, workspace, []api.Attachment{removed})
	return nil
}

// editFiles changes the file list of a comment its author may change.
func (s *Service) editFiles(ctx context.Context, actor auth.Actor, commentID uuid.UUID, change string,
	edit func([]api.Attachment) ([]api.Attachment, error),
) (uuid.UUID, error) {
	var workspace uuid.UUID
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		c, p, err := s.openComment(ctx, tx, actor, commentID, authz.ActionComment, true)
		if err != nil {
			return err
		}
		if err := s.mayChangeFiles(ctx, actor, c, p); err != nil {
			return err
		}
		files, err := edit(c.files)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(nonNilFiles(files))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.record_comments SET attachments = $2 WHERE id = $1`, c.id, raw); err != nil {
			return fmt.Errorf("comments: files: %w", err)
		}
		if err := s.record(ctx, tx, actor, p.table, c, audit.CommentUpdate, map[string]any{"change": change}); err != nil {
			return err
		}
		workspace = p.table.WorkspaceID
		return announce(ctx, tx, p.table, c, "update")
	})
	return workspace, err
}

func (s *Service) mayChangeFiles(ctx context.Context, actor auth.Actor, c row, p place) error {
	m, err := s.mayIn(ctx, actor, p.table)
	if err != nil {
		return err
	}
	if !m.edit(c) {
		return kernel.Forbidden("Only its author can change the files of a comment.")
	}
	return nil
}

// file finds a file of a comment the actor may read.
func (s *Service) file(ctx context.Context, actor auth.Actor, commentID, fileID uuid.UUID) (uuid.UUID, api.Attachment, error) {
	var workspace uuid.UUID
	var found api.Attachment
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		c, p, err := s.openComment(ctx, tx, actor, commentID, authz.ActionRead, false)
		if err != nil {
			return err
		}
		for _, f := range c.files {
			if f.ID == fileID {
				workspace, found = p.table.WorkspaceID, f
				return nil
			}
		}
		return kernel.NotFound("attachment")
	})
	return workspace, found, err
}

func ticketScope(commentID, fileID uuid.UUID) string {
	return "comment/" + commentID.String() + "/" + fileID.String()
}

// Ticket returns a short-lived URL that downloads a comment's file.
func (s *Service) Ticket(ctx context.Context, actor auth.Actor, commentID, fileID uuid.UUID) (api.CommentAttachmentTicket, error) {
	if _, _, err := s.file(ctx, actor, commentID, fileID); err != nil {
		return api.CommentAttachmentTicket{}, err
	}
	return api.CommentAttachmentTicket{URL: fmt.Sprintf("%s/comments/%s/attachments/%s?ticket=%s",
		httpx.APIPrefix, commentID, fileID, s.files.SignTicket(actor, ticketScope(commentID, fileID)))}, nil
}

// serve streams a comment's file: a preview or thumbnail to a member who may
// read the record, a download only with a ticket.
func (s *Service) serve(ctx context.Context, actor auth.Actor, commentID, fileID uuid.UUID, variant, ticket string) (*huma.StreamResponse, error) {
	workspace, file, err := s.file(ctx, actor, commentID, fileID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	ok := variant == "download" && s.files.AcceptsTicket(ticket, actor, ticketScope(commentID, fileID))
	return s.files.Serve(ctx, workspace, file, variant, ok)
}

func nonNilFiles(files []api.Attachment) []api.Attachment {
	if files == nil {
		return []api.Attachment{}
	}
	return files
}

// uploadTimeout bounds how long a client may take to send a file.
const uploadTimeout = 5 * time.Minute
