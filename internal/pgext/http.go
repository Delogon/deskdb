package pgext

import (
	"context"
	"net/http"

	"github.com/Delogon/deskdb/internal/admin/adminroute"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Extensions is the answer of the Extensions page.
type Extensions struct {
	Extensions []ExtensionInfo `json:"extensions"`
}

type extensionsOutput struct{ Body Extensions }

// Admin is the admin page's endpoint.
type Admin struct{ Svc *Service }

// Register mounts GET /api/v1/admin/extensions (instance admins only; never
// over MCP). Opening the page reads the catalogue again, so a fix by a
// database administrator shows at once.
func (a *Admin) Register(srv *httpx.Server) {
	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/extensions", "getAdminExtensions",
			"State of the PostgreSQL extensions DeskDB uses (pgvector): whether it is installed, created, new enough, and the SQL a database administrator runs where DeskDB may not create it"),
		adminroute.Guard(a.get))
}

func (a *Admin) get(ctx context.Context, _ *auth.Empty, _ auth.Actor) (*extensionsOutput, error) {
	in, err := a.Svc.Refresh(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &extensionsOutput{Body: Extensions{Extensions: []ExtensionInfo{in}}}, nil
}
