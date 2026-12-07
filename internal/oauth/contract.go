// Package oauth is the OAuth 2.1 authorization server that lets hosted AI
// clients connect to /mcp (M6-A13), and the API the consent and connected
// apps screens use (M6-A14).
//
// This file is the wave 3 contract: the request and connection API that the
// screens are built against. A nil handler answers 501; M6-A13 fills them in
// server.go, keeping the types and operation ids.
package oauth

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/admin/adminroute"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Client describes the app that asks for access, as the consent screen shows
// it. Every string in it comes from the client and is data.
type Client struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name" doc:"The name the client gave itself. Shown as text, never as a link or an image."`
	URI  string    `json:"uri,omitempty" doc:"The client's home page, as it gave it."`
	// RedirectHost is the host the browser returns to after the decision,
	// shown in full.
	RedirectHost string `json:"redirectHost" doc:"The host the browser goes back to after Approve or Deny, in full."`
	Registration string `json:"registration" enum:"metadata,dynamic" doc:"metadata: the client is identified by an HTTPS metadata document. dynamic: it registered itself."`
	// MetadataURL is, for a metadata client, its client id: the HTTPS
	// address of its metadata document, which the server fetched. Its host
	// is who vouches for the name (M6-A13, an addition to the contract).
	MetadataURL string `json:"metadataUrl,omitempty" doc:"For a metadata client: the address of its metadata document, which this server fetched. Its host vouches for the client; show it."`
}

// AuthorizationRequest is a pending authorization request, stored for 10 minutes.
type AuthorizationRequest struct {
	Client                Client    `json:"client"`
	RequestedCapabilities []string  `json:"requestedCapabilities" doc:"The capabilities the client asked for: an upper bound. The screen starts with read only."`
	ExpiresAt             time.Time `json:"expiresAt"`
}

// Decision is where the browser goes next.
type Decision struct {
	RedirectTo string `json:"redirectTo" doc:"The validated address to send the browser to."`
}

// ApproveBody is what the person approved. Grants are entries as for API
// tokens, without manage.
type ApproveBody struct {
	Grants        []api.TokenGrant `json:"grants" minItems:"1" maxItems:"20"`
	ExpiresInDays int              `json:"expiresInDays" minimum:"1" maximum:"365" default:"30"`
}

// Connection is one connected app of the person.
type Connection struct {
	ID         uuid.UUID        `json:"id"`
	Client     Client           `json:"client"`
	Grants     []api.TokenGrant `json:"grants"`
	CreatedAt  time.Time        `json:"createdAt"`
	ExpiresAt  time.Time        `json:"expiresAt"`
	LastUsedAt *time.Time       `json:"lastUsedAt,omitempty"`
}

// AdminClient is a registered client with its number of connections.
type AdminClient struct {
	Client
	Connections int        `json:"connections"`
	CreatedAt   time.Time  `json:"createdAt"`
	LastUsedAt  *time.Time `json:"lastUsedAt,omitempty"`
	Blocked     bool       `json:"blocked"`
}

type requestPath struct {
	RequestID string `path:"requestId" maxLength:"100"`
	Browser   string `cookie:"__Host-deskdb_oauth" doc:"Set by /oauth/authorize: binds the request to the browser that started it. Without it the request is not found."`
}

type requestOutput struct{ Body AuthorizationRequest }

// approveInput carries the request id itself: an embedded unexported
// struct is not read for parameters (wave 3 contract fix, M6-A13).
type approveInput struct {
	RequestID string `path:"requestId" maxLength:"100"`
	Browser   string `cookie:"__Host-deskdb_oauth" doc:"Set by /oauth/authorize: binds the request to the browser that started it. Without it the request is not found."`
	Body      ApproveBody
}

type decisionOutput struct{ Body Decision }

type connectionsOutput struct {
	Body struct {
		Connections []Connection `json:"connections"`
	}
}

type connectionPath struct {
	ConnectionID uuid.UUID `path:"connectionId"`
}

type adminClientsOutput struct {
	Body struct {
		Clients []AdminClient `json:"clients"`
	}
}

type clientPath struct {
	ClientID uuid.UUID `path:"clientId"`
}

// Handlers are the functions behind the contract's endpoints. A13 fills
// them; a nil handler answers 501.
type Handlers struct {
	GetRequest      func(ctx context.Context, actor auth.Actor, id, browser string) (AuthorizationRequest, error)
	Approve         func(ctx context.Context, actor auth.Actor, id, browser string, body ApproveBody) (Decision, error)
	Deny            func(ctx context.Context, actor auth.Actor, id, browser string) (Decision, error)
	ListConnections func(ctx context.Context, actor auth.Actor) ([]Connection, error)
	EndConnection   func(ctx context.Context, actor auth.Actor, id uuid.UUID) error
	ListClients     func(ctx context.Context, actor auth.Actor) ([]AdminClient, error)
	RemoveClient    func(ctx context.Context, actor auth.Actor, id uuid.UUID) error
}

func notYet() error {
	return huma.Error501NotImplemented("OAuth is not available in this build yet.")
}

// RegisterAPI mounts the request, connection and admin client endpoints. A
// session is required for all of them; a token never reaches them.
func RegisterAPI(srv *httpx.Server, h Handlers) {
	p := httpx.APIPrefix
	tag := []string{"OAuth"}
	with := func(op huma.Operation) huma.Operation {
		op.Tags = tag
		op.Errors = append(op.Errors, http.StatusNotImplemented)
		return op
	}

	httpx.Register(srv, with(httpx.SessionOperation(http.MethodGet, p+"/oauth/requests/{requestId}", "getOAuthRequest",
		"Read a pending authorization request for the consent screen")),
		auth.SessionOnly(func(ctx context.Context, in *requestPath, actor auth.Actor) (*requestOutput, error) {
			if h.GetRequest == nil {
				return nil, notYet()
			}
			r, err := h.GetRequest(ctx, actor, in.RequestID, in.Browser)
			if err != nil {
				return nil, httpx.Err(err)
			}
			return &requestOutput{Body: r}, nil
		}))

	httpx.Register(srv, with(httpx.SessionOperation(http.MethodPost, p+"/oauth/requests/{requestId}/approve", "approveOAuthRequest",
		"Approve a pending authorization request with the chosen bases and capabilities")),
		auth.SessionOnly(func(ctx context.Context, in *approveInput, actor auth.Actor) (*decisionOutput, error) {
			if h.Approve == nil {
				return nil, notYet()
			}
			d, err := h.Approve(ctx, actor, in.RequestID, in.Browser, in.Body)
			if err != nil {
				return nil, httpx.Err(err)
			}
			return &decisionOutput{Body: d}, nil
		}))

	httpx.Register(srv, with(httpx.SessionOperation(http.MethodPost, p+"/oauth/requests/{requestId}/deny", "denyOAuthRequest",
		"Deny a pending authorization request")),
		auth.SessionOnly(func(ctx context.Context, in *requestPath, actor auth.Actor) (*decisionOutput, error) {
			if h.Deny == nil {
				return nil, notYet()
			}
			d, err := h.Deny(ctx, actor, in.RequestID, in.Browser)
			if err != nil {
				return nil, httpx.Err(err)
			}
			return &decisionOutput{Body: d}, nil
		}))

	httpx.Register(srv, with(httpx.SessionOperation(http.MethodGet, p+"/oauth/connections", "listOAuthConnections",
		"List your connected apps")),
		auth.SessionOnly(func(ctx context.Context, _ *struct{}, actor auth.Actor) (*connectionsOutput, error) {
			if h.ListConnections == nil {
				return nil, notYet()
			}
			list, err := h.ListConnections(ctx, actor)
			if err != nil {
				return nil, httpx.Err(err)
			}
			out := &connectionsOutput{}
			out.Body.Connections = list
			return out, nil
		}))

	end := with(httpx.SessionOperation(http.MethodDelete, p+"/oauth/connections/{connectionId}", "endOAuthConnection",
		"Disconnect an app and revoke its tokens"))
	end.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, end,
		auth.SessionOnly(func(ctx context.Context, in *connectionPath, actor auth.Actor) (*struct{}, error) {
			if h.EndConnection == nil {
				return nil, notYet()
			}
			if err := h.EndConnection(ctx, actor, in.ConnectionID); err != nil {
				return nil, httpx.Err(err)
			}
			return nil, nil
		}))

	httpx.Register(srv, with(adminroute.Operation(http.MethodGet, adminroute.Path+"/oauth/clients", "listAdminOAuthClients",
		"List the registered OAuth clients with their connections")),
		adminroute.Guard(func(ctx context.Context, _ *struct{}, actor auth.Actor) (*adminClientsOutput, error) {
			if h.ListClients == nil {
				return nil, notYet()
			}
			list, err := h.ListClients(ctx, actor)
			if err != nil {
				return nil, httpx.Err(err)
			}
			out := &adminClientsOutput{}
			out.Body.Clients = list
			return out, nil
		}))

	remove := with(adminroute.Operation(http.MethodDelete, adminroute.Path+"/oauth/clients/{clientId}", "removeAdminOAuthClient",
		"Remove and block a client: every connection of it ends"))
	remove.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, remove,
		adminroute.Guard(func(ctx context.Context, in *clientPath, actor auth.Actor) (*struct{}, error) {
			if h.RemoveClient == nil {
				return nil, notYet()
			}
			if err := h.RemoveClient(ctx, actor, in.ClientID); err != nil {
				return nil, httpx.Err(err)
			}
			return nil, nil
		}))
}
