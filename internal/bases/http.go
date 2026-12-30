package bases

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/httpx"
)

// FirstTableName is what the first table of a new base is called.
const FirstTableName = "Table 1"

// Register mounts the base endpoints.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/workspaces/{workspaceId}/bases", "listBases", "List the bases of a workspace"),
		auth.Protected(s.list))

	create := httpx.ProtectedOperation(http.MethodPost, p+"/workspaces/{workspaceId}/bases", "createBase", "Create a base")
	create.DefaultStatus = http.StatusCreated
	httpx.Register(srv, create, auth.Protected(s.create))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}", "getBase", "Get a base"),
		auth.Protected(s.get))

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPatch, p+"/bases/{baseId}", "updateBase", "Rename a base or change its icon and colour"),
		auth.Protected(s.update))

	remove := httpx.ProtectedOperation(http.MethodDelete, p+"/bases/{baseId}", "trashBase", "Move a base to the trash")
	remove.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, remove, auth.Protected(s.trash))

	export := httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/template", "exportBaseTemplate",
		"Export a base as a template document: its tables, fields and shared views")
	export.Errors = append(export.Errors, http.StatusNotFound)
	httpx.Register(srv, export, auth.Protected(s.exportTemplate))

	importBase := httpx.ProtectedOperation(http.MethodPost, p+"/workspaces/{workspaceId}/bases/import", "importBaseTemplate",
		"Create a base from a template document")
	importBase.DefaultStatus = http.StatusCreated
	importBase.MaxBodyBytes = maxTemplateBytes
	importBase.BodyReadTimeout = 5 * time.Minute
	srv.StreamOperation(importBase, importBase.MaxBodyBytes)
	httpx.Register(srv, importBase, auth.Protected(s.importTemplate))
}

// maxTemplateBytes is how large an uploaded template may be: room for the
// 50,000 records a template can carry, and as much as an imported file.
const maxTemplateBytes = 25 << 20

type workspaceInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
}

type listOutput struct {
	Body []api.Base
}

func (s *Service) list(ctx context.Context, input *workspaceInput, actor auth.Actor) (*listOutput, error) {
	items, err := s.List(ctx, actor, input.WorkspaceID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &listOutput{Body: items}, nil
}

type createInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
	Body        struct {
		Template string `json:"template,omitempty" doc:"Starter template identifier."`
		Name     string `json:"name" maxLength:"120" doc:"Name of the base."`
		Icon     string `json:"icon,omitempty" maxLength:"32" doc:"Icon: an emoji or a short icon name."`
		Color    string `json:"color,omitempty" doc:"Colour of the base as #rrggbb."`
	}
}

type baseOutput struct {
	Body api.Base
}

func (s *Service) create(ctx context.Context, input *createInput, actor auth.Actor) (*baseOutput, error) {
	body := input.Body
	var base api.Base
	var err error
	if body.Template == "" {
		base, err = s.Create(ctx, actor, input.WorkspaceID, body.Name, body.Icon, body.Color, FirstTableName)
	} else {
		base, err = s.CreateFromTemplate(ctx, actor, input.WorkspaceID, body.Name, body.Icon, body.Color, body.Template)
	}
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &baseOutput{Body: base}, nil
}

type baseInput struct {
	BaseID uuid.UUID `path:"baseId"`
}

func (s *Service) get(ctx context.Context, input *baseInput, actor auth.Actor) (*baseOutput, error) {
	base, err := s.Get(ctx, actor, input.BaseID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &baseOutput{Body: base}, nil
}

type updateInput struct {
	BaseID uuid.UUID `path:"baseId"`
	Body   struct {
		Name  *string `json:"name,omitempty" maxLength:"120" doc:"New name of the base."`
		Icon  *string `json:"icon,omitempty" maxLength:"32" doc:"New icon."`
		Color *string `json:"color,omitempty" doc:"New colour as #rrggbb, or empty for none."`
	}
}

func (s *Service) update(ctx context.Context, input *updateInput, actor auth.Actor) (*baseOutput, error) {
	body := input.Body
	base, err := s.Update(ctx, actor, input.BaseID, Changes{Name: body.Name, Icon: body.Icon, Color: body.Color})
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &baseOutput{Body: base}, nil
}

type noContent struct{}

func (s *Service) trash(ctx context.Context, input *baseInput, actor auth.Actor) (*noContent, error) {
	if err := s.Trash(ctx, actor, input.BaseID); err != nil {
		return nil, httpx.Err(err)
	}
	return &noContent{}, nil
}

type exportTemplateInput struct {
	BaseID uuid.UUID `path:"baseId"`
	// IncludeRecords also puts the records of every table in the document, as
	// far as a template may carry them.
	IncludeRecords bool `query:"includeRecords,omitempty" doc:"Also include the records of every table, without files, members and computed values."`
}

type exportTemplateOutput struct {
	// ContentDisposition makes a browser store the document as a file.
	ContentDisposition string `header:"Content-Disposition"`
	Body               api.Template
}

func (s *Service) exportTemplate(ctx context.Context, input *exportTemplateInput, actor auth.Actor) (*exportTemplateOutput, error) {
	doc, err := s.Export(ctx, actor, input.BaseID, input.IncludeRecords)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &exportTemplateOutput{
		ContentDisposition: `attachment; filename="` + templateFilename(doc.Name) + `"`,
		Body:               doc,
	}, nil
}

// templateFilename is the file name a browser stores a template under:
// the base's name in plain characters, and the suffix of a template.
func templateFilename(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('_')
		}
		if b.Len() >= 80 {
			break
		}
	}
	if b.Len() == 0 {
		return "base.deskdb-template.json"
	}
	return b.String() + ".deskdb-template.json"
}

type importTemplateInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
	Body        api.ImportBaseRequest
}

type importedBaseOutput struct {
	Change string `header:"DeskDB-Change" doc:"The change set of the records the template brought, when it had any."`
	Body   api.Base
}

func (s *Service) importTemplate(ctx context.Context, input *importTemplateInput, actor auth.Actor) (*importedBaseOutput, error) {
	ctx, change := history.NewChange(ctx, history.KindImport, uuid.Nil)
	base, err := s.Import(ctx, actor, input.WorkspaceID, input.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &importedBaseOutput{Change: change.Header(), Body: base}, nil
}
