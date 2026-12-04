package attachments

import (
	"archive/zip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

const (
	cellURL   = httpx.APIPrefix + "/tables/{tableId}/records/{recordId}/fields/{fieldId}/attachments"
	ticketTTL = 5 * time.Minute
)

type CellPath struct {
	TableID  uuid.UUID `path:"tableId"`
	RecordID uuid.UUID `path:"recordId"`
	FieldID  uuid.UUID `path:"fieldId"`
}

func (s *Service) Register(server *httpx.Server) {
	upload := httpx.ProtectedOperation(http.MethodPost, cellURL, "uploadAttachment", "Upload a file to a record field")
	limit := kernel.Defaults().Attachments.MaxBytes
	if s != nil {
		limit = s.config.MaxBytes
	}
	upload.MaxBodyBytes = limit + (64 << 10)
	upload.BodyReadTimeout = 5 * time.Minute
	upload.DefaultStatus = http.StatusCreated
	server.StreamOperation(upload, upload.MaxBodyBytes)
	httpx.Register(server, upload, auth.Protected(s.upload))

	ticket := httpx.ProtectedOperation(http.MethodPost, cellURL+"/ticket", "attachmentDownloadTicket", "Create a short-lived URL for a file or ZIP archive")
	httpx.Register(server, ticket, auth.Protected(s.ticket))

	remove := httpx.ProtectedOperation(http.MethodDelete, cellURL+"/{attachmentId}", "deleteAttachment", "Remove an attachment")
	remove.DefaultStatus = http.StatusNoContent
	httpx.Register(server, remove, auth.Protected(s.remove))

	file := streamOperation(cellURL+"/{attachmentId}", "readAttachment", "Preview or download an attachment", "application/octet-stream")
	server.StreamOperation(file, 0)
	httpx.Register(server, file, auth.Protected(s.download))
	archive := streamOperation(cellURL+"/archive", "attachmentArchive", "Stream the attachments in the field as a ZIP file", "application/zip")
	server.StreamOperation(archive, 0)
	httpx.Register(server, archive, auth.Protected(s.archive))
}

func streamOperation(route, id, summary, contentType string) huma.Operation {
	op := httpx.ProtectedOperation(http.MethodGet, route, id, summary)
	op.Responses = map[string]*huma.Response{"200": {
		Description: "Attachment bytes",
		Content:     map[string]*huma.MediaType{contentType: {Schema: &huma.Schema{Type: "string", Format: "binary"}}},
	}}
	return op
}

type uploadInput struct {
	CellPath
	RawBody huma.MultipartFormFiles[struct {
		File huma.FormFile `form:"file" required:"true" contentType:"application/octet-stream"`
	}]
}

type attachmentOutput struct{ Body api.Attachment }

func (s *Service) upload(ctx context.Context, input *uploadInput, actor auth.Actor) (*attachmentOutput, error) {
	file := input.RawBody.Data().File
	defer func() { _ = input.RawBody.Form.RemoveAll() }()
	defer func() { _ = file.Close() }()
	stored, err := s.uploadFile(ctx, actor, input.CellPath, file.Filename, file, file.Size)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &attachmentOutput{Body: stored}, nil
}

type FilePath struct {
	CellPath
	AttachmentID uuid.UUID `path:"attachmentId"`
}

type downloadInput struct {
	FilePath
	Variant string `query:"variant" enum:"download,preview,thumbnail" default:"download"`
	Ticket  string `query:"ticket"`
}

type archiveInput struct {
	CellPath
	Ticket string `query:"ticket"`
}

type ticketInput struct {
	CellPath
	Body struct {
		AttachmentID *uuid.UUID `json:"attachmentId,omitempty" doc:"Leave empty to download all files from the field as a ZIP."`
	}
}

type ticketOutput struct {
	Body struct {
		URL string `json:"url"`
	}
}

func (s *Service) signature(actor auth.Actor, ref CellPath, target string, expires int64) string {
	mac := hmac.New(sha256.New, s.signing[:])
	_, _ = fmt.Fprintf(mac, "%s/%s/%s/%s/%s/%d", actor.UserID, ref.TableID, ref.RecordID, ref.FieldID, target, expires)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Service) accepts(ticket string, actor auth.Actor, ref CellPath, target string) bool {
	expires, signature, ok := strings.Cut(ticket, ".")
	end, err := strconv.ParseInt(expires, 10, 64)
	return ok && err == nil && time.Now().Unix() < end &&
		hmac.Equal([]byte(signature), []byte(s.signature(actor, ref, target, end)))
}

func (s *Service) ticket(ctx context.Context, input *ticketInput, actor auth.Actor) (*ticketOutput, error) {
	target := "archive"
	if id := input.Body.AttachmentID; id != nil {
		if _, _, err := s.file(ctx, actor, input.CellPath, *id); err != nil {
			return nil, httpx.Err(err)
		}
		target = id.String()
	} else {
		_, files, err := s.records.AttachmentCell(ctx, actor, input.TableID, input.RecordID, input.FieldID, authz.ActionRead)
		if err != nil {
			return nil, httpx.Err(err)
		}
		if len(files) == 0 {
			return nil, httpx.Err(kernel.NotFound("attachments"))
		}
	}
	expires := time.Now().Add(ticketTTL).Unix()
	out := &ticketOutput{}
	out.Body.URL = fmt.Sprintf("%s/tables/%s/records/%s/fields/%s/attachments/%s?ticket=%d.%s",
		httpx.APIPrefix, input.TableID, input.RecordID, input.FieldID, target, expires, s.signature(actor, input.CellPath, target, expires))
	return out, nil
}

func (s *Service) remove(ctx context.Context, input *FilePath, actor auth.Actor) (*httpx.NoContent, error) {
	workspace, removed, err := s.records.RemoveAttachment(ctx, actor, input.TableID, input.RecordID, input.FieldID, input.AttachmentID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	s.removeBlob(ctx, workspace, removed)
	return &httpx.NoContent{}, nil
}

// inlineTypes are the only types a browser may display inside the page. Each
// is a passive format: no script runs from it. Anything else, SVG included,
// is sent as an attachment, so it is saved, never rendered, in our origin.
var inlineTypes = map[string]bool{
	"image/jpeg": true, "image/png": true, "image/gif": true, "image/webp": true, "image/avif": true,
	"audio/mpeg": true, "audio/ogg": true, "audio/wave": true, "audio/wav": true, "audio/webm": true, "audio/flac": true,
	"video/mp4": true, "video/webm": true, "video/ogg": true,
	"application/pdf": true,
}

// attachmentPolicy is the Content-Security-Policy of a stored file. It is
// sandboxed with nothing allowed, so even a type that slipped past the
// allow-list could run no script and has no origin. Images and media need
// their own source to display. The built-in PDF viewer does not run in a
// sandbox, so a PDF gets the same limits without the sandbox: it can load
// nothing and nothing can run from it in our origin.
func attachmentPolicy(contentType, disposition string) string {
	if disposition != "inline" {
		return "sandbox; default-src 'none'; frame-ancestors 'self'"
	}
	switch {
	case contentType == "application/pdf":
		return "default-src 'none'; frame-ancestors 'self'"
	case strings.HasPrefix(contentType, "image/"):
		return "sandbox; default-src 'none'; img-src 'self'; frame-ancestors 'self'"
	default:
		return "sandbox; default-src 'none'; media-src 'self'; frame-ancestors 'self'"
	}
}

// attachmentHeaders are the headers of a stored file. disposition is what the
// caller wants; a type outside inlineTypes is always an attachment.
func attachmentHeaders(filename, contentType, disposition string) (headers map[string]string, effective string) {
	if disposition == "inline" && !inlineTypes[contentType] {
		disposition = "attachment"
	}
	return map[string]string{
		"Content-Type":                 contentType,
		"Content-Disposition":          mime.FormatMediaType(disposition, map[string]string{"filename": filename}),
		"X-Content-Type-Options":       "nosniff",
		"Cache-Control":                "private, no-store",
		"Cross-Origin-Resource-Policy": "same-origin",
		"Content-Security-Policy":      attachmentPolicy(contentType, disposition),
	}, disposition
}

func setAttachmentHeaders(ctx huma.Context, filename, contentType, disposition string) {
	headers, _ := attachmentHeaders(filename, contentType, disposition)
	for name, value := range headers {
		ctx.SetHeader(name, value)
	}
}

func (s *Service) download(ctx context.Context, input *downloadInput, actor auth.Actor) (*huma.StreamResponse, error) {
	workspace, file, err := s.file(ctx, actor, input.CellPath, input.AttachmentID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	ticketOK := input.Variant == "download" && s.accepts(input.Ticket, actor, input.CellPath, file.ID.String())
	return s.Serve(ctx, workspace, file, input.Variant, ticketOK)
}

// SignTicket returns a ticket, valid for a few minutes, with which the actor
// may download what scope names. Comments use it for their files; scope
// must name the file unambiguously.
func (s *Service) SignTicket(actor auth.Actor, scope string) string {
	expires := time.Now().Add(ticketTTL).Unix()
	return fmt.Sprintf("%d.%s", expires, s.scopeSignature(actor, scope, expires))
}

// AcceptsTicket reports whether ticket came from SignTicket for the actor
// and scope and has not expired.
func (s *Service) AcceptsTicket(ticket string, actor auth.Actor, scope string) bool {
	expires, signature, ok := strings.Cut(ticket, ".")
	end, err := strconv.ParseInt(expires, 10, 64)
	return ok && err == nil && time.Now().Unix() < end &&
		hmac.Equal([]byte(signature), []byte(s.scopeSignature(actor, scope, end)))
}

func (s *Service) scopeSignature(actor auth.Actor, scope string, expires int64) string {
	mac := hmac.New(sha256.New, s.signing[:])
	// Prefixed, so it can never equal the signature of a record field's file.
	_, _ = fmt.Fprintf(mac, "scope/%s/%s/%d", actor.UserID, scope, expires)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// Serve streams a stored file of the workspace. variant is download, preview
// or thumbnail. A download is sent only with ticketOK, which the caller sets
// after checking the ticket of the request, so a link alone does not open a
// file with the browser's session.
func (s *Service) Serve(ctx context.Context, workspace uuid.UUID, file api.Attachment, variant string, ticketOK bool) (*huma.StreamResponse, error) {
	filename, contentType, disposition := file.Name, file.ContentType, "attachment"
	useThumbnail := false
	switch variant {
	case "thumbnail":
		if !file.HasThumbnail {
			return nil, httpx.Err(kernel.NotFound("thumbnail"))
		}
		useThumbnail = true
		filename, contentType, disposition = file.Name+".png", "image/png", "inline"
	case "preview":
		if !isPreviewable(contentType) {
			return nil, httpx.Err(kernel.Invalid("This attachment is available for download only."))
		}
		disposition = "inline"
	default:
		if !ticketOK {
			return nil, httpx.Err(kernel.NotFound("download link"))
		}
	}
	reader, err := s.open(ctx, workspace, file.ID, useThumbnail)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &huma.StreamResponse{Body: func(ctx huma.Context) {
		defer func() { _ = reader.Close() }()
		setAttachmentHeaders(ctx, filename, contentType, disposition)
		if !useThumbnail {
			ctx.SetHeader("Content-Length", strconv.FormatInt(file.Size, 10))
		}
		if _, err := io.Copy(ctx.BodyWriter(), reader); err != nil {
			s.log.Warn("attachment stream interrupted", "attachment_id", file.ID, "err", err)
		}
	}}, nil
}

func (s *Service) archive(ctx context.Context, input *archiveInput, actor auth.Actor) (*huma.StreamResponse, error) {
	if !s.accepts(input.Ticket, actor, input.CellPath, "archive") {
		return nil, httpx.Err(kernel.NotFound("download link"))
	}
	workspace, files, err := s.records.AttachmentCell(ctx, actor, input.TableID, input.RecordID, input.FieldID, authz.ActionRead)
	if err != nil {
		return nil, httpx.Err(err)
	}
	if len(files) == 0 {
		return nil, httpx.Err(kernel.NotFound("attachments"))
	}
	return &huma.StreamResponse{Body: func(response huma.Context) {
		setAttachmentHeaders(response, "attachments.zip", "application/zip", "attachment")
		archive := zip.NewWriter(response.BodyWriter())
		used := map[string]bool{}
		for _, file := range files {
			name := archiveName(file.Name, used)
			reader, err := s.open(ctx, workspace, file.ID, false)
			if err == nil {
				entry, createErr := archive.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
				err = createErr
				if err == nil {
					_, err = io.Copy(entry, reader)
				}
				_ = reader.Close()
			}
			if err != nil {
				s.log.Warn("attachment archive interrupted", "attachment_id", file.ID, "err", err)
				return
			}
		}
		if err := archive.Close(); err != nil {
			s.log.Warn("attachment archive close failed", "err", err)
		}
	}}, nil
}

func archiveName(original string, used map[string]bool) string {
	original = cleanFilename(original)
	ext := path.Ext(original)
	name := original
	for count := 2; used[strings.ToLower(name)]; count++ {
		name = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(original, ext), count, ext)
	}
	used[strings.ToLower(name)] = true
	return name
}
