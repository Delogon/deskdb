package comments

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/attachments"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Register mounts the comment endpoints.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix
	tag := []string{"Comments"}
	record := p + "/tables/{tableId}/records/{recordId}/comments"
	one := p + "/comments/{commentId}"

	list := httpx.ProtectedOperation(http.MethodGet, record, "listRecordComments", "List a record's comments, newest first")
	list.Tags = tag
	httpx.Register(srv, list, auth.Protected(s.list))

	create := httpx.ProtectedOperation(http.MethodPost, record, "createRecordComment",
		"Comment on a record. Mentioned members who may see the record are notified")
	create.DefaultStatus = http.StatusCreated
	create.Tags = tag
	httpx.Register(srv, create, auth.Protected(s.create))

	mentionable := httpx.ProtectedOperation(http.MethodGet, record+"/mentionable", "listMentionableMembers",
		"List the members who may be mentioned on a record: those who may see it")
	mentionable.Tags = tag
	httpx.Register(srv, mentionable, auth.Protected(s.mentionableMembers))

	update := httpx.ProtectedOperation(http.MethodPatch, one, "updateRecordComment", "Change your own comment")
	update.Tags = tag
	httpx.Register(srv, update, auth.Protected(s.update))

	remove := httpx.ProtectedOperation(http.MethodDelete, one, "deleteRecordComment",
		"Delete a comment: your own, or anyone's as an admin of the base")
	remove.DefaultStatus = http.StatusNoContent
	remove.Tags = tag
	httpx.Register(srv, remove, auth.Protected(s.remove))

	upload := httpx.ProtectedOperation(http.MethodPost, one+"/attachments", "uploadCommentAttachment",
		"Add a file to your own comment")
	// The service is nil when only the API description is built.
	var files *attachments.Service
	if s != nil {
		files = s.files
	}
	upload.MaxBodyBytes = files.MaxBytes() + (64 << 10)
	upload.BodyReadTimeout = uploadTimeout
	upload.DefaultStatus = http.StatusCreated
	upload.Tags = tag
	srv.StreamOperation(upload, upload.MaxBodyBytes)
	httpx.Register(srv, upload, auth.Protected(s.upload))

	removeFile := httpx.ProtectedOperation(http.MethodDelete, one+"/attachments/{attachmentId}", "deleteCommentAttachment",
		"Remove a file from your own comment")
	removeFile.DefaultStatus = http.StatusNoContent
	removeFile.Tags = tag
	httpx.Register(srv, removeFile, auth.Protected(s.removeFile))

	ticket := httpx.ProtectedOperation(http.MethodPost, one+"/attachments/{attachmentId}/ticket", "commentAttachmentTicket",
		"Create a short-lived URL that downloads a comment's file")
	ticket.Tags = tag
	httpx.Register(srv, ticket, auth.Protected(s.ticket))

	read := httpx.ProtectedOperation(http.MethodGet, one+"/attachments/{attachmentId}", "readCommentAttachment",
		"Preview or download a comment's file")
	read.Responses = map[string]*huma.Response{"200": {
		Description: "Attachment bytes",
		Content:     map[string]*huma.MediaType{"application/octet-stream": {Schema: &huma.Schema{Type: "string", Format: "binary"}}},
	}}
	read.Tags = tag
	srv.StreamOperation(read, 0)
	httpx.Register(srv, read, auth.Protected(s.read))
}

// RecordPath names a record in a request path.
type RecordPath struct {
	TableID  uuid.UUID `path:"tableId"`
	RecordID uuid.UUID `path:"recordId"`
}

type listInput struct {
	RecordPath
	Limit  int    `query:"limit" minimum:"0" maximum:"200" doc:"Comments per page, 50 by default."`
	Cursor string `query:"cursor" maxLength:"64" doc:"The nextCursor of the previous page."`
}

type pageOutput struct{ Body api.CommentsPage }

func (s *Service) list(ctx context.Context, input *listInput, actor auth.Actor) (*pageOutput, error) {
	out, err := s.List(ctx, actor, input.TableID, input.RecordID, input.Limit, input.Cursor)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &pageOutput{Body: out}, nil
}

type createInput struct {
	RecordPath
	Body api.CommentInput
}

type commentOutput struct{ Body api.Comment }

func (s *Service) create(ctx context.Context, input *createInput, actor auth.Actor) (*commentOutput, error) {
	out, err := s.Create(ctx, actor, input.TableID, input.RecordID, input.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &commentOutput{Body: out}, nil
}

type mentionableInput struct {
	RecordPath
	Query string `query:"q" maxLength:"100" doc:"Part of a member's name or e-mail address."`
}

type mentionableOutput struct{ Body []api.MentionableMember }

func (s *Service) mentionableMembers(ctx context.Context, input *mentionableInput, actor auth.Actor) (*mentionableOutput, error) {
	out, err := s.Mentionable(ctx, actor, input.TableID, input.RecordID, input.Query)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &mentionableOutput{Body: out}, nil
}

// CommentPath names a comment in a request path.
type CommentPath struct {
	CommentID uuid.UUID `path:"commentId"`
}

type updateInput struct {
	CommentPath
	Body api.CommentInput
}

func (s *Service) update(ctx context.Context, input *updateInput, actor auth.Actor) (*commentOutput, error) {
	out, err := s.Update(ctx, actor, input.CommentID, input.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &commentOutput{Body: out}, nil
}

func (s *Service) remove(ctx context.Context, input *CommentPath, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.Delete(ctx, actor, input.CommentID); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

type uploadInput struct {
	CommentPath
	RawBody huma.MultipartFormFiles[struct {
		File huma.FormFile `form:"file" required:"true" contentType:"application/octet-stream"`
	}]
}

type attachmentOutput struct{ Body api.Attachment }

func (s *Service) upload(ctx context.Context, input *uploadInput, actor auth.Actor) (*attachmentOutput, error) {
	file := input.RawBody.Data().File
	defer func() { _ = input.RawBody.Form.RemoveAll() }()
	defer func() { _ = file.Close() }()
	stored, err := s.AddFile(ctx, actor, input.CommentID, file.Filename, file, file.Size)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &attachmentOutput{Body: stored}, nil
}

// FilePath names a file of a comment in a request path.
type FilePath struct {
	CommentPath
	AttachmentID uuid.UUID `path:"attachmentId"`
}

func (s *Service) removeFile(ctx context.Context, input *FilePath, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.RemoveFile(ctx, actor, input.CommentID, input.AttachmentID); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

type ticketOutput struct{ Body api.CommentAttachmentTicket }

func (s *Service) ticket(ctx context.Context, input *FilePath, actor auth.Actor) (*ticketOutput, error) {
	out, err := s.Ticket(ctx, actor, input.CommentID, input.AttachmentID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &ticketOutput{Body: out}, nil
}

type readInput struct {
	FilePath
	Variant string `query:"variant" enum:"download,preview,thumbnail" default:"download"`
	Ticket  string `query:"ticket"`
}

func (s *Service) read(ctx context.Context, input *readInput, actor auth.Actor) (*huma.StreamResponse, error) {
	return s.serve(ctx, actor, input.CommentID, input.AttachmentID, input.Variant, input.Ticket)
}
