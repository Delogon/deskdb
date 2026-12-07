package admin

// M5-S12: the point-in-time recovery part of the admin panel's Backups
// section (docs/PITR.md): the recoverable window, the archive lag, the base
// backups, the gaps and the command that restores to a moment.

import (
	"context"
	"net/http"

	"github.com/Delogon/deskdb/internal/admin/adminroute"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/pitr"
)

// PITR is the admin endpoint of point-in-time recovery.
type PITR struct {
	status func(ctx context.Context) (pitr.Status, error)
}

// NewPITR creates the endpoint; status reads the current state.
func NewPITR(status func(ctx context.Context) (pitr.Status, error)) *PITR {
	return &PITR{status: status}
}

type pitrStatusOutput struct{ Body pitr.Status }

// Register mounts the endpoint.
func (p *PITR) Register(srv *httpx.Server) {
	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/backups/pitr", "getAdminBackupsPitr",
			"Show point-in-time recovery: the mode, the recoverable window, the archive lag, base backups and gaps"),
		adminroute.Guard(p.get))
}

func (p *PITR) get(ctx context.Context, _ *auth.Empty, _ auth.Actor) (*pitrStatusOutput, error) {
	st, err := p.status(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &pitrStatusOutput{Body: st}, nil
}
