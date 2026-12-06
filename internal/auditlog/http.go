package auditlog

import (
	"context"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auditchain"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Register mounts the audit log endpoints.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix + "/workspaces/{workspaceId}/audit"

	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p, "listAuditEvents",
			"List a workspace's audit events, newest first. Owners and admins may."),
		auth.Protected(s.list))

	export := httpx.ProtectedOperation(http.MethodGet, p+"/export", "exportAuditEvents",
		"Export a workspace's audit events under the same filters as CSV. The export is itself audited.")
	export.Responses = map[string]*huma.Response{
		"200": {
			Description: "The events as CSV, newest first",
			Content: map[string]*huma.MediaType{
				"text/csv": {Schema: &huma.Schema{Type: "string", Format: "binary"}},
			},
		},
	}
	httpx.Register(srv, export, auth.Protected(s.export))

	// M5-S13: the check of the hash chain, for whoever may read the log.
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPost, p+"/verify", "verifyAuditLog",
			"Check the whole audit log of the instance against its hash chain and its anchors, and name the first broken row. Owners and admins of the workspace may."),
		auth.Protected(s.verify))
}

type verifyInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
}

type verifyOutput struct {
	Body auditchain.Verification
}

func (s *Service) verify(ctx context.Context, input *verifyInput, actor auth.Actor) (*verifyOutput, error) {
	res, err := s.Verify(ctx, actor, input.WorkspaceID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &verifyOutput{Body: *res}, nil
}

// FilterInput is the filter of both endpoints. It is exported because huma
// reads the fields of an embedded struct only when its type is exported.
type FilterInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
	Actor       string    `query:"actor,omitempty" doc:"Only events caused by this user id."`
	Action      string    `query:"action,omitempty" maxLength:"64" doc:"Only this action, such as member.role_change; or, ending in a dot, every action of a group, such as field."`
	ObjectType  string    `query:"objectType,omitempty" maxLength:"64" doc:"Only events about this kind of object, such as table."`
	ObjectID    string    `query:"objectId,omitempty" maxLength:"256" doc:"Only events about the object with this id."`
	Token       string    `query:"token,omitempty" maxLength:"64" doc:"Only events made with the API token with this id."`
	Via         string    `query:"via,omitempty" enum:",api_token,mcp" doc:"Only events made with an API token (api_token) or through the MCP endpoint (mcp)."`
	From        string    `query:"from,omitempty" doc:"Only events at or after this time (RFC 3339)."`
	To          string    `query:"to,omitempty" doc:"Only events before this time (RFC 3339)."`
}

func (in FilterInput) filter() (Filter, error) {
	f := Filter{Action: in.Action, ObjectType: in.ObjectType, ObjectID: in.ObjectID, TokenID: in.Token, Via: in.Via}
	if in.Actor != "" {
		id, err := uuid.Parse(in.Actor)
		if err != nil {
			return f, kernel.Invalid("The actor must be a user id.")
		}
		f.ActorID = &id
	}
	for _, t := range []struct {
		raw  string
		into **time.Time
		name string
	}{{in.From, &f.From, "from"}, {in.To, &f.To, "to"}} {
		if t.raw == "" {
			continue
		}
		v, err := time.Parse(time.RFC3339, t.raw)
		if err != nil {
			return f, kernel.Invalid("The time \"" + t.name + "\" must be in RFC 3339 form, such as 2026-01-31T00:00:00Z.")
		}
		*t.into = &v
	}
	return f, nil
}

type listInput struct {
	FilterInput
	Limit  int    `query:"limit,omitempty" doc:"Page size, 1 to 200. The default is 50."`
	Cursor string `query:"cursor,omitempty" doc:"Continues with the events older than the page it came from."`
}

type listOutput struct {
	Body api.AuditEventPage
}

func (s *Service) list(ctx context.Context, input *listInput, actor auth.Actor) (*listOutput, error) {
	f, err := input.filter()
	if err != nil {
		return nil, httpx.Err(err)
	}
	page, err := s.List(ctx, actor, input.WorkspaceID, f, input.Limit, input.Cursor)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &listOutput{Body: page}, nil
}

func (s *Service) export(ctx context.Context, input *FilterInput, actor auth.Actor) (*huma.StreamResponse, error) {
	f, err := input.filter()
	if err != nil {
		return nil, httpx.Err(err)
	}
	data, err := s.Export(ctx, actor, input.WorkspaceID, f)
	if err != nil {
		return nil, httpx.Err(err)
	}
	name := "audit-" + time.Now().UTC().Format("2006-01-02") + ".csv"
	return &huma.StreamResponse{Body: func(resp huma.Context) {
		resp.SetHeader("Content-Type", "text/csv; charset=utf-8")
		resp.SetHeader("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		resp.SetHeader("X-Content-Type-Options", "nosniff")
		resp.SetHeader("Cache-Control", "private, no-store")
		resp.SetHeader("Content-Length", strconv.Itoa(len(data)))
		_, _ = resp.BodyWriter().Write(data)
	}}, nil
}
