package admin

import (
	"context"
	"errors"
	"net/http"

	"github.com/Delogon/deskdb/internal/admin/adminroute"
	"github.com/Delogon/deskdb/internal/auditchain"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// AuditChain is the admin endpoint that checks the tamper-evident audit log
// (M5-S13, docs/AUDIT.md, "Tamper evidence"). The same check runs from
// `deskdb audit verify` and from the button of the workspace audit screen.
type AuditChain struct{ chain *auditchain.Chain }

// NewAuditChain creates the endpoint.
func NewAuditChain(c *auditchain.Chain) *AuditChain { return &AuditChain{chain: c} }

type auditVerifyOutput struct{ Body auditchain.Verification }

// Register mounts the endpoint.
func (a *AuditChain) Register(srv *httpx.Server) {
	httpx.Register(srv,
		adminroute.Operation(http.MethodPost, adminroute.Path+"/audit/verify", "verifyAdminAuditChain",
			"Check the whole audit log against its hash chain and its anchors, and name the first broken row"),
		adminroute.Guard(a.verify))
}

func (a *AuditChain) verify(ctx context.Context, _ *auth.Empty, _ auth.Actor) (*auditVerifyOutput, error) {
	res, err := a.chain.Verify(ctx)
	if errors.Is(err, auditchain.ErrBusy) {
		return nil, httpx.Err(kernel.Conflict("A check of the audit log is already running."))
	}
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &auditVerifyOutput{Body: *res}, nil
}
