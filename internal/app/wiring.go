package app

import (
	"github.com/Delogon/deskdb/internal/httpx"
)

// routes registers every module's endpoints.
func (a *App) routes(s *httpx.Server) {
	// Registering captures handlers without running them, so it also works
	// without a database, when only the API description is built.
	a.Auth.Register(s)
	a.Workspaces.Register(s)
	a.Invites.Register(s)
	a.Bases.Register(s)
	a.Tables.Register(s)
	a.Views.Register(s)
	a.Records.Register(s)
	a.Search.Register(s)
	a.Attachments.Register(s)
	a.Transfer.Register(s)
	a.Overview.Register(s)
	a.Permissions.Register(s)
	a.Trash.Register(s)
	a.Realtime.Register(s)
	a.Webhooks.Register(s)
	a.Automations.Register(s)
	a.AuditLog.Register(s)
	a.Notifications.Register(s)
	a.Comments.Register(s)

	// #77 admin
	a.Admin.Register(s)

	// #84 snapshots
	a.Snapshots.Register(s)
	// #86 operations
	a.Ops.Register(s)
	// #83 backups
	a.BackupAdmin.Register(s)
	// M5-S13 tamper-evident audit log
	a.AuditChainAdmin.Register(s)
	// M5-S12 point-in-time recovery
	a.PITRAdmin.Register(s)

	// M7 routes: one slot per item, add lines only under your own marker.
	// M7-D01
	a.TableHealth.Register(s)
	a.TableHealth.RegisterAdmin(s)

	// M7-D02
	a.Advisor.Register(s)

	// M7-D03

	// M7-D05
	a.Traverse.Register(s)

	// M7-D06
	a.registerPgExt(s)

	// M7-D07

	// M7-D08
	a.LargeTable.Register(s)

	// M7-D09

	// M7-D10

	// M7-D12
	a.registerEmbeddings(s)

	// M7-D13
	a.Ingest.Register(s)

	// M7-D14
	a.registerRetention(s)

	// M7-D15
	a.registerConvert(s)

	// M7-D16

	// M7-D17

	// M7-D18

	// M6 routes: one slot per item, add lines only under your own marker.
	// M6-A01

	// M6-A02

	// M6-A03
	a.MCP.Register(s)

	// M6-A05
	a.AI.Register(s)

	// M6-A08

	// M6-A09
	a.Admin.RegisterAgentTokens(s)

	// M6-A10
	a.AINL.Register(s)

	// M6-A13
	a.routesOAuth(s)

	// M6-A14

	// M6-A15
	a.SQL.Register(s)

	// M6-A19

	// M6-A20

	// M6-A21
}
