package transfer

import (
	"context"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

const tableTransferPrefix = httpx.APIPrefix + "/tables/{tableId}"

// Register adds the import and export endpoints to the server.
func (s *Service) Register(server *httpx.Server) {
	preview := httpx.ProtectedOperation(http.MethodPost, tableTransferPrefix+"/import/preview",
		"previewImport", "Preview a CSV, XLSX, or pasted import with inferred types and mappings")
	preview.MaxBodyBytes = MaxImportBytes + (128 << 10)
	preview.BodyReadTimeout = 2 * time.Minute
	server.StreamOperation(preview, preview.MaxBodyBytes)
	httpx.Register(server, preview, auth.Protected(s.preview))

	commit := httpx.ProtectedOperation(http.MethodPost, tableTransferPrefix+"/import",
		"importRecords", "Import records from CSV, XLSX, or pasted spreadsheet data")
	commit.MaxBodyBytes = MaxImportBytes + (256 << 10)
	commit.BodyReadTimeout = 5 * time.Minute
	server.StreamOperation(commit, commit.MaxBodyBytes)
	httpx.Register(server, commit, auth.Protected(s.commit))

	exportOp := httpx.ProtectedOperation(http.MethodPost, tableTransferPrefix+"/export",
		"exportRecords", "Export the current table or view to CSV, XLSX, or JSON")
	exportOp.Responses = map[string]*huma.Response{
		"200": {
			Description: "Exported file bytes",
			Content: map[string]*huma.MediaType{
				"application/octet-stream": {Schema: &huma.Schema{Type: "string", Format: "binary"}},
			},
		},
	}
	exportOp.MaxBodyBytes = 1 << 20
	server.StreamOperation(exportOp, exportOp.MaxBodyBytes)
	httpx.Register(server, exportOp, auth.Protected(s.export))
}

type previewInput struct {
	TableID uuid.UUID `path:"tableId"`
	RawBody huma.MultipartFormFiles[struct {
		File      huma.FormFile `form:"file" required:"false" contentType:"application/octet-stream"`
		Text      string        `form:"text" required:"false"`
		Delimiter string        `form:"delimiter" required:"false"`
		Locale    string        `form:"locale" required:"false"`
		DateOrder string        `form:"dateOrder" required:"false"`
		Sheet     string        `form:"sheet" required:"false"`
		HasHeader string        `form:"hasHeader" required:"false"`
	}]
}

type previewOutput struct {
	Body api.ImportPreview
}

func (s *Service) preview(ctx context.Context, input *previewInput, actor auth.Actor) (*previewOutput, error) {
	if input.RawBody.Form != nil {
		defer func() { _ = input.RawBody.Form.RemoveAll() }()
	}
	form := input.RawBody.Data()
	data, filename, isPaste, err := readImportPayload(form.File, form.Text)
	if err != nil {
		return nil, httpx.Err(err)
	}
	opts := ParseOptions{
		Filename:  filename,
		Delimiter: strings.TrimSpace(form.Delimiter),
		Locale:    strings.TrimSpace(form.Locale),
		DateOrder: strings.TrimSpace(form.DateOrder),
		Sheet:     strings.TrimSpace(form.Sheet),
		IsPaste:   isPaste,
	}
	if strings.TrimSpace(form.HasHeader) != "" {
		v := strings.EqualFold(strings.TrimSpace(form.HasHeader), "true")
		opts.HasHeader = &v
	}

	preview, err := s.Preview(ctx, actor, input.TableID, data, opts)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &previewOutput{Body: preview}, nil
}

type commitInput struct {
	TableID uuid.UUID `path:"tableId"`
	RawBody huma.MultipartFormFiles[struct {
		File huma.FormFile `form:"file" required:"false" contentType:"application/octet-stream"`
		Text string        `form:"text" required:"false"`
		Plan string        `form:"plan" required:"true"`
	}]
}

type commitOutput struct {
	Change  string `header:"DeskDB-Change" doc:"The change set the import is."`
	Warning string `header:"DeskDB-Warning" doc:"Something the import did not manage but went on without, such as a safety snapshot that could not be taken."`
	Body    api.ImportResult
}

func (s *Service) commit(ctx context.Context, input *commitInput, actor auth.Actor) (*commitOutput, error) {
	if input.RawBody.Form != nil {
		defer func() { _ = input.RawBody.Form.RemoveAll() }()
	}
	form := input.RawBody.Data()
	data, filename, isPaste, err := readImportPayload(form.File, form.Text)
	if err != nil {
		return nil, httpx.Err(err)
	}
	var plan api.ImportPlan
	if err := kernel.Unmarshal([]byte(form.Plan), &plan); err != nil {
		return nil, httpx.Err(kernel.Invalid("The import plan is not valid JSON."))
	}
	opts := ParseOptions{
		Filename: filename,
		IsPaste:  isPaste,
	}

	ctx, change := history.NewChange(ctx, history.KindImport, input.TableID)
	result, err := s.Import(ctx, actor, input.TableID, data, opts, plan)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &commitOutput{Change: change.Header(), Warning: change.Warning(), Body: result}, nil
}

func readImportPayload(file huma.FormFile, text string) ([]byte, string, bool, error) {
	if file.IsSet {
		defer func() { _ = file.Close() }()
		limited := io.LimitReader(file, MaxImportBytes+1)
		data, err := io.ReadAll(limited)
		if err != nil {
			return nil, "", false, kernel.Invalid("Could not read the uploaded file.")
		}
		if len(data) > MaxImportBytes {
			return nil, "", false, kernel.Invalid("The import file is too large (maximum 25 MiB).")
		}
		return data, file.Filename, false, nil
	}
	if strings.TrimSpace(text) != "" {
		if len(text) > MaxImportBytes {
			return nil, "", false, kernel.Invalid("The pasted data is too large (maximum 25 MiB).")
		}
		return []byte(text), "", true, nil
	}
	return nil, "", false, kernel.Invalid("Upload a CSV or XLSX file, or paste spreadsheet rows to import.")
}

type exportInput struct {
	TableID uuid.UUID `path:"tableId"`
	Body    api.ExportRequest
}

func (s *Service) export(ctx context.Context, input *exportInput, actor auth.Actor) (*huma.StreamResponse, error) {
	job, err := s.PrepareExport(ctx, actor, input.TableID, input.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &huma.StreamResponse{Body: func(resp huma.Context) {
		resp.SetHeader("Content-Type", job.ContentType)
		resp.SetHeader("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": job.Filename}))
		resp.SetHeader("X-Content-Type-Options", "nosniff")
		resp.SetHeader("Cache-Control", "private, no-store")
		// The length is not known: the export is written as it is read (M7-D08).
		if err := job.Run(resp.Context(), resp.BodyWriter()); err != nil {
			// The status is sent already. Cutting the connection tells the
			// client that the file is incomplete; a clean end would not.
			slog.Warn("export stopped before its end", "err", err)
			panic(http.ErrAbortHandler)
		}
	}}, nil
}
